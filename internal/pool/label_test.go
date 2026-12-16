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
