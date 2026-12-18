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
