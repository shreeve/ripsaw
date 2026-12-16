package pool

import (
	"testing"
	"time"
)

// One timing request at a time, a dozen independent checks waiting and
// the next measurement submitted before the current one finishes.
func TestSoloHandoffGivesWaitingJobsATurn(t *testing.T) {
	p := New(22, 0, tick)
	p.Add(Spec{Project: "timing", Count: 1, Solo: true})
	owner := launch(t, p, start)
	queued := p.Add(Spec{Project: "next", Count: 1, Solo: true})
	waiting := map[*Job]bool{}
	for i := 0; i < 12; i++ {
		waiting[p.Add(Spec{Project: "tests", Count: 1})] = true
	}
	if p.Next(start) != nil {
		t.Fatal("overlapped active solo")
	}
	p.Finish(owner, 0, tick)
	var wave []*Task
	for i := 0; i < 12; i++ {
		x := launch(t, p, start)
		if !waiting[x.Job] {
			t.Fatalf("unexpected start of job %d after %d of 12 waiting checks", x.Job.ID, i)
		}
		delete(waiting, x.Job)
		wave = append(wave, x)
	}
	if p.Next(start) != nil {
		t.Fatal("solo overlapped the wave")
	}
	for _, x := range wave {
		p.Finish(x, 0, tick)
	}
	if got := launch(t, p, start).Job; got != queued {
		t.Fatalf("wrong solo %d", got.ID)
	}
}

func TestSoloHandoffIsFiniteAndAccountsForLateArrivals(t *testing.T) {
	p := New(2, 0, tick)
	p.Add(Spec{Project: "timer", Count: 1, Solo: true})
	first := launch(t, p, start)
	jobs := map[*Job]bool{}
	for i := 0; i < 5; i++ {
		jobs[p.Add(Spec{Project: "slow", Count: 100})] = true
	}
	p.Finish(first, 0, time.Millisecond)
	// The next solo arrives after release but before all jobs can start.
	if x := launch(t, p, start); jobs[x.Job] {
		delete(jobs, x.Job)
		p.Finish(x, 0, tick)
	}
	next := p.Add(Spec{Project: "timer", Count: 1, Solo: true})
	for len(jobs) > 0 {
		p.Add(Spec{Project: "late", Count: 1, Weight: 1000})
		x := launch(t, p, start)
		if !jobs[x.Job] {
			t.Fatalf("job %d jumped ahead of %d waiting jobs", x.Job.ID, len(jobs))
		}
		delete(jobs, x.Job)
		p.Finish(x, 0, tick)
	}
	if x := launch(t, p, start); x.Job != next {
		t.Fatalf("new requests or large batches starved a solo: %d", x.Job.ID)
	}
}

func TestSoloHandoffHonorsHoldsAndCancellation(t *testing.T) {
	p := New(4, 0, tick)
	p.Add(Spec{Project: "timing", Count: 1, Solo: true, Retries: 1})
	first := launch(t, p, start)
	next := p.Add(Spec{Project: "next", Count: 1, Solo: true})
	spec := Spec{Project: "cases", Label: "a", Count: 1, MaxLabel: 1}
	a, b, c := p.Add(spec), p.Add(spec), p.Add(spec)
	p.Finish(first, 1, tick)
	retry := launch(t, p, start)
	if retry.Job != first.Job || retry.Try != 2 {
		t.Fatal("retry lost isolation")
	}
	p.Finish(retry, 0, tick)
	p.Cancel(c)
	x := launch(t, p, start)
	if x.Job != a || p.JobBlocked(b) != "label limit" || p.Next(start) != nil {
		t.Fatal("label was bypassed")
	}
	p.Sample(start.Add(tick), map[*Task]time.Duration{x: 8 * tick})
	if p.Blocked() != "cpu" || p.Next(start) != nil {
		t.Fatal("debt bypassed")
	}
	p.Cancel(b)
	p.Cancel(next)
	later := p.Add(Spec{Project: "other", Count: 1})
	p.Finish(x, 0, 8*tick)
	if x := launch(t, p, start.Add(tick)); x.Job != later {
		t.Fatal("stale hold after cancellation")
	}
}
