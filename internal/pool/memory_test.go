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
	if p.JobBlocked(big) != MemoryNeed || p.JobBlocked(small) != MemoryTurn || p.JobBlocked(other) != "" {
		t.Fatal(p.JobBlocked(big), p.JobBlocked(small), p.JobBlocked(other))
	}
	p.SetMemory(13*gib, true, nil)
	if x := launch(t, p, start.Add(2*tick)); x.Job != big {
		t.Fatal("started", x.Job.Project)
	}
}

// set --job --memory-need takes effect on the next dispatch: the first job
// held for memory is chosen again, without waiting for a reading.
func TestSetMemoryNeed(t *testing.T) {
	p := New(16, 0, tick)
	small := p.Add(Spec{Project: "b", Count: 4, MemoryNeed: 2 * gib})
	x := startMeasured(t, p, start)
	big := p.Add(Spec{Project: "a", Count: 2, MemoryNeed: 10 * gib})
	p.SetMemory(12*gib, true, nil)
	if p.JobBlocked(big) != MemoryNeed || p.JobBlocked(small) != MemoryTurn {
		t.Fatal(p.JobBlocked(big), p.JobBlocked(small))
	}
	p.SetMemoryNeed(big, 0, false) // no --memory-max either, so no need at all
	if big.Need() != 0 || p.JobBlocked(big) != "" || p.JobBlocked(small) != "" {
		t.Fatal(big.Need(), p.JobBlocked(big), p.JobBlocked(small))
	}
	p.SetMemoryNeed(small, 9*gib, false) // its running task now sets aside 9G
	if p.ReservedMemory() != 9*gib || p.JobBlocked(small) != MemoryNeed {
		t.Fatal(p.ReservedMemory(), p.JobBlocked(small))
	}
	p.SetMemory(12*gib, true, map[*Task]uint64{x: 3 * gib})
	p.SetMemoryNeed(small, gib, false)
	if small.Need() != gib || p.JobBlocked(small) != "" {
		t.Fatal(small.Need(), p.JobBlocked(small))
	}
}

// A job that would not fit even once the running tasks with a need exit
// holds no one: it would hold them as long as unrelated work runs. It
// starts when the pool is empty.
func TestMemoryNeedOversizedHoldsNoOne(t *testing.T) {
	p := New(16, 0, tick)
	plain := p.Add(Spec{Project: "c", Count: 4})
	y := startMeasured(t, p, start)
	small := p.Add(Spec{Project: "b", Count: 4, MemoryNeed: 1 * gib})
	x := startMeasured(t, p, start.Add(tick))
	huge := p.Add(Spec{Project: "a", Count: 1, MemoryNeed: 100 * gib})
	p.SetMemory(60*gib, true, map[*Task]uint64{x: gib})
	if p.JobBlocked(huge) != MemoryNeed || p.JobBlocked(small) != "" || p.JobBlocked(plain) != "" {
		t.Fatal(p.JobBlocked(huge), p.JobBlocked(small), p.JobBlocked(plain))
	}
	p.Finish(x, 0, 0)
	p.Finish(y, 0, 0)
	if z := p.Next(start.Add(2 * tick)); z == nil || z.Job != huge {
		t.Fatal("the oversized job did not start in the empty pool:", z)
	}
}

// One that would fit once the tasks with a need exit holds only them.
func TestMemoryNeedFirstHeldLetsPlainWorkRun(t *testing.T) {
	p := New(16, 0, tick)
	plain := p.Add(Spec{Project: "c", Count: 4})
	startMeasured(t, p, start)
	small := p.Add(Spec{Project: "b", Count: 4, MemoryNeed: 4 * gib})
	x := startMeasured(t, p, start.Add(tick))
	big := p.Add(Spec{Project: "a", Count: 1, MemoryNeed: 8 * gib})
	p.SetMemory(6*gib, true, map[*Task]uint64{x: 4 * gib}) // 8G + 1G fits in 6G + 4G
	if p.JobBlocked(big) != MemoryNeed || p.JobBlocked(small) != MemoryTurn || p.JobBlocked(plain) != "" {
		t.Fatal(p.JobBlocked(big), p.JobBlocked(small), p.JobBlocked(plain))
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

// A reading past the hard limit, from a task being stopped for it, counts
// at the limit in the task's peak.
func TestMemoryPeakStopsAtCap(t *testing.T) {
	p := New(16, 0, tick)
	j := p.Add(Spec{Project: "a", Count: 2, MemoryCap: 4 * gib})
	x := launch(t, p, start)
	p.SetMemory(20*gib, true, map[*Task]uint64{x: 9 * gib})
	if j.Need() != 4*gib || x.Memory != 9*gib || x.Peak != 4*gib {
		t.Fatal(j.Need(), x.Memory, x.Peak)
	}
}

// A job with a task running is making progress: it holds no one behind it,
// even when its next task does not fit.
func TestMemoryNeedRunningJobHoldsNoOne(t *testing.T) {
	p := New(16, 0, tick)
	huge := p.Add(Spec{Project: "a", Count: 2, MemoryNeed: 100 * gib})
	x := startMeasured(t, p, start)
	plain := p.Add(Spec{Project: "c", Count: 1})
	small := p.Add(Spec{Project: "b", Count: 1, MemoryNeed: 1 * gib})
	p.SetMemory(60*gib, true, map[*Task]uint64{x: gib})
	// The small job, with nothing running, is first in line instead: it
	// would fit once the huge task exits, so plain work still starts.
	if p.JobBlocked(small) != MemoryNeed || p.JobBlocked(huge) != MemoryTurn || p.JobBlocked(plain) != "" {
		t.Fatal(p.JobBlocked(small), p.JobBlocked(huge), p.JobBlocked(plain))
	}
}

// Status names the run at the front of the memory queue, what fits now and
// what each run sets aside.
func TestMemoryFront(t *testing.T) {
	p := New(16, 0, tick)
	big := p.Add(Spec{Project: "a", Label: "a:big", Count: 2, MemoryNeed: 3 * gib, MemoryPinned: true})
	p.SetMemory(8*gib, true, nil)
	x := startMeasured(t, p, start) // 3G set aside
	p.SetMemory(8*gib, true, map[*Task]uint64{x: gib})
	if p.MemoryFront() != nil {
		t.Fatal("a front with nothing held")
	}
	if aside := p.SetAsideMemory(); aside[big] != 2*gib || p.MemoryFits() != 5*gib {
		t.Fatal(aside, p.MemoryFits())
	}
	huge := p.Add(Spec{Project: "b", Label: "b:huge", Count: 1, MemoryNeed: 6 * gib})
	small := p.Add(Spec{Project: "c", Label: "c:small", Count: 4, MemoryNeed: gib})
	p.SetMemory(8*gib, true, map[*Task]uint64{x: gib})
	if p.JobBlocked(huge) != MemoryNeed || p.JobBlocked(small) != MemoryTurn || p.MemoryFront() != huge {
		t.Fatal(p.JobBlocked(huge), p.JobBlocked(small), p.MemoryFront())
	}
}
