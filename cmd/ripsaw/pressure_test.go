package main

import (
	"context"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/shreeve/ripsaw/internal/pressure"
)

// Only the pressure reading is scripted. Keep the real event loop, family
// meter, private socket, CLI, process lifetime, and cancellation.
func startPressurePool(t *testing.T, cfg config, initial int32) *atomic.Int32 {
	t.Helper()
	private(t)
	level := &atomic.Int32{}
	level.Store(initial)
	path, err := endpoint()
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		done <- servePool(path, cfg, func() pressure.Reading { return pressure.Darwin(int(level.Load())) })
	}()
	t.Cleanup(func() {
		until(t, func(v snapshot) bool { return len(v.Jobs) == 0 })
		check(t, 0, "stop")
		if err := <-done; err != nil {
			t.Error(err)
		}
	})
	for deadline := time.Now().Add(3 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		if _, err := os.Stat(path); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("test pool did not start")
		}
	}
	return level
}

func TestPressureBeforeFirstTick(t *testing.T) {
	startPressurePool(t, config{budget: 2, period: time.Minute}, 4)
	v := readSettings(t, "status")
	mem := v["memory"].(map[string]any)
	if v["memory_pressure"] != true || mem["state"] != "critical" || mem["value"] != float64(4) || mem["threshold"] != float64(4) {
		t.Fatalf("missed startup pressure %v", v)
	}
}

// Observe both the guard below the ordinary ceiling and the requirements
// for automatic expansion. A pressure change alone must wake the probe.
func TestMemoryPressureRecovery(t *testing.T) {
	for _, tc := range []struct {
		name            string
		sleepers        int
		first, recovery int32
		state           pressure.Level
		reason          string
		guard           bool
	}{
		{"ordinary", 1, 4, 2, pressure.Critical, "memory pressure", true},
		{"expansion", 4, 2, 1, pressure.Warning, "memory warning", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			level := startPressurePool(t, config{budget: 1, period: 40 * time.Millisecond}, 1)
			sleeper := command("run", "-n", strconv.Itoa(tc.sleepers), "--", "sleep", "20")
			if err := sleeper.Start(); err != nil {
				t.Fatal(err)
			}
			defer func() { sleeper.Process.Kill(); sleeper.Wait() }()
			first := until(t, func(v snapshot) bool {
				return len(v.Tasks) == tc.sleepers && v.Balance == 1 && v.Memory.State == pressure.Normal
			})
			level.Store(tc.first)
			until(t, func(v snapshot) bool { return v.Memory.State == tc.state && v.Pressure == tc.guard })
			ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
			defer cancel()
			probe := exec.CommandContext(ctx, os.Args[0], "run", "-l", "probe:check", "--", "echo", "ok")
			var out strings.Builder
			probe.Stdout = &out
			if err := probe.Start(); err != nil {
				t.Fatal(err)
			}
			defer func() {
				if probe.ProcessState == nil {
					probe.Process.Kill()
					probe.Wait()
				}
			}()
			waiting := func(v snapshot) bool {
				return len(v.Tasks) == tc.sleepers && len(v.Jobs) == 2 && v.Balance == 1 && v.Jobs[1].Waiting == 1
			}
			until(t, func(v snapshot) bool { return waiting(v) && v.Jobs[1].Held == tc.reason })
			if s := check(t, 0, "status"); !strings.Contains(s, "Memory "+string(tc.state)) || !strings.Contains(s, tc.reason) {
				t.Fatal(s)
			}
			level.Store(-1)
			why := "memory reading unavailable"
			if tc.guard {
				why = "memory pressure"
			}
			until(t, func(v snapshot) bool {
				return waiting(v) && v.Memory.State == pressure.Unknown && v.MemoryAge >= 80 && v.Pressure == tc.guard && v.Jobs[1].Held == why
			})
			level.Store(tc.recovery)
			// No status requests between recovery and completion.
			if err := probe.Wait(); err != nil || out.String() != "ok\n" {
				t.Fatalf("probe %q: %v", out.String(), err)
			}
			end := until(t, func(v snapshot) bool {
				return len(v.Jobs) == 1 && v.Balance == 1 && !v.Pressure && v.Memory.State == pressure.Darwin(int(tc.recovery)).State
			})
			if len(end.Tasks) != len(first.Tasks) {
				t.Fatal("live tasks changed")
			}
			for i, t1 := range first.Tasks {
				if end.Tasks[i].PID != t1.PID {
					t.Fatal("restarted a sleeping process")
				}
			}
		})
	}
}
