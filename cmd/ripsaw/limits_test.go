package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/shreeve/ripsaw/internal/pool"
)

func TestCrossSubmissionLimit(t *testing.T) {
	// Two tokens would allow both clients to launch even before a CPU
	// reading. A shared limit is the only reason the second one must wait.
	const budget = 2
	startPool(t, budget)
	first := command("run", "-l", "app:unit", "--max-label", "1", "--", "sh", "-c",
		`while [ ! -f "$RIPSAW_HOME/release" ]; do sleep .03; done`)
	if err := first.Start(); err != nil {
		t.Fatal(err)
	}
	until(t, func(v snapshot) bool { return len(v.Tasks) == 1 })
	second := command("run", "-l", "app:unit", "--", "true")
	if err := second.Start(); err != nil {
		t.Fatal(err)
	}
	until(t, func(v snapshot) bool {
		return len(v.Jobs) == 2 && v.Jobs[1].Held == "label limit" && v.Jobs[1].MaxLabel == 1 && len(v.Tasks) == 1
	})
	check(t, 0, "run", "-l", "app:other", "--", "true")
	if err := os.WriteFile(filepath.Join(os.Getenv("RIPSAW_HOME"), "release"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := first.Wait(); err != nil {
		t.Fatal(err)
	}
	if err := second.Wait(); err != nil {
		t.Fatal(err)
	}
	until(t, func(v snapshot) bool { return len(v.Jobs) == 0 && v.Balance == budget })
}

// A need bigger than the machine lets an empty pool start one task and
// holds the next until it exits.
func TestMemoryNeed(t *testing.T) {
	startPool(t, 4)
	check(t, 2, "run", "--memory-need", "2G", "--memory-max", "1G", "--", "true")
	check(t, 2, "run", "--memory-need", "1025T", "--", "true")
	job := command("run", "-l", "app:big", "-n", "2", "--memory-need", "4T", "--", "sh", "-c",
		`while [ ! -f "$RIPSAW_HOME/release" ]; do sleep .03; done`)
	var notices bytes.Buffer
	job.Stderr = &notices
	if err := job.Start(); err != nil {
		t.Fatal(err)
	}
	until(t, func(v snapshot) bool {
		return len(v.Tasks) == 1 && len(v.Jobs) == 1 && v.Jobs[0].Held == pool.MemoryNeed &&
			v.Jobs[0].MemoryNeed == 4<<40 && v.MemoryFree != nil && v.MemoryReserved > 0
	})
	if out := check(t, 0, "status"); !strings.Contains(out, "set aside for running tasks") {
		t.Fatal(out)
	}
	check(t, 0, "run", "-l", "app:plain", "--", "true")
	if err := os.WriteFile(filepath.Join(os.Getenv("RIPSAW_HOME"), "release"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := job.Wait(); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(notices.String(), "ripsaw: note: job 1 waits for memory: a task may need 4096.0 GiB") ||
		strings.Count(notices.String(), "waits for memory") != 1 {
		t.Fatal(notices.String())
	}
}

// Jobs submitted together into an idle pool are checked against a fresh
// reading: only the first starts.
func TestMemoryNeedFreshReading(t *testing.T) {
	startPool(t, 4)
	for range 3 {
		check(t, 0, "run", "-l", "app:big", "--detach", "--memory-need", "4T", "--", "sh", "-c",
			`while [ ! -f "$RIPSAW_HOME/release" ]; do sleep .03; done`)
	}
	until(t, func(v snapshot) bool {
		return len(v.Jobs) == 3 && len(v.Tasks) == 1 && v.Jobs[1].Held == pool.MemoryNeed && v.Jobs[2].Held == pool.MemoryNeed
	})
	if err := os.WriteFile(filepath.Join(os.Getenv("RIPSAW_HOME"), "release"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	until(t, func(v snapshot) bool { return len(v.Jobs) == 0 })
}

// A disk need bigger than any filesystem lets an empty pool start one task
// and holds the next. A smaller need waits only while the big task runs,
// and a job without a need never waits for disk space.
func TestDiskNeed(t *testing.T) {
	startPool(t, 4)
	check(t, 2, "run", "--disk-need", "1025T", "--", "true")
	big := command("run", "-l", "app:big", "-n", "2", "--disk-need", "1000T", "--", "sh", "-c",
		`while [ ! -f "$RIPSAW_HOME/release" ]; do sleep .03; done`)
	if err := big.Start(); err != nil {
		t.Fatal(err)
	}
	until(t, func(v snapshot) bool {
		return len(v.Tasks) == 1 && len(v.Jobs) == 1 && v.Jobs[0].Held == pool.DiskSpace &&
			v.Jobs[0].DiskNeed == 1000<<40 && v.Jobs[0].DiskFree != nil && v.Jobs[0].DiskReserved == 1000<<40
	})
	if out := check(t, 0, "status"); !strings.Contains(out, "disk space (1024000.0 GiB each") {
		t.Fatal(out)
	}
	// The first reading with it waiting holds the big job behind it, and
	// tells its submitter why it waits.
	small := command("run", "-l", "app:small", "--disk-need", "1M", "--", "true")
	var notices bytes.Buffer
	small.Stderr = &notices
	if err := small.Start(); err != nil {
		t.Fatal(err)
	}
	until(t, func(v snapshot) bool {
		return len(v.Jobs) == 2 && v.Jobs[1].Held == pool.DiskSpace && v.Jobs[0].Held == pool.DiskTurn
	})
	check(t, 0, "run", "-l", "app:plain", "--", "true")
	if err := os.WriteFile(filepath.Join(os.Getenv("RIPSAW_HOME"), "release"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := small.Wait(); err != nil {
		t.Fatal(err)
	}
	if err := big.Wait(); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(notices.String(), "waits for disk space: a task may write 1 MiB") ||
		strings.Count(notices.String(), "waits for disk space") != 1 {
		t.Fatal(notices.String())
	}
	t.Setenv("RIPSAW_ACTIVE", "1")
	check(t, 2, "run", "--disk-need", "1G", "--", "true")
}

func TestRefuseUnsupportedLimit(t *testing.T) {
	if macWatchdog() {
		t.Skip("macOS enforces --memory-max with the pool's memory watchdog")
	}
	private(t)
	srv := command("serve", "--cgroup=off")
	if err := srv.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		srv.Process.Signal(os.Interrupt)
		srv.Wait()
	}()
	until(t, func(v snapshot) bool { return v.PID == srv.Process.Pid })
	msg := check(t, 2, "run", "--memory-max", "1G", "--", "echo", "EXECUTED")
	if !strings.Contains(msg, "delegated") || strings.Contains(msg, "EXECUTED") {
		t.Fatal(msg)
	}
	check(t, 2, "run", "--detach", "--memory-max", "1G", "--", "true")
	if entries, err := filepath.Glob(filepath.Join(os.Getenv("RIPSAW_HOME"), "job-*")); err != nil || len(entries) != 0 {
		t.Fatalf("unaccepted request left output directories: %v %v", entries, err)
	}
	check(t, 2, "run", "--max-label", "-1", "--", "true")
	t.Setenv("RIPSAW_ACTIVE", "1")
	for _, arg := range []string{"--max-label=1", "--memory-max=512M", "--memory-need=256M"} {
		check(t, 2, "run", arg, "--", "true")
	}
}

func TestMemorySize(t *testing.T) {
	for value, want := range map[string]int64{"4096": 4096, "8k": 8192, "256M": 256 << 20, "8G": 8 << 30, "4T": 4 << 40} {
		if n, err := memorySize(value); err != nil || n != want {
			t.Errorf("%q = %d, %v", value, n, err)
		}
	}
	for _, value := range []string{"", "-1", "0", "0G", "1 GB", "0.5G", "X", "8388608T", "9223372036854775808"} {
		if _, err := memorySize(value); err == nil {
			t.Errorf("accepted %q", value)
		}
	}
}

func TestRejectEmptyCPUSelection(t *testing.T) {
	private(t)
	check(t, 2, "run", "--on", "", "--", "true")
	t.Setenv("RIPSAW_ACTIVE", "1")
	check(t, 2, "run", "--on", "0", "--", "true")
}
