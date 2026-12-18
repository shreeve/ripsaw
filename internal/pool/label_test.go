package pool

import "testing"

func TestLabelLimitAcrossClients(t *testing.T) {
	p := New(5, 8, tick)
	add := func(limit int) *Job {
		return p.Add(Spec{Project: "build", Label: "build:unit", Count: 1, MaxLabel: limit})
	}
	add(2)
	x := launch(t, p, start)
	add(0)
	y := launch(t, p, start)
	// A newly requested lower ceiling leaves running commands alone.
	strict := add(1)
	loose := add(3)
	if p.Next(start) != nil || p.JobBlocked(loose) != "label limit" {
		t.Fatal("the shared ceiling must apply to every sibling")
	}
	want(t, p, 3)
	p.Cancel(strict)
	if p.LabelLimit(loose.Label) != 2 || p.Next(start) != nil {
		t.Fatal("queued cancellation must restore the next limit")
	}
	p.Finish(y, 0, 0)
	z := launch(t, p, start)
	if z.Job != loose {
		t.Fatal("did not refill on exit")
	}
	p.Cancel(x.Job)
	if p.LabelLimit(loose.Label) != 2 {
		t.Fatal("running cancellation dropped its limit before exit")
	}
	p.Finish(x, 130, 0)
	if p.LabelLimit(loose.Label) != 3 {
		t.Fatal("limit survived its owner")
	}
	p.Finish(z, 0, 0)
	if p.LabelLimit(loose.Label) != 0 {
		t.Fatal("label limit leaked")
	}
	want(t, p, 5)
}

// A set --label limit outlives the jobs it was set on. A cancelled job
// once took its limit with it and the next batch started all at once.
func TestStandingLabelLimit(t *testing.T) {
	p := New(8, 16, tick)
	const label = "emdb:heavy"
	add := func(count, limit int) *Job {
		return p.Add(Spec{Project: "emdb", Label: label, Count: count, MaxLabel: limit})
	}
	// Set before any job exists, then hold a batch with no limit of its own.
	if p.SetLabelLimit(label, 2) != 0 || p.LabelLimit(label) != 2 {
		t.Fatal("limit before any job", p.LabelLimit(label))
	}
	// Single-task jobs, so no job waits on its own first launch.
	batch := func() {
		t.Helper()
		add(1, 0)
		add(1, 0)
		j := add(1, 0)
		x, y := launch(t, p, start), launch(t, p, start)
		if p.Next(start) != nil || p.JobBlocked(j) != "label limit" {
			t.Fatal("batch not limited")
		}
		p.Finish(x, 0, 0)
		z := launch(t, p, start)
		p.Finish(y, 0, 0)
		p.Finish(z, 0, 0)
		if len(p.Jobs) != 0 || p.LabelLimit(label) != 2 {
			t.Fatal("limit ended with its batch", p.LabelLimit(label))
		}
	}
	batch()
	batch()
	// A lower submission still lowers it while outstanding. A higher one
	// is capped.
	low, high := add(1, 1), add(4, 5)
	if p.LabelLimit(label) != 1 || p.JobLabelLimit(high) != 2 || p.JobLabelLimit(low) != 1 {
		t.Fatal("lower request", p.LabelLimit(label))
	}
	p.Cancel(low)
	if p.LabelLimit(label) != 2 {
		t.Fatal("higher request not capped", p.LabelLimit(label))
	}
	// Setting replaces the outstanding values, so it can raise the limit.
	if p.SetLabelLimit(label, 3) != 1 || high.MaxLabel != 3 || p.LabelLimit(label) != 3 {
		t.Fatal("raise", p.LabelLimit(label))
	}
	// none clears it for the outstanding job and later batches.
	if p.SetLabelLimit(label, 0) != 1 || high.MaxLabel != 0 || p.LabelLimit(label) != 0 || len(p.StandingLimits()) != 0 {
		t.Fatal("none", p.LabelLimit(label))
	}
	p.Cancel(high)
	for range 3 {
		add(1, 0)
		launch(t, p, start)
	}
}
