package meter

import (
	"os/exec"
	"syscall"
	"testing"
	"time"
)

// The direct child is a waiting shell. All of the interesting CPU time
// comes from its grandchild, including after the shell reaps it.
func TestFamily(t *testing.T) {
	c := exec.Command("/bin/sh", "-c", "sh -c 'i=0; while [ $i -lt 30000 ]; do i=$((i+1)); done'; sleep 5; :")
	c.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	pid := c.Process.Pid
	defer func() { syscall.Kill(-pid, syscall.SIGKILL); c.Wait() }()
	var peak time.Duration
	for i := 0; i < 20; i++ {
		time.Sleep(25 * time.Millisecond)
		got, err := Read([]int{pid})
		if err != nil {
			t.Fatal(err)
		}
		cpu, ok := got.CPU[pid]
		if !ok {
			t.Fatal("missing live root")
		}
		peak = max(peak, cpu)
		if i == 19 && cpu < 10*time.Millisecond {
			t.Fatalf("lost child CPU: %v peak %v", cpu, peak)
		}
	}
}

func TestHost(t *testing.T) {
	initial := Counters{busy: 100, idle: 50, cpus: 8}
	next := Counters{busy: 130, idle: 100, cpus: 8}
	if got := next.Since(initial); got == nil || got.Busy != 3 || got.Idle != 5 {
		t.Fatal(got)
	}
	if initial.Since(next) != nil || initial.Since(initial) != nil {
		t.Fatal("invalid interval")
	}
	a := ReadHost()
	time.Sleep(100 * time.Millisecond)
	b := ReadHost()
	t.Log(a, b)
	if got := b.Since(a); got == nil || got.CPUs < 1 || got.Busy < 0 || got.Idle < 0 || got.Runnable == nil || *got.Runnable < 0 {
		t.Fatal(got)
	}
}

// A crowd shows within seconds, one odd reading hardly moves the average, and
// an unknown count is absent instead of zero.
func TestRunnableAverage(t *testing.T) {
	now := time.Now()
	old := Counters{busy: 1, idle: 1, cpus: 8, at: now, runnable: 4}
	read := func(threads float64, averaged bool) *float64 {
		now = now.Add(100 * time.Millisecond)
		next := Counters{busy: old.busy + 1, idle: old.idle + 1, cpus: 8, at: now, runnable: threads, averaged: averaged}
		host := next.Since(old)
		old = next
		return host.Runnable
	}
	if got := read(104, false); got == nil || *got < 5 || *got > 7 {
		t.Fatal("one reading:", *got)
	}
	for range 150 {
		read(104, false)
	}
	if got := read(104, false); *got < 98 || *got > 104 {
		t.Fatal("15 seconds of 104:", *got)
	}
	if got := read(-1, false); got != nil {
		t.Fatal("unknown:", *got)
	}
	if got := read(20, false); got == nil || *got != 20 {
		t.Fatal("first after unknown:", got)
	}
	if got := read(9, true); got == nil || *got != 9 {
		t.Fatal("already averaged:", got)
	}
}
