package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strconv"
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
		`while [ ! -f "$RIPSAW_HOME/release" ]; do [ -d "$RIPSAW_HOME" ] || exit 1; sleep .03; done`)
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
		`while [ ! -f "$RIPSAW_HOME/release" ]; do [ -d "$RIPSAW_HOME" ] || exit 1; sleep .03; done`)
	var notices bytes.Buffer
	job.Stderr = &notices
	if err := job.Start(); err != nil {
		t.Fatal(err)
	}
	until(t, func(v snapshot) bool {
		return len(v.Tasks) == 1 && len(v.Jobs) == 1 && v.Jobs[0].Held == pool.MemoryNeed &&
			v.Jobs[0].MemoryNeed == 4<<40 && v.MemoryFree != nil && v.MemoryReserved > 0
	})
	v := until(t, func(v snapshot) bool { return v.MemoryTurn != nil })
	if turn := *v.MemoryTurn; turn.Run != v.Jobs[0].ID || turn.Label != "app:big" || turn.Need != 4<<40 || turn.Source != "declared" ||
		v.Jobs[0].MemorySetAside == 0 || v.Jobs[0].MemorySetAside > 4<<40 {
		t.Fatalf("%+v %+v", turn, v.Jobs[0])
	}
	out := check(t, 0, "status")
	for _, want := range []string{"set aside for running tasks", "Memory turn  run 1 app:big needs 4096.0 GB (declared)",
		"of 1 × 4096.0 GB (declared)"} {
		if !strings.Contains(out, want) {
			t.Fatalf("no %q in\n%s", want, out)
		}
	}
	check(t, 0, "run", "-l", "app:plain", "--", "true")
	if err := os.WriteFile(filepath.Join(os.Getenv("RIPSAW_HOME"), "release"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := job.Wait(); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(notices.String(), "ripsaw: note: run 1 waits for memory: a task may need 4096.0 GB") ||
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
			`while [ ! -f "$RIPSAW_HOME/release" ]; do [ -d "$RIPSAW_HOME" ] || exit 1; sleep .03; done`)
	}
	until(t, func(v snapshot) bool {
		return len(v.Jobs) == 3 && len(v.Tasks) == 1 && v.Jobs[1].Held == pool.MemoryNeed && v.Jobs[2].Held == pool.MemoryNeed
	})
	if err := os.WriteFile(filepath.Join(os.Getenv("RIPSAW_HOME"), "release"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	until(t, func(v snapshot) bool { return len(v.Jobs) == 0 })
}

// A need that never fits waits even in an empty pool, and says why once.
// A running task sets aside its whole need: a smaller need waits behind it
// until it exits, a job without a need does not, and an empty pool starts
// a need that fits without the margin.
func TestDiskNeed(t *testing.T) {
	startPool(t, 4)
	check(t, 2, "run", "--disk-need", "1025T", "--", "true")
	huge := command("run", "-l", "app:huge", "--disk-need", "1000T", "--", "true")
	var notices bytes.Buffer
	huge.Stderr = &notices
	if err := huge.Start(); err != nil {
		t.Fatal(err)
	}
	v := until(t, func(v snapshot) bool {
		return len(v.Jobs) == 1 && len(v.Tasks) == 0 && v.Jobs[0].Held == pool.DiskSpace &&
			v.Jobs[0].DiskNeed == 1000<<40 && v.Jobs[0].DiskFree != nil
	})
	free := *v.Jobs[0].DiskFree
	check(t, 0, "cancel", strconv.Itoa(v.Jobs[0].ID))
	huge.Wait()
	if !strings.Contains(notices.String(), "waits for disk space: a task may write 1024000.0 GB") ||
		strings.Count(notices.String(), "waits for disk space") != 1 {
		t.Fatal(notices.String())
	}
	if free < 4<<30 {
		t.Skip("less than 4 GB free here")
	}
	// Leave 1 GB of slack for other writers on this disk.
	need := strconv.FormatUint(free-1<<30, 10)
	big := background(t, new(bytes.Buffer), new(bytes.Buffer), "run", "-l", "app:big", "-n", "2", "--disk-need", need, "--", "sh", "-c", gated)
	until(t, func(v snapshot) bool {
		return len(v.Tasks) == 1 && len(v.Jobs) == 1 && v.Jobs[0].Held == pool.DiskSpace
	})
	if out := check(t, 0, "status"); !strings.Contains(out, "disk space (") {
		t.Fatal(out)
	}
	small := background(t, new(bytes.Buffer), new(bytes.Buffer), "run", "-l", "app:small", "--disk-need", "1M", "--", "true")
	until(t, func(v snapshot) bool {
		return len(v.Jobs) == 2 && v.Jobs[1].Held == pool.DiskSpace && v.Jobs[0].Held == pool.DiskTurn
	})
	check(t, 0, "run", "-l", "app:plain", "--", "true")
	releaseTask(t, 1)
	if err := small.Wait(); err != nil {
		t.Fatal(err)
	}
	until(t, func(v snapshot) bool { return len(v.Tasks) == 1 && v.Tasks[0].Index == 2 })
	releaseTask(t, 2)
	if err := big.Wait(); err != nil {
		t.Fatal(err)
	}
	t.Setenv("RIPSAW_ACTIVE", "1")
	if out := check(t, 2, "run", "--disk-need", "1G", "--", "true"); !strings.Contains(out, "outermost run") {
		t.Fatal(out)
	}
}

// A reserve set on the pool holds a need that would leave less free, even
// in an empty pool, and none restores the default margin.
func TestDiskReserveSet(t *testing.T) {
	startPool(t, 4)
	check(t, 2, "set", "--disk-reserve", "1025T")
	check(t, 2, "set", "--disk-reserve", "lots")
	if out := check(t, 0, "set", "--disk-reserve", "1000T"); !strings.Contains(out, "Disk reserve  1024000.0 GB kept free") {
		t.Fatal(out)
	}
	if out := check(t, 0, "status", "--json"); !strings.Contains(out, `"disk_reserve_bytes":1099511627776000`) {
		t.Fatal(out)
	}
	var notices bytes.Buffer
	small := background(t, new(bytes.Buffer), &notices, "run", "-l", "app:small", "--disk-need", "1M", "--", "true")
	until(t, func(v snapshot) bool {
		return len(v.Jobs) == 1 && len(v.Tasks) == 0 && v.Jobs[0].Held == pool.DiskSpace
	})
	check(t, 0, "run", "-l", "app:plain", "--", "true")
	check(t, 0, "set", "--disk-reserve", "none")
	if err := small.Wait(); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(notices.String(), "1024000.0 GB kept free (set --disk-reserve)") {
		t.Fatal(notices.String())
	}
	if out := check(t, 0, "status"); strings.Contains(out, "Disk reserve") {
		t.Fatal(out)
	}
}

// A job on a filesystem the pool has not read yet is checked before its
// first start, even less than a sample after another filesystem's reading
// (the v0.4.1 review's repro). macOS /dev is a filesystem with no free space.
func TestDiskNeedNewFilesystem(t *testing.T) {
	_, here, _ := freeSpace(".")
	if free, dev, ok := freeSpace("/dev"); !ok || free >= 1<<20 || dev == here {
		t.Skip("needs /dev as a separate filesystem with no free space")
	}
	startPool(t, 4, "--sample", "1s")
	a := background(t, new(bytes.Buffer), new(bytes.Buffer), "run", "-l", "app:a", "--disk-need", "1M", "--", "sh", "-c", gated)
	until(t, func(v snapshot) bool { return len(v.Tasks) == 1 })
	b := command("run", "-l", "app:b", "--disk-need", "1M", "--", "true")
	b.Dir = "/dev"
	if err := b.Start(); err != nil {
		t.Fatal(err)
	}
	until(t, func(v snapshot) bool { return len(v.Jobs) == 2 && v.Jobs[1].Held == pool.DiskSpace })
	check(t, 0, "cancel", "2")
	b.Wait()
	releaseTask(t, 1)
	if err := a.Wait(); err != nil {
		t.Fatal(err)
	}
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
	for value, want := range map[string]int64{"4096": 4096, "8k": 8192, "256M": 256 << 20, "8G": 8 << 30, "4T": 4 << 40, "6GB": 6 << 30, "6gib": 6 << 30, "512mb": 512 << 20} {
		if n, err := memorySize(value); err != nil || n != want {
			t.Errorf("%q = %d, %v", value, n, err)
		}
	}
	for _, value := range []string{"", "-1", "0", "0G", "1 GB", "0.5G", "X", "8388608T", "9223372036854775808", "B", "GB", "6B", "6GI", "6BB"} {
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
