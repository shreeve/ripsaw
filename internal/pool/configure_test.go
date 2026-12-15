package pool

import (
	"math"
	"testing"
	"time"
)

func TestConfigureKeepsActiveWork(t *testing.T) {
	p := New(4, 0, tick)
	j := p.Add(Spec{Project: "compile", Count: 10})
	x := launch(t, p, start)
	p.Sample(start.Add(tick), map[*Task]time.Duration{x: 3 * tick})
	y := launch(t, p, start.Add(tick))
	want(t, p, 0)
	p.Configure(2, 1, tick/2)
	want(t, p, -2)
	if p.Next(start.Add(tick)) != nil || j.Running != 2 || j.Waiting() != 8 || p.MaxLive != 1 {
		t.Fatal("lowering the limit must hold new starts and preserve live attempts")
	}
	p.Finish(y, 0, time.Millisecond)
	want(t, p, -1)
	expected := (3*tick + time.Millisecond).Seconds()
	if math.Abs(j.service-expected) > 1e-9 || math.Abs(j.project.service-expected) > 1e-9 {
		t.Fatalf("old launch estimate leaked into service: job %g, project %g, want %g", j.service, j.project.service, expected)
	}
	p.Configure(5, 1, tick/2)
	want(t, p, 2)
	if p.Next(start.Add(tick)) != nil {
		t.Fatal("changing CPU budget bypassed an explicit limit")
	}
	p.Configure(5, 0, tick)
	if p.MaxLive != 25 || p.regular != 20 {
		t.Fatal("automatic ceiling did not track the budget")
	}
	z := launch(t, p, start.Add(tick))
	if z.Index != 3 || z.Job != j {
		t.Fatal("configuration discarded queue state")
	}
	p.Finish(x, 0, x.CPU)
	p.Finish(z, 0, time.Millisecond)
	want(t, p, 5)
}
