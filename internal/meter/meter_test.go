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
	initial := Counters{100, 50, 8}
	next := Counters{130, 100, 8}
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
	if got := b.Since(a); got == nil || got.CPUs < 1 || got.Busy < 0 || got.Idle < 0 {
		t.Fatal(got)
	}
}
