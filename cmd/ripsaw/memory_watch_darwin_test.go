package main

import (
	"strings"
	"testing"
	"time"
)

// A task that grows past --memory-max is stopped within a sample or two,
// with its children, and fails with the memory-limit diagnostic.
func TestMacMemoryWatchdogStopsRunaway(t *testing.T) {
	startPool(t, 2)
	began := time.Now()
	msg := check(t, codeMemory, "run", "-l", "app:mem", "--memory-max", "64M", "--", "sh", "-c",
		`perl -e '$x = "a" x (512*1024*1024); sleep 60' & perl -e 'sleep 60'; wait`)
	if !strings.Contains(msg, "memory limit") {
		t.Fatalf("missing diagnostic: %q", msg)
	}
	if took := time.Since(began); took > 20*time.Second {
		t.Fatalf("runaway lived %v", took)
	}
	until(t, func(v snapshot) bool { return len(v.Jobs) == 0 && len(v.Tasks) == 0 })
	// A task under its limit is untouched.
	check(t, 0, "run", "-l", "app:mem", "--memory-max", "512M", "--", "perl", "-e", `$x = "a" x (8*1024*1024)`)
}
