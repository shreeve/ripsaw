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
	for _, want := range []string{" recv job=1 received_ms=", " read_us=", " post_us=", " start job=1 ", " launch_us=", " exit job=1 ", " cpu_us=", " service_us=", " drain_us=", " exit_post_us="} {
		if !strings.Contains(trace.String(), want) {
			t.Errorf("missing %q in %s", want, trace.String())
		}
	}
	if strings.Contains(trace.String(), "private-") {
		t.Fatal("trace exposed command or label")
	}
}

func TestExitTraceDistinguishesCPUAndService(t *testing.T) {
	p := pool.New(1, 0, time.Second)
	j := p.Add(pool.Spec{Count: 1})
	now := time.Now()
	task := p.Next(now)
	s := server{
		cfg: config{trace: true}, pool: p,
		jobs:  map[*pool.Job]*batch{j: {client: &client{out: make(chan reply, 1)}}},
		procs: map[*pool.Task]*process{task: {}},
	}
	file, err := os.CreateTemp(t.TempDir(), "trace")
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	stderr := os.Stderr
	defer func() { os.Stderr = stderr }()
	os.Stderr = file
	s.finished(exit{task: task, cpu: 321 * time.Microsecond, waited: now, posted: now})
	out, err := os.ReadFile(file.Name())
	if err != nil || !bytes.Contains(out, []byte(" cpu_us=321 service_us=1000 ")) {
		t.Fatal(string(out), err)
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
