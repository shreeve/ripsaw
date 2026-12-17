package pool

import (
	"testing"
	"time"
)

// On pop the budget showed +4.8 while programs outside Ripsaw held the
// host's idle CPUs. Available is capped by host idle and admission uses it.
func TestHostIdleCapsAvailable(t *testing.T) {
	p := New(10, 0, tick)
	p.Add(Spec{Project: "a", Count: 4})
	x := launch(t, p, start)
	read := map[*Task]time.Duration{x: tick}
	at := start.Add(tick)
	p.Sample(at, read)
	p.SetHostIdle(0.2, true)
	if p.Free() != 9 || p.Available() != 0.2 || p.CPULimit() != "host idle" || p.Blocked() != "cpu" {
		t.Fatal(p.Free(), p.Available(), p.CPULimit(), p.Blocked())
	}
	if p.Next(at) != nil {
		t.Fatal("started on CPUs other programs hold")
	}
	// One high reading is not enough: the lower of the last two applies.
	p.SetHostIdle(6, true)
	if p.Available() != 0.2 || p.Next(at) != nil {
		t.Fatal("one quiet interval opened admission")
	}
	p.SetHostIdle(6, true)
	if p.Available() != 6 || p.CPULimit() != "" {
		t.Fatal(p.Available())
	}
	// Each unmeasured launch costs one CPU of host idle until read.
	launch(t, p, at)
	if idle, _ := p.HostIdle(); idle != 5 || p.Available() != 5 {
		t.Fatal(idle, p.Available())
	}
	// The budget can still be the smaller term.
	p.Configure(2, 0, tick)
	if p.CPULimit() != "budget" || p.Available() != p.Free() || p.Blocked() != "cpu" {
		t.Fatal(p.CPULimit(), p.Available(), p.Free())
	}
}

// An unreadable host keeps today's budget-only admission.
func TestHostIdleUnknownUsesBudget(t *testing.T) {
	p := New(4, 0, tick)
	p.Add(Spec{Project: "a", Count: 1})
	p.Add(Spec{Project: "b", Count: 1})
	launch(t, p, start)
	p.SetHostIdle(0, true)
	if p.Next(start) != nil {
		t.Fatal("started with no host idle")
	}
	p.SetHostIdle(0, false)
	if _, ok := p.HostIdle(); ok || p.Available() != p.Free() {
		t.Fatal("stale host reading survived a failed read")
	}
	launch(t, p, start)
	// A fresh reading after a gap fills both positions.
	p.SetHostIdle(3, true)
	if idle, ok := p.HostIdle(); !ok || idle != 1 {
		t.Fatal(idle, ok)
	}
}

// Load outside Ripsaw can slow the pool to one task at a time, never stop it.
// Each exit empties the pool and the valve allows the next start.
func TestHostIdleValveFromEmptyPool(t *testing.T) {
	p := New(4, 0, tick)
	jobs := []*Job{p.Add(Spec{Project: "a", Count: 1}), p.Add(Spec{Project: "b", Count: 1}), p.Add(Spec{Project: "c", Count: 1})}
	at := start
	for i := 0; i < 3; i++ {
		p.SetHostIdle(0, true)
		p.SetHostIdle(0, true)
		x := p.Next(at)
		if x == nil {
			t.Fatalf("starved by outside load after %d", i)
		}
		if p.Next(at) != nil || p.CPULimit() != "host idle" {
			t.Fatal("valve allowed more than one start")
		}
		at = at.Add(tick)
		p.Finish(x, 0, time.Millisecond)
	}
	for _, j := range jobs {
		if j.Done != 1 {
			t.Fatal("job did not finish", j.ID)
		}
	}
}
