package pool

// Memory admission. A job that declares how much memory one task may need
// (run --memory-need) starts a task only while the host has that much free,
// after setting aside what running tasks may still grow into. Without a
// declared need, a hard limit (run --memory-max) is the need: the task may
// grow that far, so the pool sets that much aside. Once a label has enough
// measured tasks, their learned need replaces either (learned.go). The pool
// measures each task, so a reservation shrinks as the task grows into its
// need and ends when it exits.
//
// Jobs with a need start in the usual fair order. While the first of them
// with no task running does not fit, other jobs with a need wait behind
// it, so a stream of smaller tasks cannot take every freed gigabyte and
// starve a larger one. Only quick tasks that do not delay it may pass it
// (pooled.go). A job with a task running is making progress, and
// holds no one; nor does one that would not fit even once the running
// tasks with a need exit, or it would hold them for as long as unrelated
// work runs. Such a job starts when enough memory comes free, or in an
// empty pool.
//
// Jobs with neither option are never held for memory: their memory shows
// up in the free reading, and the memory pressure guard still applies.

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
	p.endPasses()
	for t, bytes := range use {
		t.Memory = bytes
		t.Saw(bytes)
	}
	p.chooseFirstHeld()
}

// SetMemoryNeed changes a job's declared need (set --job --memory-need),
// pinned or not. Zero removes it, so the learned need or the hard limit
// applies. Running tasks of the job reserve by the new need at once. The
// first job held for memory is chosen again, so the next dispatch judges
// every job by the new need.
func (p *Pool) SetMemoryNeed(j *Job, need uint64, pinned bool) {
	j.MemoryNeed, j.MemoryPinned = need, pinned && need > 0
	p.chooseFirstHeld()
}

// chooseFirstHeld picks, in fair order, the first job held for memory and
// on each filesystem the first held for disk space (space.go). Candidates
// have no task running, are held by a need, and would fit every need they
// declare once the running tasks with a need exit. A job with both needs
// keeps its turn on both while either holds it: otherwise streams of
// memory-only and disk-only jobs could take turns and starve it.
func (p *Pool) chooseFirstHeld() {
	was := p.firstHeld
	// The first keeps its turn while tasks that passed it run, as memory
	// they use beyond their readings must not count against it: but only
	// for a while, in case one hangs.
	kept := !p.passSince.IsZero() && p.clock.Sub(p.passSince) < 2*passWall
	// Judge each job on its own fit, not behind the previous first.
	p.firstHeld, p.spaceFirst, p.sums = nil, nil, nil
	var first *Job
	space := make(map[uint64]*Job)
	// Tasks take memory that their readings miss, so a run that nearly fits
	// could look too large for as long as others run. Allow a little for
	// that, once: a run that loses its turn even so is judged by the
	// readings from then on. Otherwise one too large for the host would
	// take the turn, drain the pool and lose it, again and again.
	use := p.needUse()
	room := p.free + use
	slack := room + min(use/8, MemoryMargin)
	fits := func(j *Job) bool {
		if j == was && kept {
			return true
		}
		if j.strict {
			return p.fitsLater(j, room)
		}
		return p.fitsLater(j, slack)
	}
	if was != nil && !fits(was) {
		was.strict = true
	}
	for _, j := range p.Jobs {
		if j.Running != 0 || j.Waiting() == 0 || !fits(j) {
			continue
		}
		if why := p.JobBlocked(j); why != MemoryNeed && why != DiskSpace {
			continue
		}
		if j.Need() > 0 && (first == nil || j.less(first)) {
			first = j
		}
		if k := space[j.DiskDevice]; j.DiskNeed > 0 && (k == nil || j.less(k)) {
			space[j.DiskDevice] = j
		}
	}
	p.firstHeld, p.spaceFirst, p.sums = first, space, nil
}

// fitsLater means a job with a need would fit each need it declares once
// the running tasks with a need exit. room is free memory plus what those
// tasks use. Memory without a reading never holds, so it always fits.
func (p *Pool) fitsLater(j *Job, room uint64) bool {
	if need := j.Need(); need > 0 && p.freeKnown && need+MemoryMargin > room {
		return false
	}
	if j.DiskNeed > 0 {
		free, ok := p.space[j.DiskDevice]
		if !ok || j.DiskNeed+p.SpaceReserve() > free+p.SetAside(j.DiskDevice) {
			return false
		}
	}
	return j.Need() > 0 || j.DiskNeed > 0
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

// ReservedMemory is what running tasks may still grow into, together
// (pooled.go).
func (p *Pool) ReservedMemory() uint64 {
	return p.reserved().all.total()
}

// memoryBlock holds a start whose need does not fit, and starts with a need
// behind the first job held for memory. Without a reading it never holds,
// and an empty pool always starts: work must make progress, and the memory
// pressure guard still applies.
func (p *Pool) memoryBlock(j *Job) string {
	need := j.Need()
	if need == 0 || j.Waiting() == 0 || !p.freeKnown || len(p.Live) == 0 {
		return ""
	}
	if first := p.firstHeld; first != nil && first != j && first.Waiting() > 0 && !p.mayPass(j) {
		return MemoryTurn
	}
	if !p.fitsBeside(p.reserved().all, j, p.free) {
		return MemoryNeed
	}
	return ""
}

// MemoryFront is the run at the front of the memory queue: the first held
// for memory, whom the others with a need wait behind, or without one the
// first in fair order whose own need does not fit now. Nil when no run
// waits for memory.
func (p *Pool) MemoryFront() *Job {
	if j := p.firstHeld; j != nil && j.Waiting() > 0 {
		return j
	}
	var front *Job
	for _, j := range p.Jobs {
		if j.Waiting() > 0 && j.Need() > 0 && (front == nil || j.less(front)) && p.JobBlocked(j) == MemoryNeed {
			front = j
		}
	}
	return front
}

// MemoryFits is the largest need that fits now, beside what running tasks
// may still grow into and the margin; zero without a reading. A pooled task
// adds less than its need, so it can start with a little less.
func (p *Pool) MemoryFits() uint64 {
	used := p.ReservedMemory() + MemoryMargin
	if !p.freeKnown || p.free <= used {
		return 0
	}
	return p.free - used
}

// SetAsideMemory is what each run's running tasks may still grow into, for
// runs that set any aside. The values sum to ReservedMemory: a pooled
// total is shared out by each run's own gaps.
func (p *Pool) SetAsideMemory() map[*Job]uint64 {
	aside := make(map[*Job]uint64)
	r := p.reserved().all
	total := r.total()
	for t := range p.Live {
		if need := t.Job.Need(); need > t.Memory {
			aside[t.Job] += need - t.Memory
		}
	}
	if total == r.full {
		return aside
	}
	left := total
	var last *Job
	for _, j := range p.Jobs {
		if gap := aside[j]; gap > 0 {
			aside[j] = min(left, uint64(float64(gap)/float64(r.full)*float64(total)))
			left -= aside[j]
			last = j
		}
	}
	if last != nil {
		aside[last] += left // rounding
	}
	return aside
}
