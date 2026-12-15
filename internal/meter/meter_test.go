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
