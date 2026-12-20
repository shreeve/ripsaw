package pool

import (
	"strconv"
	"testing"
	"time"
)

// soloPair runs one host-wide solo for run and queues the next, with an
// ordinary batch waiting. It returns the queued solo and the batch, with
// the first solo released.
func soloPair(t *testing.T, p *Pool, run time.Duration) (next, batch *Job) {
	t.Helper()
	p.Add(Spec{Project: "timing", Count: 1, Solo: true})
	owner := launch(t, p, start)
	next = p.Add(Spec{Project: "timing", Count: 1, Solo: true})
	batch = p.Add(Spec{Project: "rig", Count: 100})
	if p.Next(start.Add(run/2)) != nil {
		t.Fatal("overlapped the solo")
	}
	p.Finish(owner, 0, tick)
	return next, batch
}

// On pup on 12-19, back-to-back solos idled the host for about 14 hours:
// between two solos each waiting job got one start. After a solo that ran
// for 300 s, a 25% gap leaves ordinary work 100 s, at least 30 s, in which
// it runs as usual. The next solo starts draining only after that.
func TestInterludeSharesTime(t *testing.T) {
	p := New(4, 0, tick)
	next, batch := soloPair(t, p, 300*time.Second)
	released := start.Add(300 * time.Second)
	x := launch(t, p, released)
	if x.Job != batch || p.JobBlocked(next) != Interlude || p.Solo() != next {
		t.Fatal(x.Job.ID, p.JobBlocked(next))
	}
	if ends := p.InterludeEnds(released); !ends.Equal(released.Add(100 * time.Second)) {
		t.Fatal(ends.Sub(released))
	}
	settle(p, released.Add(tick), true)
	// More than one start per job: the batch runs as it would without a solo.
	later := released.Add(99 * time.Second)
	for range 3 {
		if y := launch(t, p, later); y.Job != batch {
			t.Fatal("started", y.Job.ID)
		}
	}
	if p.JobBlocked(next) != Interlude {
		t.Fatal(p.JobBlocked(next))
	}
	ended := released.Add(100 * time.Second)
	if p.Next(ended) != nil || p.JobBlocked(next) != "draining other tasks" || !p.InterludeEnds(ended).IsZero() {
		t.Fatal("the solo did not take the pool when the interlude ended:", p.JobBlocked(next))
	}
	for task := range p.Live {
		p.Finish(task, 0, tick)
	}
	if y := launch(t, p, ended); y.Job != next {
		t.Fatal("started", y.Job.ID)
	}
}

// The interlude has a floor of 30 seconds after a short solo.
func TestInterludeFloor(t *testing.T) {
	p := New(4, 0, tick)
	soloPair(t, p, 2*time.Second)
	released := start.Add(2 * time.Second)
	launch(t, p, released)
	if ends := p.InterludeEnds(released); !ends.Equal(released.Add(MinInterlude)) {
		t.Fatal(ends.Sub(released))
	}
}

// With no ordinary work waiting, the next solo goes ahead at once, and an
// interlude ends early once nothing ordinary waits.
func TestInterludeOnlyWhileOrdinaryWorkWaits(t *testing.T) {
	p := New(4, 0, tick)
	p.Add(Spec{Project: "timing", Count: 1, Solo: true})
	owner := launch(t, p, start)
	next := p.Add(Spec{Project: "timing", Count: 1, Solo: true})
	p.Finish(owner, 0, tick)
	if x := launch(t, p, start.Add(time.Minute)); x.Job != next {
		t.Fatal("an interlude held a solo with nothing else waiting")
	}

	p = New(4, 0, tick)
	p.Add(Spec{Project: "timing", Count: 1, Solo: true})
	owner = launch(t, p, start)
	next = p.Add(Spec{Project: "timing", Count: 1, Solo: true})
	one := p.Add(Spec{Project: "rig", Count: 1})
	p.Finish(owner, 0, tick)
	x := launch(t, p, start.Add(time.Minute))
	if x.Job != one || p.Next(start.Add(time.Minute)) != nil || p.JobBlocked(next) != "draining other tasks" {
		t.Fatal("the interlude outlasted the ordinary work:", p.JobBlocked(next))
	}
}

// A solo submitted just after the previous one released, as a loop of
// solo runs does, still waits for the interlude.
func TestInterludeForSoloArrivingAfterRelease(t *testing.T) {
	p := New(4, 0, tick)
	p.Add(Spec{Project: "timing", Count: 1, Solo: true})
	owner := launch(t, p, start)
	batch := p.Add(Spec{Project: "rig", Count: 100})
	p.Finish(owner, 0, tick)
	released := start.Add(time.Minute)
	if x := launch(t, p, released); x.Job != batch {
		t.Fatal(x.Job.ID)
	}
	next := p.Add(Spec{Project: "timing", Count: 1, Solo: true})
	if p.JobBlocked(next) != Interlude {
		t.Fatal(p.JobBlocked(next))
	}
}

// Each job left waiting at the release still gets its turn: a job that
// could not start during the interlude holds the next solo afterwards.
func TestInterludeKeepsTurns(t *testing.T) {
	p := New(4, 0, tick)
	p.Add(Spec{Project: "timing", Count: 1, Solo: true})
	owner := launch(t, p, start)
	next := p.Add(Spec{Project: "timing", Count: 1, Solo: true})
	spec := Spec{Project: "cases", Label: "a", Count: 1, MaxLabel: 1}
	a, b := p.Add(spec), p.Add(spec)
	p.Finish(owner, 0, tick)
	released := start.Add(time.Minute)
	x := launch(t, p, released)
	if x.Job != a || p.JobBlocked(b) != "label limit" || p.JobBlocked(next) != Interlude {
		t.Fatal(x.Job.ID, p.JobBlocked(b), p.JobBlocked(next))
	}
	ended := released.Add(MinInterlude)
	if p.Next(ended) != nil || p.JobBlocked(next) != "waiting for ordinary jobs" {
		t.Fatal(p.JobBlocked(next))
	}
	p.Finish(x, 0, tick)
	if y := launch(t, p, ended); y.Job != b {
		t.Fatal(y.Job.ID)
	}
}

// --solo-gap 0 restores one start per waiting job between solos.
func TestSoloGapZero(t *testing.T) {
	p := New(4, 0, tick)
	p.SetSoloGap(0)
	next, batch := soloPair(t, p, 300*time.Second)
	if x := launch(t, p, start); x.Job != batch || p.Next(start) != nil || p.JobBlocked(next) != "draining other tasks" {
		t.Fatal(x.Job.ID, p.JobBlocked(next))
	}
}

// A partitioned solo left the other CPUs to everyone else: no interlude.
func TestPartitionedSoloNoInterlude(t *testing.T) {
	p := New(8, 0, tick)
	p.Add(Spec{Project: "timing", Count: 1, Solo: true, Reserve: set(t, "4-5")})
	owner := launch(t, p, start)
	next := p.Add(Spec{Project: "timing", Count: 1, Solo: true})
	p.Add(Spec{Project: "rig", Count: 100})
	p.Finish(owner, 0, tick)
	if x := launch(t, p, start); x.Job != next {
		t.Fatal("started", x.Job.ID, p.JobBlocked(next))
	}
}

// A handover in the middle of an interlude keeps its end, and one between
// the release and the next dispatch keeps the solo's run time.
func TestInterludeSurvivesHandover(t *testing.T) {
	p := New(4, 0, tick)
	next, _ := soloPair(t, p, 300*time.Second)
	restored, jobs, _ := roundTrip(t, p, nil)
	released := start.Add(300 * time.Second)
	launch(t, restored, released)
	if ends := restored.InterludeEnds(released); !ends.Equal(released.Add(100*time.Second)) || restored.JobBlocked(jobs[next.ID]) != Interlude {
		t.Fatal(ends.Sub(released), restored.JobBlocked(jobs[next.ID]))
	}
	live := make([]*Task, 0, len(restored.Live))
	for x := range restored.Live {
		live = append(live, x)
	}
	again, jobs, _ := roundTrip(t, restored, live)
	if ends := again.InterludeEnds(released); !ends.Equal(released.Add(100*time.Second)) || again.JobBlocked(jobs[next.ID]) != Interlude {
		t.Fatal(ends.Sub(released), again.JobBlocked(jobs[next.ID]))
	}
	if again.SoloGap() != DefaultSoloGap {
		t.Fatal(again.SoloGap())
	}
}

// v0.5.0 review: a 3-hour solo released while the only ordinary run waited
// for disk space it would never get, and the next solo waited out a whole
// hour's interlude on an empty pool. An interlude lasts only while ordinary
// work could use it.
func TestInterludeEndsWhenOrdinaryWorkCannotStart(t *testing.T) {
	p := New(4, 0, tick)
	p.SetSpace(map[uint64]uint64{1: gib})
	p.Add(Spec{Project: "timing", Count: 1, Solo: true})
	owner := launch(t, p, start)
	next := p.Add(Spec{Project: "timing", Count: 1, Solo: true})
	held := p.Add(Spec{Project: "rig", Count: 5, DiskNeed: 100 * gib, DiskDevice: 1})
	p.Finish(owner, 0, tick)
	released := start.Add(3 * time.Hour)
	if x := p.Next(released); x == nil || x.Job != next {
		t.Fatal("an empty pool held the solo for a run that cannot start:", p.JobBlocked(next), p.JobBlocked(held))
	}
}

// The same with the waiting work capped by --max: one task ran for the
// whole interlude while three CPUs stayed idle.
func TestInterludeEndsWhenOrdinaryWorkIsCapped(t *testing.T) {
	p := New(4, 0, tick)
	p.Add(Spec{Project: "timing", Count: 1, Solo: true})
	owner := launch(t, p, start)
	next := p.Add(Spec{Project: "timing", Count: 1, Solo: true})
	capped := p.Add(Spec{Project: "rig", Count: 1000, Max: 1})
	p.Finish(owner, 0, tick)
	released := start.Add(3 * time.Hour)
	x := launch(t, p, released)
	if x.Job != capped {
		t.Fatal(x.Job.ID)
	}
	at := released.Add(time.Second)
	settle(p, at, true)
	if p.Next(at) != nil || p.JobBlocked(next) != "draining other tasks" {
		t.Fatal("the interlude held the solo with three CPUs idle:", p.JobBlocked(next), p.JobBlocked(capped))
	}
	p.Finish(x, 0, tick)
	if y := launch(t, p, at); y.Job != next {
		t.Fatal(y.Job.ID)
	}
}

// waitKind is one kind of ordinary run for TestNoIdleWithWorkWaiting.
type waitKind struct {
	name string
	spec Spec
	use  uint64 // memory each task uses
}

// Every combination of two kinds of waiting run, arriving before or after
// a solo releases, with and without an interlude: the pool is never empty
// while a run could start on its own, and an interlude never holds the
// next solo with a CPU free unless an ordinary run could use it. Interlude,
// turns, memory turns and disk turns together must not idle the host.
func TestNoIdleWithWorkWaiting(t *testing.T) {
	const total = 16 * gib
	kinds := []waitKind{
		{name: "plain", spec: Spec{Project: "p"}},
		{name: "max 1", spec: Spec{Project: "m", Max: 1}},
		{name: "max-job 1", spec: Spec{Project: "l", Label: "l:shared", MaxLabel: 1}},
		{name: "memory", spec: Spec{Project: "mem", Label: "mem:big", MemoryNeed: 12 * gib, MemoryPinned: true}, use: 12 * gib},
		{name: "memory small", spec: Spec{Project: "mem2", Label: "mem:small", MemoryNeed: 4 * gib, MemoryPinned: true}, use: 4 * gib},
		{name: "disk tight", spec: Spec{Project: "d", DiskNeed: 9 * gib, DiskDevice: 1}},
		{name: "disk never", spec: Spec{Project: "dn", DiskNeed: 100 * gib, DiskDevice: 1}},
		{name: "after solo", spec: Spec{Project: "a"}},
	}
	passingHolds := map[string]bool{"": true, "cpu": true, "live limit": true, "measuring launch": true, "incomplete CPU reading": true}
	for _, gap := range []int{0, DefaultSoloGap} {
		for _, late := range []bool{false, true} {
			for _, a := range kinds {
				for _, b := range kinds {
					name := a.name + "+" + b.name
					if late {
						name += " late"
					}
					t.Run(name+" gap "+strconv.Itoa(gap), func(t *testing.T) {
						p := New(4, 0, tick)
						p.SetSoloGap(gap)
						space := map[uint64]uint64{1: 10 * gib}
						p.SetSpace(space)
						use := map[*Job]uint64{}
						ends := map[*Task]time.Time{}
						lasts := map[*Job]time.Duration{}
						first := p.Add(Spec{Project: "timing", Label: "t:one", Count: 1, Solo: true})
						lasts[first] = 40 * time.Second
						second := p.Add(Spec{Project: "timing", Label: "t:two", Count: 1, Solo: true})
						lasts[second] = 5 * time.Second
						var never []*Job
						add := func() {
							for i, k := range []waitKind{a, b} {
								s := k.spec
								s.Count = 6
								if s.Label == "" {
									s.Label = s.Project + ":" + strconv.Itoa(i)
								}
								if k.name == "after solo" {
									s.After = []int{second.ID}
								}
								j := p.Add(s)
								use[j], lasts[j] = k.use, time.Duration(3+4*i)*time.Second
								if k.name == "disk never" {
									never = append(never, j)
								}
							}
						}
						if !late {
							add()
						}
						for step := 0; len(p.Jobs) > 0; step++ {
							now := start.Add(time.Duration(step) * time.Second)
							if step > 3000 {
								t.Fatalf("work left at %v: %d runs", now.Sub(start), len(p.Jobs))
							}
							for x, end := range ends {
								if !now.Before(end) {
									delete(ends, x)
									p.Finish(x, 0, tick)
								}
							}
							if late && step == 41 {
								add()
							}
							if step == 600 {
								for _, j := range never {
									p.Withdraw(j)
								}
							}
							used, reading := uint64(0), map[*Task]uint64{}
							for x := range p.Live {
								reading[x] = use[x.Job]
								used += use[x.Job]
							}
							p.SetMemory(total-min(total, used), true, reading)
							p.SetSpace(space)
							settle(p, now, true)
							for x := p.Next(now); x != nil; x = p.Next(now) {
								ends[x] = now.Add(lasts[x.Job])
							}
							if len(p.Live) == 0 {
								for _, j := range p.Jobs {
									alone := j.DiskNeed == 0 || space[j.DiskDevice] >= j.DiskNeed
									if j.Waiting() > 0 && j.Prerequisite() == nil && alone {
										t.Fatalf("idle at %v with run %d (%s) able to start: held %q, solo held %q",
											now.Sub(start), j.ID, j.Label, p.JobBlocked(j), heldSolo(p))
									}
								}
							}
							if heldSolo(p) == Interlude && p.Free() >= 1 {
								ok := false
								for _, j := range p.Jobs {
									ok = ok || !j.Solo && j.Waiting() > 0 && passingHolds[p.JobBlocked(j)]
								}
								if !ok {
									t.Fatalf("the interlude held the solo at %v with %.0f CPUs free and no run to use them", now.Sub(start), p.Free())
								}
							}
						}
					})
				}
			}
		}
	}
}

func heldSolo(p *Pool) string {
	if j := p.Solo(); j != nil {
		return p.JobBlocked(j)
	}
	return ""
}
