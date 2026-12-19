package pool

import (
	"testing"
	"time"

	"github.com/shreeve/ripsaw/internal/cpuset"
)

// A dependent job waits for every attempt of its prerequisite, retries
// included, and starts even though the prerequisite failed.
func TestAfterWaitsForEveryAttempt(t *testing.T) {
	p := New(4, 0, tick)
	a := p.Add(Spec{Project: "a", Label: "a:build", Count: 2, Retries: 1})
	b := p.Add(Spec{Project: "b", Label: "b:test", Count: 2, After: []int{a.ID, a.ID}})
	x := launch(t, p, start)
	settle(p, start.Add(tick), false)
	y := launch(t, p, start.Add(tick))
	if x.Job != a || y.Job != a || p.Next(start) != nil {
		t.Fatal("a dependent job started with its prerequisite live")
	}
	if got := p.JobBlocked(b); got != "after job 1" {
		t.Fatal(got)
	}
	p.Finish(x, 1, time.Millisecond)
	z := launch(t, p, start.Add(tick))
	if z.Job != a || z.Try != 2 || p.JobBlocked(b) != "after job 1" {
		t.Fatal("a retry is part of the prerequisite")
	}
	p.Finish(y, 0, time.Millisecond)
	p.Finish(z, 1, time.Millisecond)
	if a.Failed != 1 || b.Prerequisite() != nil || !b.DependsOn(a) {
		t.Fatal("a failed prerequisite must still release its dependants")
	}
	if launch(t, p, start.Add(tick)).Job != b {
		t.Fatal("no start after the prerequisite exited")
	}

	// A cancelled prerequisite with nothing live releases at once. One
	// that already finished at submission needs no wait at all.
	c := p.Add(Spec{Project: "c", Count: 3})
	d := p.Add(Spec{Project: "d", Count: 1, After: []int{c.ID}})
	e := p.Add(Spec{Project: "e", Count: 1, After: []int{a.ID}})
	if p.JobBlocked(d) != "after job 3" || e.Prerequisite() != nil {
		t.Fatal("prerequisites resolved wrongly")
	}
	p.Cancel(c)
	if d.Prerequisite() != nil || p.JobBlocked(d) != "" {
		t.Fatal("a cancelled prerequisite kept its dependant waiting")
	}
}

// A solo waiting for a prerequisite must not take the barrier, or it would
// hold back the job it waits for. It takes the barrier once released.
func TestSoloAfterJob(t *testing.T) {
	p := New(2, 0, tick)
	a := p.Add(Spec{Project: "a", Count: 1})
	x := launch(t, p, start)
	s := p.Add(Spec{Project: "s", Count: 1, Solo: true, After: []int{a.ID}})
	c := p.Add(Spec{Project: "c", Count: 1})
	if p.Solo() != nil || p.JobBlocked(s) != "after job 1" {
		t.Fatal("a solo waiting for a prerequisite took the barrier")
	}
	y := launch(t, p, start)
	if y.Job != c {
		t.Fatal("ordinary work should run while the solo waits for its prerequisite")
	}
	p.Finish(x, 0, time.Millisecond)
	if p.Solo() != s || p.JobBlocked(s) != "draining other tasks" {
		t.Fatal("the solo did not take the barrier after its prerequisite")
	}
	p.Finish(y, 0, time.Millisecond)
	if launch(t, p, start).Job != s {
		t.Fatal("the solo did not start")
	}
}

// settle gives every live task a reading, idle or one busy CPU, so batches
// leave their trial start.
func settle(p *Pool, at time.Time, busy bool) {
	read := make(map[*Task]time.Duration)
	for x := range p.Live {
		read[x] = x.CPU
		if busy {
			read[x] += at.Sub(x.lastRead)
		}
	}
	p.Sample(at, read)
}

func set(t *testing.T, list string) cpuset.Set {
	t.Helper()
	s, err := cpuset.Parse(list)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// A partitioned solo drains only tasks still on its CPUs. Everyone else
// keeps running on the rest of the budget, and a job pinned to the
// reserved CPUs waits as for a host-wide solo.
func TestPartitionedSolo(t *testing.T) {
	p := New(8, 0, tick)
	a := p.Add(Spec{Project: "a", Count: 20})
	x := launch(t, p, start)
	settle(p, start.Add(tick), false)
	y := launch(t, p, start.Add(tick))
	s := p.Add(Spec{Project: "s", Count: 2, Solo: true, Reserve: set(t, "0-1")})
	pinned := p.Add(Spec{Project: "p", Count: 1, Pinned: set(t, "1")})
	elsewhere := p.Add(Spec{Project: "e", Count: 1, Pinned: set(t, "5")})
	// Another solo waits its turn: it must not run beside this one on
	// the remaining CPUs, as a host-wide solo would then share the host.
	next := p.Add(Spec{Project: "n", Count: 1, Solo: true})
	if got := p.JobBlocked(next); got != "solo job 2" {
		t.Fatal("a second solo ran on the others' side:", got)
	}
	if !p.Reserved().Equal(set(t, "0-1")) || p.ReservedBudget() != 2 {
		t.Fatal("no reservation")
	}
	if got := p.JobBlocked(s); got != "draining other tasks" || len(p.Draining(s)) != 2 {
		t.Fatal(got)
	}
	if got := p.JobBlocked(pinned); got != "solo job 2" {
		t.Fatal("a job pinned to reserved CPUs must wait:", got)
	}
	if p.JobBlocked(elsewhere) != "" || p.JobBlocked(a) != "" {
		t.Fatal("other jobs should keep running")
	}
	x.Away = true
	if p.JobBlocked(s) != "draining other tasks" || len(p.Draining(s)) != 1 {
		t.Fatal("one task still on the reserved CPUs")
	}
	y.Away = true
	if p.JobBlocked(s) != "" {
		t.Fatal(p.JobBlocked(s))
	}
	// Each new batch has one trial launch until measured. Every task
	// keeps one CPU busy, so the charge stays at one per task.
	now := start.Add(tick)
	for i := 0; i < 20; i++ {
		if p.Next(now) == nil {
			now = now.Add(tick)
			settle(p, now, true)
		}
	}
	if s.Running != 2 || a.Running+elsewhere.Running != 6 || pinned.Running != 0 {
		t.Fatalf("solo %d (%s), others %d, want 2 and 6", s.Running, p.JobBlocked(s), a.Running+elsewhere.Running)
	}
	if p.JobBlocked(a) != "cpu" || p.CPULimit() != "budget" {
		t.Fatal("the others' budget excludes the reserved CPUs")
	}
	for task := range p.Live {
		if task.Job == s {
			p.Finish(task, 0, time.Millisecond)
		}
	}
	if p.Solo() != next || p.Reserved() != nil {
		t.Fatal("the reservation outlived its solo, or the next solo did not take over")
	}
	if got := p.JobBlocked(pinned); got != "" && got != "cpu" {
		t.Fatal("pinned job still held:", got)
	}
}

// Idle time on the reserved CPUs belongs to the solo. The others' side sees
// host idle less what the owner leaves unused, and each side has its own
// one-task valve.
func TestPartitionHostIdle(t *testing.T) {
	p := New(8, 0, tick)
	o := p.Add(Spec{Project: "o", Count: 5})
	x := launch(t, p, start)
	s := p.Add(Spec{Project: "s", Count: 1, Solo: true, Reserve: set(t, "0-3")})
	x.Away = true
	p.SetHostIdle(6, true)
	p.Sample(start.Add(tick), map[*Task]time.Duration{x: tick})
	p.Sample(start.Add(2*tick), map[*Task]time.Duration{x: 2 * tick})
	if p.CPULimit() != "" || p.JobBlocked(o) != "" {
		t.Fatal("six idle CPUs, four reserved: two left for others")
	}
	p.SetHostIdle(4.5, true)
	p.SetHostIdle(4.5, true)
	if p.CPULimit() != "host idle" || p.JobBlocked(o) != "cpu" || p.JobBlocked(s) != "" {
		t.Fatalf("others %q, solo %q", p.JobBlocked(o), p.JobBlocked(s))
	}
	if launch(t, p, start.Add(2*tick)).Job != s {
		t.Fatal("the solo's side should start on its own valve")
	}
}
