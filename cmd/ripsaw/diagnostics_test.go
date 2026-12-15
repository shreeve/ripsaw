package main

import (
	"bytes"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/shreeve/ripsaw/internal/pool"
)

func TestTraceRequestTiming(t *testing.T) {
	private(t)
	srv := command("serve", "--trace")
	var trace bytes.Buffer
	srv.Stderr = &trace
	if err := srv.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if srv.ProcessState == nil {
			srv.Process.Signal(os.Interrupt)
			srv.Wait()
		}
	}()
	until(t, func(v snapshot) bool { return v.PID == srv.Process.Pid })
	check(t, 0, "run", "-l", "private-label:test", "--", "true", "private-argument")
	check(t, 0, "stop")
	if err := srv.Wait(); err != nil {
		t.Fatal(err, trace.String())
	}
	for _, want := range []string{" recv job=1 received_ms=", " read_us=", " post_us=", " start job=1 ", " launch_us=", " exit job=1 "} {
		if !strings.Contains(trace.String(), want) {
			t.Errorf("missing %q in %s", want, trace.String())
		}
	}
	if strings.Contains(trace.String(), "private-") {
		t.Fatal("trace exposed command or label")
	}
}

func TestWarningFollowsLiveMisses(t *testing.T) {
	p := pool.New(2, 0, 100*time.Millisecond)
	s := server{pool: p, jobs: make(map[*pool.Job]*batch), procs: make(map[*pool.Task]*process)}
	for _, project := range []string{"a", "b"} {
		j := p.Add(pool.Spec{Project: project, Count: 1})
		s.jobs[j] = &batch{client: &client{out: make(chan reply, 1)}}
	}
	now := time.Now()
	first, second := p.Next(now), p.Next(now)
	// Neither impossible PID has a family reading.
	s.procs[first] = &process{pid: 1 << 30}
	s.procs[second] = &process{pid: 1<<30 + 1}
	for i := 1; i <= 4; i++ {
		s.sample()
		v := s.status()
		if v.Warning == "" || strings.Contains(v.Warning, "fallback") != (i >= 3) || first.Misses != i {
			t.Errorf("miss %d, got warning %q and count %d", i, v.Warning, first.Misses)
		}
	}
	s.finished(exit{task: first})
	if v := s.status(); !strings.Contains(v.Warning, "fallback") {
		t.Errorf("still missing one reading, got %q", v.Warning)
	}
	s.finished(exit{task: second})
	if v := s.status(); v.Warning != "" {
		t.Errorf("stale warning when idle: %q", v.Warning)
	}
}
