package main

import (
	"os/exec"
	"syscall"
	"testing"
	"time"

	"github.com/shreeve/ripsaw/internal/pool"
)

func TestDemandUsesAcceptedCPUIntervals(t *testing.T) {
	cmd := exec.Command("sleep", "30")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { cmd.Process.Kill(); cmd.Wait() }()
	p := pool.New(1, 0, 10*time.Second)
	j := p.Add(pool.Spec{Count: 1})
	task := p.Next(time.Now().Add(-time.Minute))
	r := &process{pid: cmd.Process.Pid}
	s := server{pool: p, procs: map[*pool.Task]*process{task: r}}
	s.sample()
	if task.Pending || r.demand != nil {
		t.Fatal("first reading should establish a baseline")
	}
	s.sample()
	if r.demand != nil {
		t.Fatalf("short sample updated demand without updating CPU: %+v", r.demand)
	}
	p.Configure(1, 0, 20*time.Millisecond)
	time.Sleep(30 * time.Millisecond)
	s.sample()
	if r.demand == nil || r.demand.IntervalMS < 25 || r.demand.Partial {
		t.Fatalf("missing full interval %+v", r.demand)
	}
	if j.Running != 1 {
		t.Fatal("lost sleeper")
	}
}
