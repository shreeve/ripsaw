package pool

import (
	"testing"
	"time"
)

const gib = 1 << 30

// startMeasured starts a task and reads it, so its job may start the next
// one before the first exits.
func startMeasured(t *testing.T, p *Pool, at time.Time) *Task {
	t.Helper()
	x := launch(t, p, at)
	settle(p, at.Add(tick), true)
	return x
}

// Each start sets aside its job's need until the task grows into it.
func TestMemoryNeedReservesGrowth(t *testing.T) {
	p := New(16, 0, tick)
	j := p.Add(Spec{Project: "a", Count: 6, MemoryNeed: 4 * gib})
	p.SetMemory(13*gib, true, nil)
	x := startMeasured(t, p, start)
	startMeasured(t, p, start.Add(tick))
	startMeasured(t, p, start.Add(2*tick)) // 8G set aside + 4G + 1G margin = 13G
	if p.Next(start) != nil || p.JobBlocked(j) != MemoryNeed {
		t.Fatal("started past free memory:", p.JobBlocked(j))
	}
	// The tasks grew to 3G each, so 1G each is still set aside.
	use := map[*Task]uint64{}
	for task := range p.Live {
		use[task] = 3 * gib
	}
	p.SetMemory(4*gib, true, use)
	if p.ReservedMemory() != 3*gib || p.Next(start) != nil || p.JobBlocked(j) != MemoryNeed {
		t.Fatal(p.ReservedMemory())
	}
	p.Finish(x, 0, 0)
	p.SetMemory(7*gib, true, nil) // 2G set aside + 4G + 1G
	launch(t, p, start)
}

// Jobs without a need, and pools without a reading, are not held.
func TestMemoryNeedOptional(t *testing.T) {
	p := New(16, 0, tick)
	plain := p.Add(Spec{Project: "a", Count: 3})
	p.SetMemory(0, true, nil)
	startMeasured(t, p, start)
	startMeasured(t, p, start.Add(tick))
	if p.JobBlocked(plain) != "" {
		t.Fatal(p.JobBlocked(plain))
	}
	j := p.Add(Spec{Project: "b", Count: 2, MemoryNeed: 4 * gib})
	if p.JobBlocked(j) != MemoryNeed {
		t.Fatal("a need did not fit and was not held")
	}
	p.SetMemory(0, false, nil)
	if p.JobBlocked(j) != "" {
		t.Fatal("held without a reading")
	}
}

// An empty pool starts a task even when its need does not fit, so work
// always makes progress; the pressure guard still applies.
func TestMemoryNeedEmptyPoolStarts(t *testing.T) {
	p := New(16, 0, tick)
	p.Add(Spec{Project: "a", Count: 2, MemoryNeed: 64 * gib})
	p.SetMemory(8*gib, true, nil)
	launch(t, p, start)
	if p.Next(start) != nil {
		t.Fatal("second task started without memory")
	}
}

// A task that outgrows the declared need raises the job's need.
func TestMemoryNeedFollowsPeak(t *testing.T) {
	p := New(16, 0, tick)
	j := p.Add(Spec{Project: "a", Count: 3, MemoryNeed: 2 * gib})
	x := launch(t, p, start)
	p.SetMemory(20*gib, true, map[*Task]uint64{x: 6 * gib})
	if j.Need() != 6*gib || p.ReservedMemory() != 0 {
		t.Fatal(j.Need(), p.ReservedMemory())
	}
	p.Finish(x, 0, 0)
	if j.Need() != 6*gib {
		t.Fatal("the peak was forgotten when the task exited")
	}
}

// While the first job held for memory does not fit, later jobs with a need
// wait behind it, so smaller tasks cannot take every freed gigabyte. Jobs
// without a need still start.
func TestMemoryNeedFirstHeldIsNotStarved(t *testing.T) {
	p := New(16, 0, tick)
	small := p.Add(Spec{Project: "b", Count: 4, MemoryNeed: 2 * gib})
	startMeasured(t, p, start)
	big := p.Add(Spec{Project: "a", Count: 1, MemoryNeed: 10 * gib})
	other := p.Add(Spec{Project: "c", Count: 1})
	p.SetMemory(12*gib, true, nil) // big: 2G set aside + 10G + 1G > 12G
	if p.JobBlocked(big) != MemoryNeed || p.JobBlocked(small) != MemoryNeed || p.JobBlocked(other) != "" {
		t.Fatal(p.JobBlocked(big), p.JobBlocked(small), p.JobBlocked(other))
	}
	p.SetMemory(13*gib, true, nil)
	if x := launch(t, p, start.Add(2*tick)); x.Job != big {
		t.Fatal("started", x.Job.Project)
	}
}

// A job that could not fit even after every task with a need exits does
// not hold the others: they would wait forever.
func TestMemoryNeedUnfittableFirstDoesNotHold(t *testing.T) {
	p := New(16, 0, tick)
	small := p.Add(Spec{Project: "b", Count: 4, MemoryNeed: 1 * gib})
	x := startMeasured(t, p, start)
	huge := p.Add(Spec{Project: "a", Count: 1, MemoryNeed: 100 * gib})
	p.SetMemory(60*gib, true, map[*Task]uint64{x: gib})
	if p.JobBlocked(huge) != MemoryNeed || p.JobBlocked(small) != "" {
		t.Fatal(p.JobBlocked(huge), p.JobBlocked(small))
	}
}

// A handover keeps each job's largest measured use.
func TestMemoryNeedPeakSurvivesHandover(t *testing.T) {
	p := New(16, 0, tick)
	j := p.Add(Spec{Project: "a", Count: 2, MemoryNeed: 2 * gib})
	x := launch(t, p, start)
	p.SetMemory(20*gib, true, map[*Task]uint64{x: 5 * gib})
	jobs, _, err := New(16, 0, tick).Restore(p.Save([]*Task{x}))
	if err != nil || jobs[j.ID].Need() != 5*gib {
		t.Fatal(err, jobs[j.ID].Need())
	}
}

// Without a declared need, a task may grow to its hard limit, so that is
// what the pool sets aside. A declared need below the limit wins.
func TestMemoryCapIsTheNeed(t *testing.T) {
	p := New(16, 0, tick)
	capped := p.Add(Spec{Project: "a", Count: 6, MemoryCap: 6 * gib})
	p.SetMemory(20*gib, true, nil)
	for i := range 3 { // 12G set aside + 6G + 1G margin = 19G
		startMeasured(t, p, start.Add(time.Duration(i)*tick))
	}
	if p.Next(start) != nil || p.JobBlocked(capped) != MemoryNeed {
		t.Fatal("started past its limits:", p.JobBlocked(capped))
	}
	declared := &Job{Spec: Spec{MemoryNeed: 2 * gib, MemoryCap: 6 * gib}}
	if declared.Need() != 2*gib {
		t.Fatal(declared.Need())
	}
}

// Separate submissions that arrive together share one reading: each start
// sets aside its need at once, so together they cannot overcommit it.
func TestMemorySimultaneousSubmissions(t *testing.T) {
	p := New(16, 0, tick)
	var jobs []*Job
	for _, project := range []string{"a", "b", "c", "d", "e"} {
		jobs = append(jobs, p.Add(Spec{Project: project, Count: 1, MemoryNeed: 3 * gib}))
	}
	p.SetMemory(10*gib, true, nil)
	for i := range 3 { // 6G set aside + 3G + 1G margin = 10G
		startMeasured(t, p, start.Add(time.Duration(i)*tick))
	}
	if p.Next(start) != nil {
		t.Fatal("a fourth 3G task started in 10G")
	}
	held := 0
	for _, j := range jobs {
		if p.JobBlocked(j) == MemoryNeed {
			held++
		}
	}
	if len(p.Live) != 3 || held != 2 {
		t.Fatal(len(p.Live), held)
	}
}
