package pool

import (
	"strconv"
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
	p.SetSoloGap(0) // late arrivals would run in an interlude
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

// A turn whose job cannot start on an empty pool must not hold the pool:
// here a disk-space hold that only outside programs can clear. Found by the
// 12-19 design review: an idle host started nothing until a cancel.
func TestTurnHolderStuckOnEmptyPoolYields(t *testing.T) {
	p := New(10, 0, tick)
	p.SetSoloGap(0) // an interlude would hold the solo for its 30 s
	p.Add(Spec{Project: "timing", Count: 1, Solo: true})
	owner := launch(t, p, start)
	next := p.Add(Spec{Project: "timing2", Count: 1, Solo: true})
	disk := p.Add(Spec{Project: "emdb", Count: 1, DiskNeed: 3 << 30, DiskDevice: 1})
	busy := p.Add(Spec{Project: "rig", Count: 2})
	p.SetSpaceReserve(15 << 30)
	p.SetSpace(map[uint64]uint64{1: 16 << 30})
	p.Finish(owner, 0, tick)
	// rig's turn starts one task; emdb's turn waits for disk. While rig's
	// task runs, the turn phase is making progress and holds.
	x := launch(t, p, start)
	if x.Job != busy {
		t.Fatalf("expected rig's turn first, got job %d", x.Job.ID)
	}
	if got := p.Next(start); got != nil {
		t.Fatalf("started job %d while a turn task runs", got.Job.ID)
	}
	p.Finish(x, 0, tick)
	// Now the pool is empty and emdb still cannot start: its turn lapses and
	// the queued solo runs.
	if got := launch(t, p, start).Job; got != next {
		t.Fatalf("expected the queued solo, got job %d", got.ID)
	}
	if why := p.JobBlocked(disk); why != DiskSpace && why != "solo job "+strconv.Itoa(next.ID) {
		t.Fatalf("emdb held by %q", why)
	}
}
