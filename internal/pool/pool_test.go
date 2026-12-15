package pool

import (
	"math"
	"testing"
	"time"
)

var start = time.Unix(100, 0)

const tick = 100 * time.Millisecond

func want(t *testing.T, p *Pool, n float64) {
	t.Helper()
	if math.Abs(p.Free()-n) > 1e-5 {
		t.Fatalf("balance %.5f, want %.5f", p.Free(), n)
	}
}
func launch(t *testing.T, p *Pool, at time.Time) *Task {
	t.Helper()
	x := p.Next(at)
	if x == nil {
		t.Fatalf("expected dispatch with %g free", p.Free())
	}
	return x
}
func TestSleepingTasksReturnTheirLastToken(t *testing.T) {
	p := New(2, 4, tick)
	a := p.Add(Spec{Project: "a", Count: 1})
	b := p.Add(Spec{Project: "b", Count: 1})
	x, y := launch(t, p, start), launch(t, p, start)
	if x.Job != a || y.Job != b {
		t.Fatal("unexpected order")
	}
	c := p.Add(Spec{Project: "c", Count: 1})
	want(t, p, 0)
	if p.Next(start) != nil {
		t.Fatal("double-spent a launch token")
	}
	read := map[*Task]time.Duration{x: 0, y: 0}
	p.Sample(start.Add(tick), read)
	want(t, p, 0)
	p.Sample(start.Add(2*tick), read)
	want(t, p, 2)
	if launch(t, p, start.Add(2*tick)).Job != c {
		t.Fatal("no refill while parents were sleeping")
	}
}
func TestFanoutDebtAndRecovery(t *testing.T) {
	p := New(2, 8, tick)
	p.Add(Spec{Project: "a", Count: 1})
	x := launch(t, p, start)
	p.Add(Spec{Project: "b", Count: 1})
	for i, w := range []float64{-1, -1, 2} {
		now := start.Add(time.Duration(i+1) * tick)
		p.Sample(now, map[*Task]time.Duration{x: 3 * tick})
		want(t, p, w)
		if w < 0 && p.Next(now) != nil {
			t.Fatal("launch during debt")
		}
	}
	launch(t, p, start.Add(3*tick))
}
func TestExitRefillsWithoutWaitingForSample(t *testing.T) {
	p := New(1, 4, tick)
	j := p.Add(Spec{Project: "one", Count: 20000})
	for i := 1; i <= j.Count; i++ {
		x := launch(t, p, start)
		if x.Index != i {
			t.Fatal(x.Index)
		}
		p.Finish(x, 0, time.Millisecond)
		want(t, p, 1)
	}
	if j.Done != 20000 || len(p.Jobs) != 0 || len(p.Live) != 0 {
		t.Fatal("leaked work")
	}
}
