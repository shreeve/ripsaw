package main

import (
	"testing"
	"time"

	"github.com/shreeve/ripsaw/internal/cgroup"
	"github.com/shreeve/ripsaw/internal/pool"
	"github.com/shreeve/ripsaw/internal/pressure"
)

func TestOutOfMemoryKillHoldsForAMinute(t *testing.T) {
	s := &server{}
	now := time.Now()
	normal := pressure.Reading{State: pressure.Normal}
	// The first count is only a baseline: earlier kills are history.
	if r := s.afterKills(normal, now, 33, pressure.OOMPool, true); r.State != pressure.Normal {
		t.Fatalf("baseline: %+v", r)
	}
	if r := s.afterKills(normal, now.Add(time.Second), 33, pressure.OOMPool, true); r.State != pressure.Normal {
		t.Fatalf("no new kill: %+v", r)
	}
	kill := now.Add(2 * time.Second)
	if r := s.afterKills(normal, kill, 34, pressure.OOMPool, true); r.State != pressure.High || r.Cause != pressure.CauseOOM {
		t.Fatalf("kill: %+v", r)
	}
	// An unreadable count neither starts nor ends the hold.
	if r := s.afterKills(normal, kill.Add(30*time.Second), 0, "", false); r.State != pressure.High {
		t.Fatalf("held: %+v", r)
	}
	if r := s.afterKills(normal, kill.Add(pressure.OOMHold), 34, pressure.OOMPool, true); r.State != pressure.Normal {
		t.Fatalf("released: %+v", r)
	}
	// A counter reset, as after a cgroup is recreated, is a new baseline.
	if r := s.afterKills(normal, kill.Add(2*time.Minute), 2, pressure.OOMPool, true); r.State != pressure.Normal {
		t.Fatalf("reset: %+v", r)
	}
	if r := s.afterKills(normal, kill.Add(3*time.Minute), 3, pressure.OOMPool, true); r.State != pressure.High {
		t.Fatalf("kill after reset: %+v", r)
	}
}

// A task's own limit is its own failure. A kill from above holds new work
// and names what ran out, even when the pool's own count did not rise.
func TestMemoryKillWords(t *testing.T) {
	s := &server{}
	task := &pool.Task{Job: &pool.Job{}}
	now := time.Now()
	normal := pressure.Reading{State: pressure.Normal}
	s.afterKills(normal, now, 5, pressure.OOMPool, true)
	if s.memoryKill(task, cgroup.NoKill) != "" || s.memoryKill(task, cgroup.LimitKill) != "memory limit" {
		t.Fatal("own limit")
	}
	if r := s.afterKills(normal, now, 5, pressure.OOMPool, true); r.State != pressure.Normal {
		t.Fatalf("own limit held new work: %+v", r)
	}
	if s.memoryKill(task, cgroup.HostKill) != "host out of memory" {
		t.Fatal("host")
	}
	if r := s.afterKills(normal, time.Now(), 5, pressure.OOMPool, true); r.Cause != pressure.CauseOOM || r.OOMScope != pressure.OOMHost {
		t.Fatalf("host kill: %+v", r)
	}
	if s.memoryKill(task, cgroup.PoolKill) != "pool out of memory" {
		t.Fatal("pool")
	}
	if r := s.afterKills(normal, time.Now(), 6, pressure.OOMPool, true); r.OOMScope != pressure.OOMPool {
		t.Fatalf("pool kill: %+v", r)
	}
}
