package main

import (
	"testing"
	"time"

	"github.com/shreeve/ripsaw/internal/pressure"
)

func TestOutOfMemoryKillHoldsForAMinute(t *testing.T) {
	s := &server{}
	now := time.Now()
	normal := pressure.Reading{State: pressure.Normal}
	// The first count is only a baseline: earlier kills are history.
	if r := s.afterKills(normal, now, 33, true); r.State != pressure.Normal {
		t.Fatalf("baseline: %+v", r)
	}
	if r := s.afterKills(normal, now.Add(time.Second), 33, true); r.State != pressure.Normal {
		t.Fatalf("no new kill: %+v", r)
	}
	kill := now.Add(2 * time.Second)
	if r := s.afterKills(normal, kill, 34, true); r.State != pressure.High || r.Cause != pressure.CauseOOM {
		t.Fatalf("kill: %+v", r)
	}
	// An unreadable count neither starts nor ends the hold.
	if r := s.afterKills(normal, kill.Add(30*time.Second), 0, false); r.State != pressure.High {
		t.Fatalf("held: %+v", r)
	}
	if r := s.afterKills(normal, kill.Add(pressure.OOMHold), 34, true); r.State != pressure.Normal {
		t.Fatalf("released: %+v", r)
	}
	// A counter reset, as after a cgroup is recreated, is a new baseline.
	if r := s.afterKills(normal, kill.Add(2*time.Minute), 2, true); r.State != pressure.Normal {
		t.Fatalf("reset: %+v", r)
	}
	if r := s.afterKills(normal, kill.Add(3*time.Minute), 3, true); r.State != pressure.High {
		t.Fatalf("kill after reset: %+v", r)
	}
}
