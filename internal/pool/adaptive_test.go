package pool

import (
	"testing"
	"time"

	"github.com/shreeve/ripsaw/internal/pressure"
)

func TestPacingTracksCurrentPhase(t *testing.T) {
	p := New(6, 24, tick)
	p.Add(Spec{Project: "build", Count: 20})
	x := launch(t, p, start)
	observed := map[*Task]time.Duration{x: 3 * tick}
	p.Sample(start.Add(tick), observed)
	y := launch(t, p, start.Add(tick))
	if p.Next(start.Add(tick)) != nil {
		t.Fatal("parallel phase needs feedback")
	}
	p.Finish(y, 0, time.Millisecond)
	p.Sample(start.Add(2*tick), observed)
	y = launch(t, p, start.Add(2*tick))
	if p.Next(start.Add(2*tick)) != nil {
		t.Fatal("a single quiet sample was too soon")
	}
	p.Finish(y, 0, time.Millisecond)
	p.Sample(start.Add(3*tick), observed)
	want(t, p, 6)
	y = launch(t, p, start.Add(3*tick))
	z := launch(t, p, start.Add(3*tick))
	p.Finish(y, 0, time.Millisecond)
	p.Finish(z, 0, time.Millisecond)
	observed[x] += 7 * tick
	p.Sample(start.Add(4*tick), observed)
	want(t, p, -1)
	if p.Next(start.Add(4*tick)) != nil {
		t.Fatal("second burst ignored")
	}
}

func TestNewLaunchDoesNotResurrectNoise(t *testing.T) {
	p := New(1, 4, tick)
	p.Add(Spec{Project: "light", Count: 1})
	x := launch(t, p, start)
	for i := 1; i <= 2; i++ {
		p.Sample(start.Add(time.Duration(i)*tick), map[*Task]time.Duration{x: time.Duration(i) * 900 * time.Microsecond})
	}
	want(t, p, 1)
	p.Add(Spec{Project: "other", Count: 1})
	y := launch(t, p, start.Add(2*tick))
	want(t, p, 0)
	p.Sample(start.Add(3*tick), map[*Task]time.Duration{x: 2700 * time.Microsecond, y: 0})
	want(t, p, 0)
	p.Finish(y, 0, time.Millisecond)
	want(t, p, 1)
}

func TestAutomaticLimitNeedsFreshEvidence(t *testing.T) {
	p := New(1, 0, tick)
	j := p.Add(Spec{Project: "batch", Count: 10})
	totals := make(map[*Task]time.Duration)
	at := start
	for i := 0; i < 4; i++ {
		x := launch(t, p, at)
		totals[x] = 0
		for k := 0; k < 2; k++ {
			at = at.Add(tick)
			p.Sample(at, totals)
		}
	}
	want(t, p, 1)
	if p.Next(at) != nil {
		t.Fatal("sleeping batch expanded past its own limit")
	}
	other := p.Add(Spec{Project: "batch", Count: 4})
	p.SetPressure(pressure.Critical)
	if p.Next(at) != nil {
		t.Fatal("expanded under pressure")
	}
	p.SetPressure(pressure.Warning)
	if p.Next(at) != nil || p.JobBlocked(other) != "memory warning" {
		t.Fatal("expanded during a warning")
	}
	p.SetPressure(pressure.Unknown)
	if p.Next(at) != nil {
		t.Fatal("expanded without pressure data")
	}
	p.SetPressure(pressure.Normal)
	at = at.Add(tick)
	p.Sample(at, nil)
	if p.Next(at) != nil {
		t.Fatal("expanded on stale readings")
	}
	for k := 0; k < 2; k++ {
		at = at.Add(tick)
		p.Sample(at, totals)
	}
	probe := launch(t, p, at)
	if probe.Job != other {
		t.Fatal("another job should have used idle capacity")
	}
	totals[probe] = 0
	for k := 0; k < 2; k++ {
		at = at.Add(tick)
		p.Sample(at, totals)
	}
	want(t, p, 1)
	if p.Next(at) != nil || len(p.Live) != 5 {
		t.Fatal("exceeded bounded growth")
	}
	for x := range totals {
		totals[x] += tick
	}
	at = at.Add(tick)
	p.Sample(at, totals)
	want(t, p, -4)
	p.Finish(probe, 0, tick)
	want(t, p, -3)
	if p.Next(at) != nil || j.Running != 4 {
		t.Fatal("launched or stopped work during wake-up")
	}
}

// Map iteration can present the same three readings in any of these orders.
// Every permutation leaves exactly one launch on a three-CPU budget.
func TestTokenBoundaryIndependentOfOrder(t *testing.T) {
	rates := []float64{0.20, 0.68, 1.12}
	for i := range rates {
		for _, step := range []int{1, 2} {
			var w window
			for k := 0; k < 3; k++ {
				w.add(rates[(i+k*step)%3], false)
			}
			if remaining := 3 - w.charge(); remaining != 1 {
				t.Fatalf("same CPU readings left %.17g tokens, want 1", remaining)
			}
		}
	}
}

func TestExtraAdmissionRestartsObservationAfterMissingRead(t *testing.T) {
	p := New(1, 0, tick)
	p.SetPressure(pressure.Normal)
	p.Add(Spec{Project: "io", Count: 4})
	totals := map[*Task]time.Duration{}
	now := start
	for i := 0; i < 4; i++ {
		totals[launch(t, p, now)] = 0
		for k := 0; k < 2; k++ {
			now = now.Add(tick)
			p.Sample(now, totals)
		}
	}
	p.Add(Spec{Project: "other", Count: 1})
	p.Sample(now.Add(tick), nil)
	p.Sample(now.Add(2*tick), totals)
	if p.Next(now.Add(2*tick)) != nil {
		t.Fatal("combined old and new readings across a gap")
	}
	p.Sample(now.Add(3*tick), totals)
	launch(t, p, now.Add(3*tick))
}
