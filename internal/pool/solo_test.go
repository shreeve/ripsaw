package pool

import (
	"testing"
	"time"
)

func TestSoloDrainsEvenIdleTasks(t *testing.T) {
	p := New(4, 0, tick)
	normal := p.Add(Spec{Project: "a", Count: 3})
	x := launch(t, p, start)
	now := start.Add(2 * tick)
	p.Sample(start.Add(tick), map[*Task]time.Duration{x: 0})
	p.Sample(now, map[*Task]time.Duration{x: 0})
	want(t, p, 4)
	bench := p.Add(Spec{Project: "a", Count: 2, Solo: true, Retries: 1})
	p.Add(Spec{Project: "other", Count: 2, Weight: 100})
	p.Configure(6, 0, tick)
	if p.Next(now) != nil || normal.Running != 1 || normal.Waiting() != 2 || bench.Running != 0 {
		t.Fatal("must drain a sleeping task, preserving its batch")
	}
	p.Finish(x, 0, time.Millisecond)
	y := launch(t, p, now)
	if y.Job != bench || p.Next(now) != nil {
		t.Fatal("normal work overlapped the solo job")
	}
	p.Sample(now.Add(tick), map[*Task]time.Duration{y: tick})
	z := launch(t, p, now.Add(tick))
	if z.Job != bench || p.Next(now.Add(tick)) != nil {
		t.Fatal("a solo batch can use multiple CPUs, but only for its own tasks")
	}
	p.Finish(y, 1, tick)
	p.Finish(z, 0, tick)
	retry := launch(t, p, now.Add(tick))
	if retry.Job != bench || retry.Try != 2 || p.Next(now.Add(tick)) != nil {
		t.Fatal("retry lost solo access")
	}
	p.Finish(retry, 0, tick)
	if p.Solo() != nil || p.Next(now.Add(tick)) == nil {
		t.Fatal("work did not resume")
	}
}

func TestSoloQueueAndCancellation(t *testing.T) {
	p := New(4, 0, tick)
	p.Add(Spec{Project: "normal", Count: 3})
	x := launch(t, p, start)
	first := p.Add(Spec{Project: "bench1", Count: 1, Solo: true})
	second := p.Add(Spec{Project: "bench2", Count: 1, Solo: true})
	third := p.Add(Spec{Project: "bench3", Count: 1, Solo: true})
	if p.Solo() != first {
		t.Fatal("solo requests must be FIFO")
	}
	p.Cancel(first)
	if p.Solo() != second || p.Next(start) != nil {
		t.Fatal("cancelling while draining started work early")
	}
	p.Finish(x, 0, time.Millisecond)
	y := launch(t, p, start)
	if y.Job != second {
		t.Fatal("wrong owner")
	}
	p.Cancel(second)
	if p.Solo() != second || p.Next(start) != nil {
		t.Fatal("a cancellation request is not an exit")
	}
	p.Finish(y, 130, time.Millisecond)
	if p.Solo() != third {
		t.Fatal("lost the next request")
	}
	p.Cancel(third)
	if p.Solo() != nil || p.Next(start) == nil {
		t.Fatal("cancellation left a stuck hold")
	}
}
