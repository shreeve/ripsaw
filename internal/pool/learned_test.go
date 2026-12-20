package pool

import (
	"encoding/json"
	"strconv"
	"testing"
	"time"
)

const mib = 1 << 20

// exitWith ends a task whose largest reading was peak.
func exitWith(p *Pool, x *Task, peak uint64) {
	p.SetMemory(p.free, p.freeKnown, map[*Task]uint64{x: peak})
	p.Finish(x, 0, tick)
}

// run starts and ends n tasks of j, each peaking at peak.
func run(t *testing.T, p *Pool, j *Job, n int, peak uint64) {
	t.Helper()
	for range n {
		x := p.Next(start)
		if x == nil || x.Job != j {
			t.Fatalf("expected a start of job %d: %v", j.ID, p.JobBlocked(j))
		}
		exitWith(p, x, peak)
	}
}

func needOf(j *Job) (uint64, string) { return j.NeedSource() }

// Before five tasks of a label have exited, the declared need applies.
// Then the label's p90 peak × 1.25, rounded up to 64 MiB, replaces it, for
// this job and for later jobs with the label.
func TestLearnedNeedReplacesDeclared(t *testing.T) {
	p := New(16, 0, tick)
	j := p.Add(Spec{Project: "emdb", Label: "emdb:check", Count: 20, MemoryNeed: gib})
	run(t, p, j, 4, 184*mib)
	if need, from := needOf(j); need != gib || from != "declared" {
		t.Fatal(need, from)
	}
	run(t, p, j, 1, 184*mib)
	if need, from := needOf(j); need != 256*mib || from != "learned" {
		t.Fatal(need, from) // 184 × 1.25 = 230, rounded up to 256 MiB
	}
	later := p.Add(Spec{Project: "emdb", Label: "emdb:check", Count: 1, MemoryNeed: gib})
	if need, _ := needOf(later); need != 256*mib {
		t.Fatal("a later job of the label did not start from what it learned:", need)
	}
	bigger := p.Add(Spec{Project: "emdb", Label: "emdb:check", Count: 1, MemoryNeed: 4 * gib})
	if need, from := needOf(bigger); need != 4*gib || from != "declared" {
		t.Fatal("runs that declared 1 GiB undercut one declaring 4 GiB:", need, from)
	}
	if p90, n := p.Learned("emdb:check"); p90 != 184*mib || n != 5 {
		t.Fatal(p90, n)
	}
}

// One outlier among many tasks does not inflate every later task.
func TestLearnedNeedIgnoresOutlier(t *testing.T) {
	p := New(16, 0, tick)
	j := p.Add(Spec{Project: "rig", Label: "rig:unit", Count: 30, MemoryNeed: 4 * gib})
	run(t, p, j, 9, 100*mib)
	run(t, p, j, 1, 8*gib)
	if need, from := needOf(j); need != 128*mib || from != "learned" {
		t.Fatal(need, from)
	}
	peak, p90 := j.MemoryPeaks()
	if peak != 8*gib || p90 != 100*mib {
		t.Fatal(peak, p90)
	}
}

// A task that uses more than declared raises the learned need above it.
// A tiny task still needs at least 64 MiB.
func TestLearnedNeedFollowsUse(t *testing.T) {
	p := New(16, 0, tick)
	big := p.Add(Spec{Project: "a", Label: "a:big", Count: 5, MemoryNeed: gib})
	run(t, p, big, 5, 2*gib)
	if need, _ := needOf(big); need != 2*gib+512*mib {
		t.Fatal(need)
	}
	tiny := p.Add(Spec{Project: "a", Label: "a:tiny", Count: 5, MemoryNeed: gib})
	run(t, p, tiny, 5, mib)
	if need, _ := needOf(tiny); need != 64*mib {
		t.Fatal(need)
	}
}

// --memory-need N! keeps the declared need for a known-spiky workload.
func TestPinnedNeedStays(t *testing.T) {
	p := New(16, 0, tick)
	j := p.Add(Spec{Project: "a", Label: "a:spiky", Count: 10, MemoryNeed: 6 * gib, MemoryPinned: true})
	run(t, p, j, 6, 100*mib)
	if need, from := needOf(j); need != 6*gib || from != "pinned" {
		t.Fatal(need, from)
	}
	p.SetMemoryNeed(j, 2*gib, false)
	if need, from := needOf(j); need != 128*mib || from != "learned" {
		t.Fatal("an unpinned need should give way to the learned one:", need, from)
	}
}

// The learned need never exceeds the hard limit. Tasks stopped at their
// limit count at the limit.
func TestLearnedNeedBoundedByCap(t *testing.T) {
	p := New(16, 0, tick)
	j := p.Add(Spec{Project: "a", Label: "a:hog", Count: 10, MemoryCap: gib})
	run(t, p, j, 5, 3*gib)
	if need, from := needOf(j); need != gib || from != "cap" {
		t.Fatal(need, from)
	}
}

// A job with neither option is never held for memory, but its peaks are
// still learned for its label.
func TestLearnedNeedOnlyForJobsThatAsk(t *testing.T) {
	p := New(16, 0, tick)
	plain := p.Add(Spec{Project: "a", Label: "a:x", Count: 5})
	run(t, p, plain, 5, gib)
	if need, from := needOf(plain); need != 0 || from != "" {
		t.Fatal(need, from)
	}
	if _, n := p.Learned("a:x"); n != 5 {
		t.Fatal(n)
	}
}

// What a label learned survives a restart, through the pool's state file,
// and a handover.
func TestLearnedNeedPersists(t *testing.T) {
	p := New(16, 0, tick)
	j := p.Add(Spec{Project: "a", Label: "a:b", Count: 6, MemoryNeed: 4 * gib})
	run(t, p, j, 5, 500*mib)
	data, err := json.Marshal(p.Standing())
	if err != nil {
		t.Fatal(err)
	}
	var st Standing
	if err := json.Unmarshal(data, &st); err != nil {
		t.Fatal(err)
	}
	q := New(16, 0, tick)
	if err := q.SetStanding(st); err != nil {
		t.Fatal(err)
	}
	if need, _ := needOf(q.Add(Spec{Project: "a", Label: "a:b", Count: 1, MemoryNeed: 4 * gib})); need != 640*mib {
		t.Fatal("restart lost the learned need:", need)
	}
	restored, jobs, _ := roundTrip(t, p, nil)
	if need, _ := needOf(jobs[j.ID]); need != 640*mib {
		t.Fatal("handover lost the learned need:", need)
	}
	if peak, p90 := jobs[j.ID].MemoryPeaks(); peak != 500*mib || p90 != 500*mib {
		t.Fatal("handover lost the job's peaks:", peak, p90)
	}
	_ = restored
}

// Each label keeps a bounded window of recent peaks, so a workload that
// changes is relearned, and the profile cannot grow without bound.
func TestLearnedWindowIsBounded(t *testing.T) {
	p := New(16, 0, tick)
	j := p.Add(Spec{Project: "a", Label: "a:b", Count: 2 * peakWindow, MemoryNeed: gib})
	run(t, p, j, peakWindow, 4*gib)
	run(t, p, j, peakWindow, 100*mib)
	if p90, n := p.Learned("a:b"); p90 != 100*mib || n != peakWindow {
		t.Fatal(p90, n)
	}
}

// Burst at 08:58 on 12-19: emdb:check declared 1 GiB per task and used
// 0.18 GiB, so its reservations held memory that other work waited for.
// The learned need admits about four times as many tasks into the same
// memory (the 64 MiB rounding and the 1 GiB margin keep it below 5×).
func TestLearnedNeedAdmitsBurstMix(t *testing.T) {
	starts := func(learn bool) int {
		p := New(400, 1000, tick)
		j := p.Add(Spec{Project: "emdb", Label: "emdb:check", Count: 1000, MemoryNeed: gib})
		if learn {
			run(t, p, j, 5, 184*mib)
		}
		const free = 40 * gib
		p.SetMemory(free, true, nil)
		n := 0
		for {
			x := p.Next(start)
			if x == nil {
				break
			}
			n++
			use := map[*Task]uint64{}
			for t := range p.Live {
				use[t] = 184 * mib
			}
			p.SetMemory(free-uint64(n)*184*mib, true, use)
			settle(p, start.Add(tick), false)
		}
		if p.JobBlocked(j) != MemoryNeed {
			t.Fatal("stopped for another reason:", p.JobBlocked(j))
		}
		return n
	}
	declared, learned := starts(false), starts(true)
	if learned < 4*declared-8 {
		t.Fatalf("declared admitted %d, learned %d", declared, learned)
	}
}

// v0.5.0 review: five fast failures of e:big at 20 MiB turned the next
// run's declared 8 GiB into 64 MiB. Only a task that exited 0 teaches its
// label: not a failure, a -t kill, a memory kill or a cancelled run.
func TestLearnedNeedOnlyFromCleanExits(t *testing.T) {
	p := New(8, 0, tick)
	j := p.Add(Spec{Project: "e", Label: "e:big", Count: 20, MemoryNeed: 8 * gib})
	for _, code := range []int{1, 2, 124, 137, 125, 130} {
		x := launch(t, p, start)
		x.Saw(20 * mib)
		p.Finish(x, code, tick)
	}
	cancelled := p.Add(Spec{Project: "e", Label: "e:big", Count: 5, MemoryNeed: 8 * gib})
	var live []*Task
	for range 5 {
		x := p.Next(start)
		if x == nil {
			break
		}
		live = append(live, x)
	}
	p.Cancel(cancelled)
	for _, x := range live {
		x.Saw(20 * mib)
		p.Finish(x, 0, tick)
	}
	k := p.Add(Spec{Project: "e", Label: "e:big", Count: 100, MemoryNeed: 8 * gib})
	if need, from := needOf(k); need != 8*gib || from != "declared" {
		t.Fatal("learned from tasks that did not finish:", need>>20, "MiB", from)
	}
	if peak, _ := j.MemoryPeaks(); peak != 20*mib {
		t.Fatal("the run's own history lost its peaks:", peak)
	}
}

// v0.5.0 review: a run killed at --memory-max 1G was resubmitted with
// --memory-need 12G --memory-max 16G, and peaks held to 1 GiB made its need
// 1.25 GiB, so a 64 GiB host started all 16 tasks offered. A run learns only
// from peaks taken under a hard limit at least as large as its own.
func TestLearnedNeedIgnoresSmallerCaps(t *testing.T) {
	p := New(32, 0, tick)
	small := p.Add(Spec{Project: "e", Label: "e:big", Count: 5, MemoryCap: gib})
	run(t, p, small, 5, 3*gib) // clamped to 1 GiB, yet exited 0
	if need, from := needOf(small); need != gib || from != "cap" {
		t.Fatal(need, from)
	}
	big := p.Add(Spec{Project: "e", Label: "e:big", Count: 100, MemoryNeed: 12 * gib, MemoryCap: 16 * gib})
	if need, from := needOf(big); need != 12*gib || from != "declared" {
		t.Fatal("peaks under a 1 GiB limit undercut a 16 GiB run:", need>>20, "MiB", from)
	}
	capOnly := p.Add(Spec{Project: "e", Label: "e:big", Count: 1, MemoryCap: 16 * gib})
	if need, from := needOf(capOnly); need != 16*gib || from != "cap" {
		t.Fatal(need, from)
	}
	unlimited := p.Add(Spec{Project: "e", Label: "e:big", Count: 1, MemoryNeed: 12 * gib})
	if need, from := needOf(unlimited); need != 12*gib || from != "declared" {
		t.Fatal("peaks under a limit undercut a run with none:", need>>20, "MiB", from)
	}
	started, at := 0, start.Add(time.Second)
	for range 16 {
		at = at.Add(tick)
		settle(p, at, false)
		use := map[*Task]uint64{}
		for x := range p.Live {
			use[x] = 100 * mib
		}
		p.SetMemory(64*gib-uint64(len(p.Live))*100*mib, true, use)
		if x := p.Next(at); x != nil {
			started++
		}
	}
	if started > 5 {
		t.Fatalf("started %d tasks that may each use 12-16 GiB on a 64 GiB host", started)
	}
}

// Peaks from runs with no limit, or a larger one, still teach a run with a
// limit, so the burst mix keeps its learned need.
func TestLearnedNeedFromLargerCaps(t *testing.T) {
	p := New(16, 0, tick)
	free := p.Add(Spec{Project: "e", Label: "e:check", Count: 5, MemoryNeed: gib})
	run(t, p, free, 5, 184*mib)
	wide := p.Add(Spec{Project: "e", Label: "e:check", Count: 5, MemoryNeed: gib, MemoryCap: 8 * gib})
	if need, from := needOf(wide); need != 256*mib || from != "learned" {
		t.Fatal(need, from)
	}
	if p90, n := wide.Learned(); p90 != 184*mib || n != 5 {
		t.Fatal(p90, n)
	}
}

// A task handed over by a pool that saved no peak teaches nothing: its
// readings so far are lost, so its peak would be too low.
func TestLearnedNeedSkipsTasksWithoutTheirPeak(t *testing.T) {
	p := New(8, 0, tick)
	j := p.Add(Spec{Project: "e", Label: "e:h", Count: 10, MemoryNeed: 4 * gib})
	var live []*Task
	for i := range 5 {
		live = append(live, startMeasured(t, p, start.Add(time.Duration(i)*tick)))
	}
	saved := p.Save(live)
	for i := range saved.Tasks {
		saved.Tasks[i].Peak = 0 // as a pool before v0.5.0 saves them
	}
	q := New(8, 0, tick)
	jobs, tasks, err := q.Restore(saved)
	if err != nil {
		t.Fatal(err)
	}
	for _, x := range tasks {
		exitWith(q, x, 100*mib)
	}
	if need, from := needOf(jobs[j.ID]); need != 4*gib || from != "declared" {
		t.Fatal(need, from)
	}
}

// v0.5.0 review: past 1,024 labels the least recently used profile was
// evicted even while an outstanding run still learned into it, so its
// peaks went to an orphan that was never saved.
func TestProfileInUseNotEvicted(t *testing.T) {
	p := New(8, 0, tick)
	old := p.Add(Spec{Project: "a", Label: "a:old", Count: 10, MemoryNeed: gib, Max: 1})
	first := launch(t, p, start)
	// Each other label learns a peak, so a:old is the least recently used.
	for i := range maxProfiles {
		k := p.Add(Spec{Project: "b", Label: "b:" + strconv.Itoa(i), Count: 1})
		x := p.Next(start)
		if x == nil || x.Job != k {
			t.Fatal("expected a start of", k.ID, p.JobBlocked(k))
		}
		exitWith(p, x, mib)
	}
	exitWith(p, first, 100*mib)
	run(t, p, old, 4, 100*mib)
	if _, n := p.Learned("a:old"); n != 5 {
		t.Fatal("the outstanding run's profile was evicted:", n)
	}
	if len(p.profiles) > maxProfiles+1 {
		t.Fatal(len(p.profiles))
	}
}

// Light tasks of a job do not teach a later run that declares more: an
// agent retrying OOM-killed tasks with a bigger --memory-need keeps it
// (v0.5.0 second review). Runs declaring the same need still learn.
func TestLearnedNeedIgnoresSmallerDeclaredNeeds(t *testing.T) {
	p := New(32, 0, tick)
	light := p.Add(Spec{Project: "r", Label: "r:mix", Count: 5})
	run(t, p, light, 5, 40*mib)
	retry := p.Add(Spec{Project: "r", Label: "r:mix", Count: 4, MemoryNeed: 12 * gib, MemoryCap: 16 * gib})
	if need, from := needOf(retry); need != 12*gib || from != "declared" {
		t.Fatal("light tasks undercut a declared 12 GiB retry:", need>>20, "MiB", from)
	}
	p = New(32, 0, tick)
	same := p.Add(Spec{Project: "r", Label: "r:unit", Count: 5, MemoryNeed: 2 * gib, MemoryCap: 4 * gib})
	run(t, p, same, 5, 200*mib)
	next := p.Add(Spec{Project: "r", Label: "r:unit", Count: 5, MemoryNeed: 2 * gib, MemoryCap: 4 * gib})
	if need, from := needOf(next); from != "learned" || need >= gib {
		t.Fatal("same-need runs stopped learning:", need>>20, "MiB", from)
	}
}
