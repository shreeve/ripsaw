package main

import (
	"bytes"
	"errors"
	"fmt"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/shreeve/ripsaw/internal/pool"
)

// Job 24962 on burst (emdb:inject, -n 20292) returned with 19,654 tasks
// never started. Its stderr was discarded. Attempts stuck in uninterruptible
// ZFS I/O outlived cgroup.kill, the pool left 375 empty attempt groups
// behind, and the first such cleanup failure cancelled the whole job.
func TestCleanupFailureFailsOnlyTheAttempt(t *testing.T) {
	s := &server{pool: pool.New(4, 0, 100*time.Millisecond), jobs: make(map[*pool.Job]*batch), procs: make(map[*pool.Task]*process)}
	c := &client{out: make(chan reply, 8)}
	c.Op = "run"
	c.Spec = pool.Spec{Project: "emdb", Label: "emdb:inject", Count: 3, Weight: 1}
	j := s.pool.Add(c.Spec)
	s.jobs[j] = &batch{client: c}
	task := s.pool.Next(time.Now())
	s.procs[task] = &process{}
	s.finished(exit{task: task, code: 124, cleanup: errors.New("i/o timeout"), ended: time.Now()})
	if j.Cancelled || j.Waiting() != 2 || j.Failed != 1 || s.jobs[j] == nil {
		t.Fatalf("one stuck attempt ended the job: cancelled=%t waiting=%d failed=%d", j.Cancelled, j.Waiting(), j.Failed)
	}
	for range 2 {
		next := s.pool.Next(time.Now())
		s.procs[next] = &process{}
		s.finished(exit{task: next, ended: time.Now()})
	}
	r := <-c.out
	if r.Code != 1 || !strings.Contains(r.Error, "cgroup cleanup failed") || j.Done != 2 {
		t.Fatalf("want a failed batch naming the cleanup failure, got %+v done=%d", r, j.Done)
	}
}

// A single task reports the cleanup failure as its own 125.
func TestCleanupFailureOfSingleTask(t *testing.T) {
	s := &server{pool: pool.New(4, 0, 100*time.Millisecond), jobs: make(map[*pool.Job]*batch), procs: make(map[*pool.Task]*process)}
	c := &client{out: make(chan reply, 8)}
	c.Op = "run"
	c.Spec = pool.Spec{Project: "p", Label: "p:one", Count: 1, Weight: 1}
	j := s.pool.Add(c.Spec)
	s.jobs[j] = &batch{client: c}
	task := s.pool.Next(time.Now())
	s.procs[task] = &process{}
	s.finished(exit{task: task, cleanup: errors.New("device or resource busy"), ended: time.Now()})
	if r := <-c.out; r.Code != 125 || r.Error != "cgroup cleanup failed: device or resource busy" || r.Unstarted != 0 {
		t.Fatalf("%+v", r)
	}
}

// A client that returns before its job finished must say why on stderr,
// whatever ended it: a cancel, its own signal or a lost pool.
func TestEarlyEndReasons(t *testing.T) {
	srv := startPool(t, 1, "--max", "1")
	run := func(label string) (*exec.Cmd, *bytes.Buffer) {
		c := command("run", "-n", "5", "-l", label, "--", "sleep", "5")
		var stderr bytes.Buffer
		c.Stderr = &stderr
		if err := c.Start(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if c.ProcessState == nil {
				c.Process.Kill()
				c.Wait()
			}
		})
		return c, &stderr
	}

	c, stderr := run("why:cancel")
	v := until(t, func(v snapshot) bool { return len(v.Tasks) == 1 && len(v.Jobs) == 1 })
	check(t, 0, "cancel", strconv.Itoa(v.Jobs[0].ID))
	c.Wait()
	want := fmt.Sprintf("run %d ended early, cancelled: ripsaw cancel from pid", v.Jobs[0].ID)
	if c.ProcessState.ExitCode() != 130 || !strings.Contains(stderr.String(), want) || !strings.Contains(stderr.String(), "4 of 5 tasks never started") {
		t.Fatalf("exit %d, stderr %q", c.ProcessState.ExitCode(), stderr)
	}
	until(t, func(v snapshot) bool { return len(v.Tasks) == 0 })

	c, stderr = run("why:signal")
	v = until(t, func(v snapshot) bool { return len(v.Tasks) == 1 && len(v.Jobs) == 1 })
	c.Process.Signal(syscall.SIGTERM)
	c.Wait()
	status := c.ProcessState.Sys().(syscall.WaitStatus)
	want = fmt.Sprintf("terminated received, leaving run %d", v.Jobs[0].ID)
	if !status.Signaled() || status.Signal() != syscall.SIGTERM || !strings.Contains(stderr.String(), want) {
		t.Fatalf("status %v, stderr %q", status, stderr)
	}
	until(t, func(v snapshot) bool { return len(v.Tasks) == 0 && len(v.Jobs) == 0 })

	c, stderr = run("why:lost")
	v = until(t, func(v snapshot) bool { return len(v.Tasks) == 1 && len(v.Jobs) == 1 })
	syscall.Kill(v.Tasks[0].PID, syscall.SIGKILL)
	srv.Process.Kill()
	srv.Wait()
	c.Wait()
	want = fmt.Sprintf("lost the pool connection before run %d finished", v.Jobs[0].ID)
	if c.ProcessState.ExitCode() != 1 || !strings.Contains(stderr.String(), want) {
		t.Fatalf("exit %d, stderr %q", c.ProcessState.ExitCode(), stderr)
	}
}
