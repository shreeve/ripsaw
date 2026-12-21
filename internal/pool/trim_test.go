package pool

import (
	"testing"
	"time"
)

// cancel --waiting drops unstarted inputs and queued retries, stops new
// retries, and leaves running attempts alone. The job ends with them.
func TestWithdrawWaiting(t *testing.T) {
	p := New(4, 0, tick)
	j := p.Add(Spec{Project: "a", Count: 6, Retries: 2})
	x := launch(t, p, start)
	settle(p, start.Add(tick), false)
	y := launch(t, p, start.Add(tick))
	p.Finish(x, 1, time.Millisecond) // one retry queued
	if j.Waiting() != 5 {
		t.Fatal(j.Waiting())
	}
	if n := p.Withdraw(j); n != 5 || j.Dropped != 5 || j.Waiting() != 0 || j.Complete() {
		t.Fatal(n, j.Dropped, j.Waiting())
	}
	if p.Next(start.Add(tick)) != nil {
		t.Fatal("a start after cancel --waiting")
	}
	p.Finish(y, 1, time.Millisecond)
	if j.Retried != 1 || j.Failed != 1 || p.Outstanding(j.ID) != nil {
		t.Fatal("a failure after withdrawal must not retry; the job ends with its last task")
	}
	if j.Done+j.Failed+j.Dropped != 6 {
		t.Fatal(j.Done, j.Failed, j.Dropped)
	}

	// With nothing running, the job ends at once.
	k := p.Add(Spec{Project: "b", Count: 3})
	if p.Withdraw(k) != 3 || p.Outstanding(k.ID) != nil {
		t.Fatal("an idle job should end on withdrawal")
	}
}

// SetMax holds or releases new starts. Lowering never stops a task.
func TestSetMaxAndLabelLimit(t *testing.T) {
	p := New(8, 0, tick)
	j := p.Add(Spec{Project: "a", Label: "a:x", Count: 6, Max: 1})
	launch(t, p, start)
	settle(p, start.Add(tick), false)
	if p.Next(start.Add(tick)) != nil || p.JobBlocked(j) != "job limit" {
		t.Fatal("max 1")
	}
	j.SetMax(3)
	launch(t, p, start.Add(tick))
	launch(t, p, start.Add(tick))
	if j.Running != 3 || p.Next(start.Add(tick)) != nil {
		t.Fatal("raised to 3", j.Running)
	}
	j.SetMax(1)
	if j.Running != 3 || p.JobBlocked(j) != "job limit" {
		t.Fatal("lowering must hold starts only")
	}
	j.SetMax(0)
	if p.JobBlocked(j) != "" {
		t.Fatal("0 removes the cap")
	}

	k := p.Add(Spec{Project: "b", Label: "b:y", Count: 4, MaxLabel: 1})
	p.Add(Spec{Project: "b", Label: "b:y", Count: 4, MaxLabel: 2})
	if p.LabelLimit("b:y") != 1 || p.SetLabelLimit("b:y", 3) != 2 || p.LabelLimit("b:y") != 3 || k.MaxLabel != 3 {
		t.Fatal(p.LabelLimit("b:y"))
	}
	if p.SetLabelLimit("b:y", 0) != 2 || p.LabelLimit("b:y") != 0 || p.SetLabelLimit("none:here", 1) != 0 {
		t.Fatal("remove or label with no jobs")
	}
}

// Last leaves out the inputs above n that never started and lets the
// started ones, and their retries, finish. The job then ends as usual,
// not cancelled, and a handover keeps the count and the run's name.
func TestLast(t *testing.T) {
	p := New(4, 0, tick)
	j := p.Add(Spec{Project: "emdb", Label: "emdb:case", Name: "case100", Count: 10, Retries: 1})
	x := launch(t, p, start)
	settle(p, start.Add(tick), false)
	y := launch(t, p, start.Add(tick))
	if dropped, last := p.Last(j, 1); dropped != 8 || last != 2 || j.Count != 2 || j.HandedOff != 8 || j.Waiting() != 0 {
		t.Fatal(dropped, last, j.Count, j.HandedOff, j.Waiting())
	}
	if dropped, last := p.Last(j, 5); dropped != 0 || last != 2 {
		t.Fatal("nothing left to leave out", dropped, last)
	}
	p.Finish(x, 1, time.Millisecond) // a started input still retries
	if j.Waiting() != 1 || j.Retried != 1 {
		t.Fatal(j.Waiting())
	}
	_, jobs, _ := roundTrip(t, p, []*Task{y})
	if r := jobs[j.ID]; r.HandedOff != 8 || r.Count != 2 || r.Name != "case100" || r.Waiting() != 1 {
		t.Fatalf("handover: %+v", r)
	}
	z := launch(t, p, start.Add(2*tick))
	p.Finish(y, 0, time.Millisecond)
	p.Finish(z, 0, time.Millisecond)
	if p.Outstanding(j.ID) != nil || j.Done != 2 || j.Cancelled || j.Dropped != 0 {
		t.Fatal("the job ends with its last task", j.Done, j.Failed)
	}

	// Nothing started: the job ends at once.
	k := p.Add(Spec{Project: "b", Count: 3})
	if dropped, last := p.Last(k, 0); dropped != 3 || last != 0 || p.Outstanding(k.ID) != nil {
		t.Fatal(dropped, last)
	}
}
