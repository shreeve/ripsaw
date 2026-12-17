package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"runtime"
	"syscall"
	"time"
	"unicode/utf8"
)

const watchMaxLine = 64 << 10

type watchFrame struct {
	V    int    `json:"v"`
	Pool string `json:"pool_id"`
	Seq  uint64 `json:"seq"`
	watchEvent
}

// Only this connection goroutine encodes frames or waits on a socket.
// A closed observer never enters the run client's cancellation path.
func (s *server) watchConn(conn *net.UnixConn, intervalMS int64) {
	reject := func(code int, message string) {
		conn.SetWriteDeadline(time.Now().Add(2 * time.Second))
		json.NewEncoder(conn).Encode(reply{Error: message, Code: code})
	}
	if intervalMS != watchFast.Milliseconds() && intervalMS != watchSlow.Milliseconds() {
		reject(2, "invalid watch interval")
		return
	}
	w := newWatcher(time.Duration(intervalMS) * time.Millisecond)
	if !s.post(w) {
		return
	}
	initial, ok := <-w.initial
	if !ok {
		reject(1, "watch unavailable or subscriber limit reached")
		return
	}
	defer s.post(watchGone{w})
	host, _ := os.Hostname()
	hello := watchEvent{Type: "hello", Time: initial.Time, watchHello: &watchHello{
		Version: buildVersion(), Release: releaseTag, Hostname: host, OS: runtime.GOOS, Interval: intervalMS,
		Capabilities: []string{"overview", "solo", "job_finished", "gap", "group_progress", "job_story", "after", "solo_cpus"},
	}}
	if hello.OS == "linux" {
		hello.Capabilities = append(hello.Capabilities, "rates")
	}
	frame := watchFrame{V: 1, Pool: s.watch.id}
	batch := []watchEvent{hello, initial}
	for {
		conn.SetWriteDeadline(time.Now().Add(2 * time.Second))
		for _, e := range batch {
			frame.Seq++
			frame.watchEvent = e
			data, err := json.Marshal(frame)
			if err != nil || len(data) >= watchMaxLine {
				return
			}
			if _, err = conn.Write(append(data, '\n')); err != nil {
				return
			}
		}
		select {
		case <-s.closed:
			return
		case batch = <-w.queue:
		}
	}
}

func watchCLI(f *flag.FlagSet, args []string) int {
	jsonl := f.Bool("jsonl", false, "stream one JSON object per line")
	interval := f.Duration("interval", watchFast, "overview interval (250ms or 1s)")
	if code := parse(f, args); code >= 0 {
		return code
	}
	if f.NArg() != 0 || !*jsonl || (*interval != watchFast && *interval != watchSlow) {
		return fail(2, "usage: ripsaw watch --jsonl [--interval 250ms|1s]")
	}
	path, err := poolEndpoint(false)
	var c *net.UnixConn
	if err == nil {
		c, err = connect(path, false)
	}
	if err != nil {
		if errors.Is(err, syscall.ENOENT) || errors.Is(err, syscall.ECONNREFUSED) {
			return fail(1, "no running pool")
		}
		return fail(1, err)
	}
	defer c.Close()
	c.SetWriteDeadline(time.Now().Add(5 * time.Second))
	if err := send(c, request{Op: watchOp, IntervalMS: interval.Milliseconds()}); err != nil {
		return fail(1, err)
	}
	code, err := readWatch(c, os.Stdout)
	if err != nil {
		return fail(code, err)
	}
	return code
}

// The client has a bounded LF decoder independent of the legacy status
// protocol. Never pass a partial record or an old server's error to stdout.
func readWatch(conn net.Conn, out io.Writer) (int, error) {
	reader := bufio.NewReaderSize(conn, watchMaxLine)
	var id string
	needSnapshot := false
	for seq := uint64(1); ; seq++ {
		conn.SetReadDeadline(time.Now().Add(5 * time.Second))
		line, err := reader.ReadSlice('\n')
		if err != nil {
			return 1, fmt.Errorf("watch stream ended: %w", err)
		}
		var h struct {
			V     int    `json:"v"`
			Pool  string `json:"pool_id"`
			Seq   uint64 `json:"seq"`
			Type  string `json:"type"`
			Time  int64  `json:"ts_ms"`
			Code  int    `json:"code"`
			Error string `json:"error"`
		}
		if !utf8.Valid(line) || json.Unmarshal(line, &h) != nil {
			return 1, errors.New("invalid watch record")
		}
		if seq == 1 {
			if h.Code == 2 && h.Error == "unknown operation" {
				return 2, errors.New("running pool does not support watch. Check ripsaw version")
			}
			if h.Error != "" {
				return 1, errors.New(h.Error)
			}
			id = h.Pool
		}
		if h.V != 1 || id == "" || h.Pool != id || h.Seq != seq || h.Time <= 0 || h.Type == "" ||
			(seq == 1) != (h.Type == "hello") || needSnapshot && h.Type != "overview" {
			return 1, errors.New("invalid watch envelope or sequence")
		}
		needSnapshot = h.Type == "hello" || h.Type == "gap"
		if _, err = out.Write(line); err != nil {
			return 1, err
		}
	}
}
