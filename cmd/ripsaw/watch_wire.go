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
		Version: buildVersion(), Release: releaseTag, Started: s.began.UnixMilli(), Hostname: host, OS: runtime.GOOS, Interval: intervalMS,
		Capabilities: []string{"overview", "solo", "job_finished", "gap", "group_progress", "job_story", "job_detail", "after", "solo_cpus", "job_facts", "run_dir", "run_name", "cpu_ticks", "memory_turn", "disk_low", "job_tally"},
	}}
	if len(s.coreClasses) > 1 {
		hello.CoreClasses = s.coreClasses
	}
	if hostRates {
		hello.Capabilities = append(hello.Capabilities, "rates")
	}
	if w.memory {
		hello.Capabilities = append(hello.Capabilities, "host_memory")
	}
	frame := watchFrame{V: 1, Pool: s.watch.id}
	batch := []watchEvent{hello, initial}
	sent := make(map[int]bool) // jobs whose command this connection has carried
	for {
		conn.SetWriteDeadline(time.Now().Add(2 * time.Second))
		for _, e := range batch {
			frame.Seq++
			var carried []int
			frame.watchEvent, carried = trimDetail(e, sent, watchDetailBudget)
			data, err := json.Marshal(frame)
			if err == nil && len(data) >= watchMaxLine {
				// Never close a stream over detail: send the counts without it,
				// then list fewer runs per job.
				frame.watchEvent, carried = trimDetail(e, sent, -1)
				data, err = json.Marshal(frame)
				for _, keep := range []int{20, 8, 0} {
					if err != nil || len(data) < watchMaxLine {
						break
					}
					frame.watchEvent = trimMembers(frame.watchEvent, keep)
					data, err = json.Marshal(frame)
				}
				if err == nil && len(data) >= watchMaxLine && frame.watchOverview != nil && frame.CPUTicks != nil {
					// Last, the per-CPU ticks: a viewer skips one interval.
					v := *frame.watchOverview
					v.CPUTicks = nil
					frame.watchOverview = &v
					data, err = json.Marshal(frame)
				}
			}
			if err != nil || len(data) >= watchMaxLine {
				return
			}
			for _, id := range carried {
				sent[id] = true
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

// Commands and failures a frame may add on top of its counts.
const watchDetailBudget = 16 << 10

// A copy of e for one connection. A job's command goes out once, in the first
// frame with room for it; failures go out while they fit. A negative budget
// drops all detail. Events are shared between connections, so nothing in e
// changes. Returns the jobs whose command this frame carries.
func trimDetail(e watchEvent, sent map[int]bool, budget int) (watchEvent, []int) {
	v := e.watchOverview
	if v == nil {
		return e, nil
	}
	var carried []int
	keep := func(id int, d jobDetail) jobDetail {
		if budget < 0 {
			return jobDetail{}
		}
		if sent[id] || id == 0 {
			d.Name, d.Command, d.CommandMore, d.Dir = "", nil, 0, ""
		}
		size := len(d.Failures)*24 + len(d.Dir) + len(d.Name)
		for _, f := range d.Failures {
			size += len(f.Error)
		}
		for _, a := range d.Command {
			size += len(a) + 4
		}
		if size > budget {
			return jobDetail{Share: d.Share}
		}
		budget -= size
		if d.Command != nil || d.Dir != "" || d.Name != "" {
			carried = append(carried, id)
		}
		return d
	}
	copied := *v
	copied.Groups = make([]*watchGroup, len(v.Groups))
	for i, g := range v.Groups {
		copied.Groups[i] = g
		if g.Progress == nil {
			continue
		}
		group, p := *g, *g.Progress
		p.jobDetail = keep(p.JobID, p.jobDetail)
		if len(g.Progress.Jobs) > 0 {
			p.Jobs = make([]*watchMember, len(g.Progress.Jobs))
			for k, m := range g.Progress.Jobs {
				member := *m
				member.jobDetail = keep(m.JobID, m.jobDetail)
				p.Jobs[k] = &member
			}
		}
		group.Progress = &p
		copied.Groups[i] = &group
	}
	e.watchOverview = &copied
	return e, carried
}

// trimMembers lists at most keep runs per job in a copy of e, counting the
// rest as omitted. e already belongs to this connection (from trimDetail).
func trimMembers(e watchEvent, keep int) watchEvent {
	v := e.watchOverview
	if v == nil {
		return e
	}
	for i, g := range v.Groups {
		if g.Progress == nil || len(g.Progress.Jobs) <= keep {
			continue
		}
		group, p := *g, *g.Progress
		p.OmittedJobs += len(p.Jobs) - keep
		p.Jobs = p.Jobs[:keep:keep]
		if keep == 0 {
			p.Jobs = nil
		}
		group.Progress = &p
		v.Groups[i] = &group
	}
	return e
}
