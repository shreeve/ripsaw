package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/shreeve/ripsaw/internal/cpuset"
	"github.com/shreeve/ripsaw/internal/pool"
)

func allowedCPUs(t *testing.T, pid int) cpuset.Set {
	t.Helper()
	data, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/status")
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range strings.Split(string(data), "\n") {
		if list, ok := strings.CutPrefix(line, "Cpus_allowed_list:"); ok {
			set, err := cpuset.Parse(strings.TrimSpace(list))
			if err != nil {
				t.Fatal(err)
			}
			return set
		}
	}
	t.Fatal("no Cpus_allowed_list")
	return nil
}

// Move a real session off one CPU, verify with a clean pass, and restore.
func TestMoveOffAndBack(t *testing.T) {
	base := ownCPUs()
	if len(base) < 2 {
		t.Skip("needs two CPUs")
	}
	reserved := base[:1]
	cmd := exec.Command("sh", "-c", "sleep 30 & wait")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL); cmd.Wait() }()
	task := &pool.Task{Job: &pool.Job{}}
	s := &server{procs: map[*pool.Task]*process{task: {pid: cmd.Process.Pid}}}
	var pids []int
	for stop := time.Now().Add(5 * time.Second); len(pids) < 2; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(stop) {
			t.Fatal("no child", pids)
		}
		pids = s.families([]*pool.Task{task})[task]
	}
	moved := make(map[int]cpuset.Set)
	if n, err := moveOff(pids, reserved, moved); err != nil || n < 2 {
		t.Fatal(n, err)
	}
	if n, err := moveOff(s.families([]*pool.Task{task})[task], reserved, moved); err != nil || n != 0 {
		t.Fatal("a second pass should verify:", n, err)
	}
	for _, pid := range pids {
		if got := allowedCPUs(t, pid); !got.Equal(base.Minus(reserved)) {
			t.Fatalf("pid %d on %s", pid, got)
		}
	}
	moveBack(pids, reserved, base, moved)
	for _, pid := range pids {
		if got := allowedCPUs(t, pid); !got.Equal(base) {
			t.Fatalf("pid %d not restored: %s", pid, got)
		}
	}
}

// A partitioned solo runs beside a live task instead of draining it. The
// task moves off the reserved CPU, a new job starts outside it, and both
// get the CPU back when the solo ends.
func TestPartitionedSoloLinux(t *testing.T) {
	base := ownCPUs()
	if len(base) < 2 {
		t.Skip("needs two CPUs")
	}
	reserved := base[len(base)-1:]
	startPool(t, 2)
	home := os.Getenv("RIPSAW_HOME")
	release := func(name string) {
		if err := os.WriteFile(filepath.Join(home, name), nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	spin := background(t, new(bytes.Buffer), new(bytes.Buffer), "run", "-l", "app:spin", "--", "sh", "-c", `while [ ! -f "$RIPSAW_HOME/go" ]; do [ -d "$RIPSAW_HOME" ] || exit 1; sleep .02; done`)
	v := until(t, func(v snapshot) bool { return len(v.Tasks) == 1 })
	spinPID := v.Tasks[0].PID
	mask := `grep Cpus_allowed_list /proc/self/status | cut -f2`
	var soloOut, soloErr bytes.Buffer
	solo := background(t, &soloOut, &soloErr, "run", "--solo", "--on", reserved.String(), "-l", "bench:t", "--", "sh", "-c",
		mask+`; while [ ! -f "$RIPSAW_HOME/end" ]; do [ -d "$RIPSAW_HOME" ] || exit 1; sleep .02; done`)
	v = until(t, func(v snapshot) bool { return v.Solo != nil && v.Solo.State == "active" && len(v.Tasks) == 2 })
	if v.Solo.CPUs != reserved.String() || v.Solo.Moved != 1 || v.Solo.OthersCPUs != base.Minus(reserved).String() {
		t.Fatalf("%+v", v.Solo)
	}
	if got := allowedCPUs(t, spinPID); !got.Equal(base.Minus(reserved)) {
		t.Fatal("running task not moved:", got)
	}
	if got := strings.TrimSpace(check(t, 0, "run", "-l", "app:new", "--", "sh", "-c", mask)); got != base.Minus(reserved).String() {
		t.Fatal("new task not started outside the reservation:", got)
	}
	release("end")
	if err := solo.Wait(); err != nil {
		t.Fatal(err, soloErr.String())
	}
	if strings.TrimSpace(soloOut.String()) != reserved.String() || !strings.Contains(soloErr.String(), "on CPUs "+reserved.String()+" active") {
		t.Fatal(soloOut.String(), soloErr.String())
	}
	until(t, func(v snapshot) bool { return v.Solo == nil })
	if got := allowedCPUs(t, spinPID); !got.Equal(base) {
		t.Fatal("reserved CPU not given back:", got)
	}
	release("go")
	if err := spin.Wait(); err != nil {
		t.Fatal(err)
	}
}

// A handover while a partitioned solo holds its CPUs keeps the reservation
// in force, starts new work outside it, and gives the moved task its CPUs
// back when the solo ends in the new image.
func TestPartitionSurvivesHandover(t *testing.T) {
	base := ownCPUs()
	if len(base) < 2 {
		t.Skip("needs two CPUs")
	}
	reserved := base[len(base)-1:]
	t.Setenv("RIPSAW_TEST_HANDOFF", "1")
	startPool(t, 2)
	home := os.Getenv("RIPSAW_HOME")
	release := func(name string) {
		if err := os.WriteFile(filepath.Join(home, name), nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	spin := background(t, new(bytes.Buffer), new(bytes.Buffer), "run", "-l", "app:spin", "--", "sh", "-c", `while [ ! -f "$RIPSAW_HOME/go" ]; do [ -d "$RIPSAW_HOME" ] || exit 1; sleep .02; done`)
	v := until(t, func(v snapshot) bool { return len(v.Tasks) == 1 })
	spinPID := v.Tasks[0].PID
	mask := `grep Cpus_allowed_list /proc/self/status | cut -f2`
	var soloErr bytes.Buffer
	solo := background(t, new(bytes.Buffer), &soloErr, "run", "--solo", "--on", reserved.String(), "-l", "bench:t", "--", "sh", "-c",
		`while [ ! -f "$RIPSAW_HOME/end" ]; do [ -d "$RIPSAW_HOME" ] || exit 1; sleep .02; done`)
	until(t, func(v snapshot) bool { return v.Solo != nil && v.Solo.State == "active" && v.Solo.Moved == 1 })
	if !requestUpgrade(t).Reload {
		t.Fatal("no handover")
	}
	v = until(t, func(v snapshot) bool { return v.PoolRelease == "v0.0.1" })
	if v.Solo == nil || v.Solo.CPUs != reserved.String() || v.Solo.Moved != 1 || v.Solo.OthersCPUs != base.Minus(reserved).String() {
		t.Fatalf("reservation lost: %+v", v.Solo)
	}
	if got := allowedCPUs(t, spinPID); !got.Equal(base.Minus(reserved)) {
		t.Fatal("moved task changed:", got)
	}
	if got := strings.TrimSpace(check(t, 0, "run", "-l", "app:new", "--", "sh", "-c", mask)); got != base.Minus(reserved).String() {
		t.Fatal("new task not started outside the reservation:", got)
	}
	release("end")
	if err := solo.Wait(); err != nil {
		t.Fatal(err, soloErr.String())
	}
	until(t, func(v snapshot) bool { return v.Solo == nil })
	if got := allowedCPUs(t, spinPID); !got.Equal(base) {
		t.Fatal("reserved CPU not given back after the handover:", got)
	}
	release("go")
	if err := spin.Wait(); err != nil {
		t.Fatal(err)
	}
}
