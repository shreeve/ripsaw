package pool

// Memory admission. A job that declares how much memory one task may need
// (run --memory-need) starts a task only while the host has that much free,
// after setting aside what running tasks may still grow into. Without a
// declared need, a hard limit (run --memory-max) is the need: the task may
// grow that far, so the pool sets that much aside. The pool
// measures each task, so a reservation shrinks as the task grows into its
// need and ends when it exits. A task that grows past the declared need
// raises the job's need to the largest use seen.
//
// Jobs with a need start in the usual fair order. While the first of them
// with no task running does not fit, other jobs with a need wait behind
// it, so a stream of smaller tasks cannot take every freed gigabyte and
// starve a larger one. A job with a task running is making progress, and
// holds no one.
// If it would not fit even once the running tasks with a need exit, every
// other job waits behind it too, until it fits or the pool is empty: an
// empty pool always starts a task, so no job waits forever.
//
// Otherwise jobs with neither option are unaffected: their memory shows up
// in the free reading, and the memory pressure guard still applies.

// MemoryNeed is the hold reason while a declared need does not fit.
const MemoryNeed = "memory need"

// MemoryTurn is the hold reason behind the first job held for memory.
const MemoryTurn = "memory turn"

// MaxMemoryNeed bounds a declared need, so sums over live tasks cannot
// overflow.
const MaxMemoryNeed = 1 << 50

// MemoryMargin stays free beyond every reservation: for the kernel, and
// for growth since the latest reading.
const MemoryMargin = 1 << 30

// SetMemory records the latest reading: the memory new work can use (the
// host's available memory, or less under a limit on the pool), and each
// running task's use. A task missing from use keeps its previous value.
func (p *Pool) SetMemory(free uint64, ok bool, use map[*Task]uint64) {
	p.free, p.freeKnown = free, ok
	for t, bytes := range use {
		t.Memory = bytes
		// A reading past the hard limit is a task being stopped for it.
		if limit := t.Job.MemoryCap; limit > 0 {
			bytes = min(bytes, limit)
		}
		t.Job.memoryPeak = max(t.Job.memoryPeak, bytes)
	}
	// Judge each job on its own fit, not behind the previous first.
	p.firstHeld = nil
	var first *Job
	for _, j := range p.Jobs {
		if j.Need() > 0 && j.Running == 0 && j.Waiting() > 0 && (first == nil || j.less(first)) && p.JobBlocked(j) == MemoryNeed {
			first = j
		}
	}
	p.firstHeld = first
	p.drainHeld = first != nil && first.Need()+MemoryMargin > p.free+p.needUse()
}

// needUse is the memory that running tasks with a need hold now, which
// returns when they exit.
func (p *Pool) needUse() uint64 {
	var total uint64
	for t := range p.Live {
		if t.Job.Need() > 0 {
			total += t.Memory
		}
	}
	return total
}

// FreeMemory is the latest reading of memory new work can use, if any.
func (p *Pool) FreeMemory() (uint64, bool) { return p.free, p.freeKnown }

// Need is the most memory one task of this job is expected to use: the
// declared need, else the hard limit, raised by the largest use seen.
// Zero means neither was given.
func (j *Job) Need() uint64 {
	need := j.MemoryNeed
	if need == 0 {
		need = j.MemoryCap
	}
	if need == 0 {
		return 0
	}
	return max(need, j.memoryPeak)
}

// ReservedMemory is what running tasks may still grow into.
func (p *Pool) ReservedMemory() uint64 {
	var total uint64
	for t := range p.Live {
		if need := t.Job.Need(); need > t.Memory {
			total += need - t.Memory
		}
	}
	return total
}

// memoryBlock holds a start whose need does not fit, and starts behind the
// first job held for memory. Without a reading it never holds, and an empty
// pool always starts: work must make progress, and the memory pressure
// guard still applies.
func (p *Pool) memoryBlock(j *Job) string {
	need := j.Need()
	if j.Waiting() == 0 || !p.freeKnown || len(p.Live) == 0 {
		return ""
	}
	if first := p.firstHeld; first != nil && first != j && first.Waiting() > 0 && (need > 0 || p.drainHeld) {
		return MemoryTurn
	}
	if need > 0 && p.free < p.ReservedMemory()+need+MemoryMargin {
		return MemoryNeed
	}
	return ""
}
