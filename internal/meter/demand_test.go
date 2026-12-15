package meter

import (
	"testing"
	"time"
)

func TestRunnableTimeIsNotCPU(t *testing.T) {
	at := time.Now()
	from := Observation{at, map[int]activity{
		10: {91, 2 * time.Second, 3 * time.Second},
		11: {92, time.Second, time.Second},
	}}
	to := Observation{at.Add(time.Second), map[int]activity{
		10: {91, 5 * time.Second, 12 * time.Second},
		11: {92, 2 * time.Second, 3 * time.Second},
	}}
	// Eleven runnable threads, four CPUs delivered and seven waiting.
	got := to.Since(from)
	if got == nil || got.Runnable != 11 || got.Waiting != 7 || got.IntervalMS != 1000 || got.Partial {
		t.Fatal(got)
	}
	if got := to.Since(to); got != nil {
		t.Fatal("reported a zero-length interval")
	}
	// One process vanishes. The remaining process reaps it, but the new
	// family total cannot be used as that process's own CPU counter.
	r := Reading{CPU: map[int]time.Duration{10: 30 * time.Second}, live: map[int]map[int]activity{10: {10: {91, 5 * time.Second, 12 * time.Second}}}}
	got = r.Observe(10, at.Add(time.Second)).Since(from)
	if got == nil || !got.Partial || got.Waiting != 6 || got.Runnable != 9 {
		t.Fatal(got)
	}
}

func TestDemandNeverInheritsAReusedPID(t *testing.T) {
	at := time.Now()
	prev := Observation{at, map[int]activity{10: {6, 20, 35}}}
	for _, next := range []activity{{}, {7, 80, 95}, {6, 19, 36}, {6, 25, 34}} {
		current := Observation{at.Add(time.Second), map[int]activity{10: next}}
		if got := current.Since(prev); got != nil {
			t.Fatalf("unexpected demand for %#v: %+v", next, got)
		}
	}
	now := Observation{at.Add(time.Second), map[int]activity{10: {6, 20, 35}}}
	if got := now.Since(prev); got == nil || got.Runnable != 0 || got.Waiting != 0 || got.Partial {
		t.Fatal("sleep", got)
	}
}
