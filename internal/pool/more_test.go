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

// A submitting loop must not get a perpetual first turn by changing job labels.
func TestRepeatedSubmissions(t *testing.T) {
	p := New(1, 4, tick)
	backlog := p.Add(Spec{Project: "backlog", Count: 100})
	p.Finish(launch(t, p, start), 0, 10*time.Millisecond)
	for i := 0; i < 20; i++ {
		p.Add(Spec{Project: "loop", Count: 1})
		p.Finish(launch(t, p, start), 0, 10*time.Millisecond)
	}
	if backlog.Done < 10 || backlog.Done > 11 {
		t.Fatalf("backlog completed %d/21", backlog.Done)
	}
}

func TestWeightedService(t *testing.T) {
	p := New(1, 4, tick)
	a := p.Add(Spec{Project: "a", Count: 120, Weight: 2})
	b := p.Add(Spec{Project: "b", Count: 120, Weight: 1})
	for i := 0; i < 120; i++ {
		p.Finish(launch(t, p, start), 0, 10*time.Millisecond)
	}
	if a.Done != 80 || b.Done != 40 {
		t.Fatal(a.Done, b.Done)
	}
}

func TestZeroReadingForSleepingTaskWithActiveSibling(t *testing.T) {
	p := New(2, 8, tick)
	p.Add(Spec{Project: "a", Count: 1})
	p.Add(Spec{Project: "b", Count: 1})
	x, y := launch(t, p, start), launch(t, p, start)
	for i := 1; i <= 2; i++ {
		p.Sample(start.Add(time.Duration(i)*tick), map[*Task]time.Duration{x: time.Duration(i) * tick, y: 0})
	}
	want(t, p, 1)
}

func TestLostMeterCannotKeepAnOldBurstForever(t *testing.T) {
	p := New(3, 6, tick)
	p.Add(Spec{Project: "a", Count: 3})
	x := launch(t, p, start)
	p.Sample(start.Add(tick), map[*Task]time.Duration{x: 5 * tick})
	want(t, p, -2)
	for i := 2; i <= 4; i++ {
		p.Sample(start.Add(time.Duration(i)*tick), nil)
	}
	want(t, p, 2)
	y := launch(t, p, start.Add(4*tick))
	want(t, p, 1)
	p.Sample(start.Add(5*tick), map[*Task]time.Duration{x: 17 * tick, y: 0})
	want(t, p, 0)
}
