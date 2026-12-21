package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"net"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestWatchDecoder(t *testing.T) {
	hello := `{"v":1,"pool_id":"a","seq":1,"type":"hello","ts_ms":1}` + "\n"
	snap := `{"v":1,"pool_id":"a","seq":2,"type":"overview","ts_ms":2,"solo":null}` + "\n"
	both := hello + snap
	for _, tc := range []struct {
		name, wire, want string
		code             int
	}{
		{"legacy", `{"error":"unknown operation","code":2}` + "\n", "", 2},
		{"framing", both, both, 1},
		{"truncated", both + `{"v":1`, both, 1},
		{"oversize", strings.Repeat("x", watchMaxLine) + "\n", "", 1},
		{"non-JSON", "bad\n", "", 1},
		{"sequence", hello + hello, hello, 1},
		{"generation", hello + strings.Replace(snap, `"a"`, `"b"`, 1), hello, 1},
		{"wrong first", strings.Replace(hello, "hello", "overview", 1), "", 1},
		{"gap without snapshot", both + `{"v":1,"pool_id":"a","seq":3,"type":"gap","ts_ms":3}` + "\n" + `{"v":1,"pool_id":"a","seq":4,"type":"solo","ts_ms":4}` + "\n", both + `{"v":1,"pool_id":"a","seq":3,"type":"gap","ts_ms":3}` + "\n", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, p := net.Pipe()
			defer c.Close()
			go func() { defer p.Close(); io.WriteString(p, tc.wire[:2]); io.WriteString(p, tc.wire[2:]) }()
			var out bytes.Buffer
			code, err := readWatch(c, &out)
			if err == nil || code != tc.code || out.String() != tc.want {
				t.Fatalf("code %d, %v, output %q", code, err, out.String())
			}
		})
	}
}

func TestWatchDoesNotStartOrKeepPoolAlive(t *testing.T) {
	base := private(t)
	t.Setenv("RIPSAW_HOME", base+"/unused")
	if msg := check(t, 1, "watch", "--jsonl"); !strings.Contains(msg, "no running pool") {
		t.Fatal(msg)
	}
	if _, err := os.Stat(os.Getenv("RIPSAW_HOME")); !os.IsNotExist(err) {
		t.Fatal("created state while observing")
	}
	check(t, 2, "watch", "--jsonl", "--interval", "0")
	check(t, 2, "watch")
	p := startPool(t, 1, "--idle=900ms")
	c := command("watch", "--jsonl")
	var out, diagnostic bytes.Buffer
	c.Stdout, c.Stderr = &out, &diagnostic
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	guard := time.AfterFunc(6*time.Second, func() { c.Process.Kill() })
	defer guard.Stop()
	if err := c.Wait(); err == nil || c.ProcessState.ExitCode() != 1 || !strings.Contains(diagnostic.String(), "stream ended") {
		t.Fatal("observer failed to notice idle exit", err, diagnostic.String())
	}
	if err := p.Wait(); err != nil {
		t.Fatal(err)
	}
	lines := bytes.Split(bytes.TrimSpace(out.Bytes()), []byte("\n"))
	if len(lines) < 3 || !bytes.Contains(lines[0], []byte(`"type":"hello"`)) ||
		!bytes.Contains(lines[1], []byte(`"solo":null`)) || !bytes.Contains(lines[2], []byte(`"type":"overview"`)) {
		t.Fatal(out.String())
	}
}

type watchReceipt struct {
	Time         int64           `json:"ts_ms"`
	Groups       []*watchGroup   `json:"groups"`
	Capabilities []string        `json:"capabilities"`
	Type         string          `json:"type"`
	Pool         string          `json:"pool_id"`
	Seq          int             `json:"seq"`
	Interval     int             `json:"interval_ms"`
	Job          *watchJob       `json:"job"`
	Solo         json.RawMessage `json:"solo"`
	Counts       watchCounts     `json:"counts"`
	Omitted      watchRemainder  `json:"omitted"`
}

func watchTestConn(t *testing.T) (*net.UnixConn, func(string) watchReceipt) {
	t.Helper()
	path, err := endpoint()
	if err != nil {
		t.Fatal(err)
	}
	conn, err := connect(path, false)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	if err = send(conn, request{Op: watchOp, IntervalMS: 1000}); err != nil {
		t.Fatal(err)
	}
	input := bufio.NewReaderSize(conn, watchMaxLine)
	id := ""
	seq := 0
	return conn, func(want string) watchReceipt {
		t.Helper()
		conn.SetReadDeadline(time.Now().Add(5 * time.Second))
		for {
			line, err := input.ReadSlice('\n')
			if err != nil {
				t.Fatal(err)
			}
			var r watchReceipt
			if err = json.Unmarshal(line, &r); err != nil {
				t.Fatal(err)
			}
			seq++
			if id == "" {
				id = r.Pool
			}
			if id == "" || id != r.Pool || seq != r.Seq || bytes.Contains(line, []byte("PRIVATE")) {
				t.Fatal(string(line))
			}
			if r.Type == want {
				return r
			}
			if r.Type != "overview" {
				t.Fatalf("expected %s, got %s", want, line)
			}
		}
	}
}

func TestWatchRealJobs(t *testing.T) {
	startPool(t, 1)
	c, read := watchTestConn(t)
	hello := read("hello")
	if !slices.Contains(hello.Capabilities, "group_progress") || !slices.Contains(hello.Capabilities, "job_story") {
		t.Fatal(hello.Capabilities)
	}
	if slices.Contains(hello.Capabilities, "rates") != hostRates || !slices.Contains(hello.Capabilities, "cpu_ticks") {
		t.Fatal(hello.Capabilities)
	}
	if hello.Interval != 1000 || string(read("overview").Solo) != "null" {
		t.Fatal(hello)
	}
	t.Setenv("WATCH_TEST", "PRIVATE")
	check(t, 0, "run", "-n", "3", "-l", "a:small", "--", "true", "PRIVATE")
	if j := read("job_finished").Job; j.Result != "success" || j.Done != 3 || j.ID != 1 {
		t.Fatal(j)
	}
	check(t, 7, "run", "--", "sh", "-c", "exit 7")
	if j := read("job_finished").Job; j.Result != "failure" || j.Code != 7 {
		t.Fatal(j)
	}
	held := command("run", "--solo", "-l", "x:clock", "--", "sleep", "20")
	if err := held.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if held.ProcessState == nil {
			held.Process.Kill()
			held.Wait()
		}
	}()
	if e := read("solo"); !bytes.Contains(e.Solo, []byte(`"state":"active"`)) {
		t.Fatal(string(e.Solo))
	}
	c.Close() // losing an observer must not disconnect a run client
	_, next := watchTestConn(t)
	if next("hello").Pool != hello.Pool {
		t.Fatal("pool identity changed")
	}
	state := next("overview")
	if len(state.Groups) != 1 || state.Groups[0].Progress == nil {
		t.Fatal("lost progress on reconnect", state)
	}
	progress := state.Groups[0].Progress
	if progress.Total != 1 || progress.JobID != 3 || progress.SubmittedMS <= 0 ||
		progress.FirstStartMS < progress.SubmittedMS || progress.FirstStartMS > state.Time {
		t.Fatal("invalid launch time on reconnect", progress, state.Time)
	}
	if state.Counts.Running != 1 || state.Omitted.Groups != 0 || !bytes.Contains(state.Solo, []byte(`"id":3`)) {
		t.Fatal(state)
	}
	check(t, 0, "cancel", "3")
	if e := next("solo"); !bytes.Contains(e.Solo, []byte(`"state":"ending"`)) {
		t.Fatal(string(e.Solo))
	}
	if j := next("job_finished").Job; j.Result != "cancelled" || j.Code != 130 || j.watchTimes != progress.watchTimes {
		t.Fatal(j)
	}
	if e := next("solo"); string(e.Solo) != "null" {
		t.Fatal("no explicit release", e)
	}
	if err := held.Wait(); err == nil || held.ProcessState.ExitCode() != 130 {
		t.Fatal(err)
	}
}
