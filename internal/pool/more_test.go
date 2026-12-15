package pool

import (
	"testing"
	"time"
)

func TestWideJobCanUseSpareCapacity(t *testing.T) {
	p := New(8, 16, tick)
	p.Add(Spec{Project: "build", Count: 6})
	x := launch(t, p, start)
	if p.Next(start) != nil {
		t.Fatal("cold start stampede")
	}
	p.Sample(start.Add(tick), map[*Task]time.Duration{x: 2 * tick})
	want(t, p, 6)
	launch(t, p, start.Add(tick))
	if p.Next(start.Add(tick)) != nil {
		t.Fatal("two unmeasured wide starts")
	}
}

func TestRetryCancelAndLateExit(t *testing.T) {
	p := New(2, 4, tick)
	j := p.Add(Spec{Project: "a", Count: 2, Retries: 1, Max: 1})
	x := launch(t, p, start)
	p.Finish(x, 1, time.Millisecond)
	y := launch(t, p, start)
	if y.Index != 2 || p.Next(start) != nil {
		t.Fatal("retry jumped queue or max exceeded")
	}
	p.Finish(y, 0, time.Millisecond)
	z := launch(t, p, start)
	if z.Index != 1 || z.Try != 2 {
		t.Fatal("wrong retry")
	}
	p.Finish(x, 0, 0)
	want(t, p, 1)
	p.Cancel(j)
	p.Finish(z, 1, time.Millisecond)
	if !j.Complete() || j.Done != 1 || j.Failed != 1 || len(p.projects) != 0 {
		t.Fatal("job leaked or miscounted")
	}
}

func TestMissingDataAndExit(t *testing.T) {
	p := New(3, 12, tick)
	p.Add(Spec{Project: "a", Count: 1})
	x := launch(t, p, start)
	p.Sample(start.Add(tick), map[*Task]time.Duration{x: 4 * tick})
	p.Sample(start.Add(2*tick), nil)
	p.Sample(start.Add(3*tick), map[*Task]time.Duration{x: 0})
	want(t, p, -1)
	p.Finish(x, 0, 5*tick)
	want(t, p, 3)
}

func TestLiveCap(t *testing.T) {
	p := New(2, 2, tick)
	p.Add(Spec{Project: "a", Count: 3})
	x := launch(t, p, start)
	p.Sample(start.Add(tick), map[*Task]time.Duration{x: 0})
	y := launch(t, p, start.Add(tick))
	for i := 2; i < 4; i++ {
		p.Sample(start.Add(time.Duration(i)*tick), map[*Task]time.Duration{x: 0, y: 0})
	}
	want(t, p, 2)
	if p.Next(start.Add(4*tick)) != nil || p.Blocked() != "live limit" {
		t.Fatal("unbounded sleepers")
	}
}

func TestAggregateWindows(t *testing.T) {
	p := New(4, 8, tick)
	p.Add(Spec{Project: "a", Count: 1})
	p.Add(Spec{Project: "b", Count: 1})
	x, y := launch(t, p, start), launch(t, p, start)
	p.Sample(start.Add(tick), map[*Task]time.Duration{x: 3 * tick, y: 0})
	p.Sample(start.Add(2*tick), map[*Task]time.Duration{x: 3 * tick, y: 3 * tick})
	want(t, p, 1)
}
