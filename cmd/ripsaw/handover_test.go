package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type finished struct {
	code   int
	stderr string
}

func runAsync(t *testing.T, args ...string) <-chan finished {
	t.Helper()
	c := command(append([]string{"run"}, args...)...)
	var stderr bytes.Buffer
	c.Stderr = &stderr
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan finished, 1)
	go func() {
		c.Wait()
		done <- finished{c.ProcessState.ExitCode(), stderr.String()}
	}()
	return done
}

// Hundreds of tasks wait, tasks run, retries and timeouts are pending and
// new submissions keep arriving when the update lands. The pool switches
// at once. Every input runs once, every client gets its own exit status,
// and no submission is lost or doubled.
func TestHandoverUnderLoad(t *testing.T) {
	t.Setenv("RIPSAW_TEST_HANDOFF", "1")
	srv := startPool(t, 4, "--max", "6", "--disk", "off")
	home := os.Getenv("RIPSAW_HOME")
	out := filepath.Join(home, "out")
	if err := os.Mkdir(out, 0700); err != nil {
		t.Fatal(err)
	}
	const n = 300
	batch := runAsync(t, "-l", "load:batch", "-n", strconv.Itoa(n), "--", "sh", "-c",
		`echo "$RIPSAW_TRY" >> "$0/$RIPSAW_INDEX"; sleep 0.05`, out)
	retry := runAsync(t, "-l", "load:retry", "-r", "1", "-n", "2", "--", "sh", "-c",
		`if [ "$RIPSAW_TRY" = 1 ]; then sleep 2; exit 7; fi`)
	code := runAsync(t, "-l", "load:code", "--", "sh", "-c", "sleep 2; exit 3")
	timeout := runAsync(t, "-l", "load:timeout", "-t", "2500ms", "--", "sleep", "10")
	detached := command("run", "--detach", "-l", "load:detached", "-n", "3", "--", "sh", "-c", "sleep 0.3; exit 0")
	dir, err := detached.Output()
	if err != nil {
		t.Fatal(err)
	}

	// A steady stream of new single-task submissions across the switch.
	stream := filepath.Join(home, "stream")
	var stop atomic.Bool
	var submitted, failed atomic.Int64
	var wg sync.WaitGroup
	for w := 0; w < 3; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for !stop.Load() {
				c := command("run", "-l", "load:stream", "--", "sh", "-c", `echo "$RIPSAW_JOB" >> "$0"`, stream)
				if out, err := c.CombinedOutput(); err != nil {
					failed.Add(1)
					t.Errorf("stream submission: %v %s", err, out)
					return
				}
				submitted.Add(1)
			}
		}()
	}
	busy := until(t, func(v snapshot) bool {
		for _, j := range v.Jobs {
			if j.Label == "load:batch" && j.Done > 20 && j.Waiting > 100 {
				return true
			}
		}
		return false
	})
	if !requestUpgrade(t).Reload {
		t.Fatal("busy pool did not hand over")
	}
	v := until(t, func(v snapshot) bool { return v.PoolRelease == "v0.0.1" })
	waiting := 0
	for _, j := range v.Jobs {
		waiting += j.Waiting
	}
	if v.PID != srv.Process.Pid || waiting < 50 || *v.Starts < *busy.Starts || v.UpdateError != "" {
		t.Fatalf("switch did not happen under load: waiting=%d %+v", waiting, v)
	}
	if v.Limit != 6 || v.Budget != 4 || len(v.Tasks) > 6 {
		t.Fatalf("settings or live limit lost: %+v", v)
	}
	// Failures, exit codes and deadlines of tasks that started in the
	// old image must play out in the new one.
	for _, label := range []string{"load:retry", "load:code", "load:timeout"} {
		running := false
		for _, j := range v.Jobs {
			running = running || (j.Label == label && j.Running > 0)
		}
		if !running {
			t.Fatalf("%s not running across the switch: %+v", label, v.Jobs)
		}
	}
	time.Sleep(300 * time.Millisecond)
	stop.Store(true)
	wg.Wait()

	for name, want := range map[string]struct {
		ch   <-chan finished
		code int
		text string
	}{
		"batch":   {batch, 0, ""},
		"retry":   {retry, 0, ""},
		"code":    {code, 3, ""},
		"timeout": {timeout, 124, "ripsaw: timeout"},
	} {
		got := <-want.ch
		if got.code != want.code || !strings.Contains(got.stderr, want.text) {
			t.Errorf("%s: exit %d, stderr %q", name, got.code, got.stderr)
		}
	}
	for i := 1; i <= n; i++ {
		if raw, err := os.ReadFile(filepath.Join(out, strconv.Itoa(i))); err != nil || string(raw) != "1\n" {
			t.Fatalf("input %d ran %q, %v", i, raw, err)
		}
	}
	result := filepath.Join(strings.TrimSpace(string(dir)), "result.json")
	var r struct{ ID, Code int }
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		raw, err := os.ReadFile(result)
		if err == nil && json.Unmarshal(raw, &r) == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("no detached result", err)
		}
	}
	if r.Code != 0 || r.ID == 0 {
		t.Fatal("detached result", r)
	}
	raw, err := os.ReadFile(stream)
	lines := strings.Fields(string(raw))
	seen := map[string]bool{}
	for _, id := range lines {
		if seen[id] {
			t.Fatalf("stream job %s ran twice", id)
		}
		seen[id] = true
	}
	if err != nil || int64(len(lines)) != submitted.Load() || submitted.Load() < 10 {
		t.Fatalf("stream: %d submitted, %d ran, %v", submitted.Load(), len(lines), err)
	}
	until(t, func(v snapshot) bool { return len(v.Jobs) == 0 && len(v.Tasks) == 0 && v.Balance == 4 })
}

// A failed health check or exec leaves the old image serving the same
// queue, connections and tasks, and says why.
func TestHandoverRollback(t *testing.T) {
	for _, failure := range []string{"check", "exec"} {
		t.Run(failure, func(t *testing.T) {
			t.Setenv("RIPSAW_TEST_HANDOFF", "1")
			t.Setenv("RIPSAW_TEST_HANDOVER_FAIL", failure)
			srv := startPool(t, 1, "--max", "1", "--disk", "off")
			first := command("run", "--", "sh", "-c", "read x && echo $x && exit 5")
			in, err := first.StdinPipe()
			if err != nil {
				t.Fatal(err)
			}
			defer in.Close()
			var output bytes.Buffer
			first.Stdout = &output
			if err = first.Start(); err != nil {
				t.Fatal(err)
			}
			until(t, func(s snapshot) bool { return len(s.Tasks) == 1 })
			queued := runAsync(t, "-n", "3", "--", "true")
			until(t, func(s snapshot) bool { return len(s.Jobs) == 2 })
			if !requestUpgrade(t).Reload {
				t.Fatal("no handover attempt")
			}
			v := until(t, func(s snapshot) bool { return s.UpdateError != "" })
			if v.PoolRelease != "v0.0.0" || v.PID != srv.Process.Pid || len(v.Jobs) != 2 || len(v.Tasks) != 1 ||
				!strings.Contains(v.UpdateError, "injected "+failure+" failure") {
				t.Fatalf("rollback lost state: %+v", v)
			}
			if _, err = fmt.Fprintln(in, "kept"); err != nil {
				t.Fatal(err)
			}
			if err = first.Wait(); first.ProcessState.ExitCode() != 5 || output.String() != "kept\n" {
				t.Fatal(output.String(), err)
			}
			if got := <-queued; got.code != 0 {
				t.Fatal(got)
			}
			check(t, 0, "run", "--", "true")
		})
	}
}

// The new image reads the old image's state in a separate process before
// anything is committed. A state it cannot restore must fail that check.
func TestHandoverCheckRejectsBadState(t *testing.T) {
	for _, state := range []string{`{"version":99}`, `{"version":1,"settings":["--max","-1"]}`,
		`{"version":1,"settings":[],"pool":{"next_id":1,"jobs":[{"id":1,"Count":1,"running":1}]}}`} {
		c := exec.Command(os.Args[0], "_handover-check")
		c.Stdin = strings.NewReader(state)
		if out, err := c.CombinedOutput(); err == nil {
			t.Errorf("%s accepted: %s", state, out)
		}
	}
}
