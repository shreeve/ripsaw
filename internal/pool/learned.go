package pool

import (
	"math"
	"slices"
	"time"
)

// Learned memory needs. Each task's peak, the largest reading over its
// life, joins a window of recent peaks for its label. Once a label has
// minSamples peaks a run can learn from, a task of a run that asks for
// memory admission needs their p90 × 1.25, rounded up to 64 MiB. That
// replaces a declared --memory-need, which is only a starting point unless
// pinned, and stays within --memory-max. A task that grows past its
// reservation is fine: its hard limit and the memory pressure guard still
// apply.
//
// A p90 over a window, not the largest use ever seen, so that one outlier
// cannot inflate every later task, and a workload that changes is relearned.
//
// Only a task that exited 0, in a run not cancelled, teaches the label: a
// fast failure, or a task stopped by -t, a cancel or its memory limit,
// stopped short of what the work uses (v0.5.0 review: five fast failures
// turned a declared 8 GiB into 64 MiB). Each peak keeps the --memory-max
// it ran under, which clamps it, and a run learns only from peaks taken
// under a limit at least as large as its own (no limit counts as the
// largest): a task held to 1 GiB says nothing about one allowed 16 GiB.
// Each peak also keeps the --memory-need its run declared, and a run learns
// only from peaks of runs that declared at least as much: light tasks of a
// job say nothing about a retry that asks for more (v0.5.0 second review).

// MinSamples is how many clean tasks a label needs before its memory need
// or its CPU start charge is learned.
const MinSamples = minSamples

const (
	peakWindow  = 200      // recent peaks kept per label
	minSamples  = 5        // peaks before a label's need is learned
	needStep    = 64 << 20 // learned needs are whole multiples of this
	maxProfiles = 1024     // labels remembered; the least recently used go first
)

// peaks is a window of a run's recent task peaks, in bytes, for history.
type peaks struct {
	ring []uint64 // oldest at next once full
	next int
	p90  uint64
	top  uint64 // the largest peak ever added
	own  spread // the newest poolOwn, made when asked for (pooled.go)
}

func (w *peaks) add(v uint64) {
	if len(w.ring) < peakWindow {
		w.ring = append(w.ring, v)
	} else {
		w.ring[w.next] = v
		w.next = (w.next + 1) % peakWindow
	}
	w.top, w.own = max(w.top, v), spread{}
	sorted := slices.Sorted(slices.Values(w.ring))
	w.p90 = sorted[(9*len(sorted)+9)/10-1] // nearest rank
}

// list is the window, oldest first.
func (w *peaks) list() []uint64 {
	return append(slices.Clone(w.ring[w.next:]), w.ring[:w.next]...)
}

// sample is one task's peak, the hard limit it ran under (zero for none)
// and the memory need its run declared (zero for none).
type sample struct{ peak, cap, need uint64 }

// learnKey is what a run learns by: its hard limit and declared need.
type learnKey struct{ limit, need uint64 }

// profile is a label's window of recent peaks that a run may learn from,
// and of its recent tasks' average CPUs.
type profile struct {
	ring  []sample // oldest at next once full
	next  int
	used  uint64                    // the pool's update sequence at the last add
	cache map[learnKey]learnedPeaks // by a run's limit and need, cleared on add
	cpus  cpuWindow
	walls cpuWindow // recent clean tasks' run times, in seconds (pooled.go)
	// ramping counts live tasks of the label still on their learned floor.
	ramping int
}

type learnedPeaks struct {
	p90 uint64
	n   int
	all spread // set from poolSamples peaks on
}

func (w *profile) add(v sample) {
	if len(w.ring) < peakWindow {
		w.ring = append(w.ring, v)
	} else {
		w.ring[w.next] = v
		w.next = (w.next + 1) % peakWindow
	}
	clear(w.cache)
}

// list is the window, oldest first.
func (w *profile) list() []sample {
	return append(slices.Clone(w.ring[w.next:]), w.ring[:w.next]...)
}

// covers means a peak taken under limit c says what a task with hard limit
// limit may use: c is no limit, or at least as large as limit.
func covers(c, limit uint64) bool { return c == 0 || limit != 0 && c >= limit }

// teaches means sample s says what a task of a run learning by k may use:
// its limit covers k's, and its run declared at least k's need.
func (s sample) teaches(k learnKey) bool { return covers(s.cap, k.limit) && s.need >= k.need }

// under is the p90 of the peaks a run learning by k may learn from, and
// how many there are.
func (w *profile) under(k learnKey) (uint64, int) {
	if w == nil {
		return 0, 0
	}
	if v, ok := w.cache[k]; ok {
		return v.p90, v.n
	}
	var use []uint64
	for _, s := range w.ring {
		if s.teaches(k) {
			use = append(use, s.peak)
		}
	}
	var v learnedPeaks
	if v.n = len(use); v.n >= poolSamples {
		v.all = newSpread(use)
	}
	if v.n > 0 {
		slices.Sort(use)
		v.p90 = use[(9*v.n+9)/10-1] // nearest rank
	}
	if w.cache == nil {
		w.cache = make(map[learnKey]learnedPeaks)
	}
	w.cache[k] = v
	return v.p90, v.n
}

// need is the learned need for a run learning by k, or zero before
// minSamples peaks it may learn from.
func (w *profile) need(k learnKey) uint64 {
	p90, n := w.under(k)
	if n < minSamples {
		return 0
	}
	return roundNeed(p90)
}

func roundNeed(p90 uint64) uint64 {
	n := p90 + p90/4
	return max(needStep, (n+needStep-1)/needStep*needStep)
}

// Learned CPU. A job's unmeasured task is charged one CPU until its first
// reading. A multithreaded build submitted as one-task runs is never
// measured before the next one starts: on an 18-CPU Mac twelve zig builds,
// each using about 14 CPUs, started at once (v0.5.3). So each label also
// keeps the average CPUs (CPU time over wall time) of its recent tasks
// that exited 0, in a window like its memory peaks, and once it has
// minSamples, an unmeasured task of the label is charged their p90, at
// least one CPU and at most the budget, until a reading replaces it.
// A build that spends its first second starting up at one CPU would shed
// that charge at its second reading (v0.5.3 review: eight of twelve
// builds started in the first second). So the charge stays a floor,
// max(measured, learned), until a reading reaches rampReached of the
// label's median or the task has run RampBound. While a task of the label
// is on its floor, another task of the label starts only if the learned
// figure fits in the CPUs available ("measuring launch"), whatever its
// run: a job of varied 1.5-4 CPU tasks held to one ramping task at a time
// ran 1.3 tasks at once on 18 CPUs, against 7 in v0.5.2 (second review).
// Other jobs are not held. Admission still needs only one token to start
// a task, so an empty pool always starts one.

// RampBound is the longest a task is charged its learned floor.
const RampBound = 30 * time.Second

// rampReached is the share of the label's median a reading must reach to
// end a floor. The median, not the p90: most tasks average below the p90.
const rampReached = 0.8

// charged is what a rate of x costs: at least its floor while it ramps.
func (x *Task) charged(rate float64) float64 { return max(rate, x.floor) }

// release ends x's floor.
func (x *Task) release() {
	if x.floor > 0 {
		x.floor = 0
		x.Job.label.ramping--
	}
}

// MaxCPURate bounds a learned average, in CPUs.
const MaxCPURate = 1 << 16

// cpuWindow is a label's recent tasks' average CPUs, oldest at next once
// full.
type cpuWindow struct {
	ring []float64
	next int
	p90s float64 // cached p90 and median of the window, while n90 is its size
	p50s float64
	n90  int // zero after an add
}

func (w *cpuWindow) add(v float64) {
	w.n90 = 0
	if len(w.ring) < peakWindow {
		w.ring = append(w.ring, v)
	} else {
		w.ring[w.next] = v
		w.next = (w.next + 1) % peakWindow
	}
}

// list is the window, oldest first.
func (w *cpuWindow) list() []float64 {
	return append(slices.Clone(w.ring[w.next:]), w.ring[:w.next]...)
}

// p90 is the window's p90 (nearest rank) and its size, cached until the
// next add: status asks once per run.
func (w *cpuWindow) p90() (float64, int) {
	if len(w.ring) == 0 {
		return 0, 0
	}
	if w.n90 != len(w.ring) {
		sorted := slices.Sorted(slices.Values(w.ring))
		n := len(sorted)
		w.p90s, w.p50s, w.n90 = sorted[(9*n+9)/10-1], sorted[(n+1)/2-1], n
	}
	return w.p90s, w.n90
}

// median is the window's median (nearest rank), or zero.
func (w *cpuWindow) median() float64 {
	w.p90()
	return w.p50s
}

// LearnedCPU is the p90 of the average CPUs of the label's recent clean
// tasks, and how many there are. It is the label's start charge once
// there are minSamples.
func (j *Job) LearnedCPU() (float64, int) {
	if j.label == nil {
		return 0, 0
	}
	return j.label.cpus.p90()
}

// sideBudget is the CPUs a task of j may be charged: the budget, or its
// side's share of a partitioned solo.
func (p *Pool) sideBudget(j *Job) int {
	if p.Reserved() == nil {
		return p.Budget
	}
	if j == p.solo {
		return p.ReservedBudget()
	}
	return p.Budget - p.ReservedBudget()
}

// rampHold holds a start of j while a task of its label is on its floor
// and j's learned CPUs do not fit in what is available now: Rig's 14-CPU
// builds start one at a time on 18 CPUs, while small tasks fill the host.
func (p *Pool) rampHold(j *Job) bool {
	if j.label == nil || j.label.ramping == 0 {
		return false
	}
	available := p.Available()
	if p.Reserved() != nil && j != p.solo {
		available = p.OthersAvailable()
	}
	return available < j.StartCharge(p.sideBudget(j))
}

// StartCharge is what one unmeasured task of this job costs: one CPU, or
// once its label has minSamples clean tasks their p90 average CPUs, at
// least one and at most budget.
func (j *Job) StartCharge(budget int) float64 {
	c, n := j.LearnedCPU()
	if n < minSamples || c <= 1 {
		return 1
	}
	return min(c, float64(max(1, budget)))
}

// Saw raises a task's peak by one reading. A reading past the hard limit
// is a task being stopped for it, so it counts at the limit.
func (t *Task) Saw(bytes uint64) {
	if limit := t.Job.MemoryCap; limit > 0 {
		bytes = min(bytes, limit)
	}
	t.Peak = max(t.Peak, bytes)
}

// profile returns the label's window, creating it. Beyond maxProfiles it
// evicts the least recently used window that no outstanding run learns
// into: evicting one in use would leave that run teaching an orphan that is
// never saved, while new runs of its label start over. If every window is
// in use, the map grows until runs end.
func (p *Pool) profile(label string) *profile {
	if w := p.profiles[label]; w != nil {
		return w
	}
	if p.profiles == nil {
		p.profiles = make(map[string]*profile)
	}
	if len(p.profiles) >= maxProfiles {
		inUse := make(map[*profile]bool, len(p.Jobs))
		for _, j := range p.Jobs {
			inUse[j.label] = true
		}
		var oldest string
		for name, w := range p.profiles {
			if !inUse[w] && (oldest == "" || w.used < p.profiles[oldest].used) {
				oldest = name
			}
		}
		if oldest != "" {
			delete(p.profiles, oldest)
		}
	}
	w := &profile{used: p.seq}
	p.profiles[label] = w
	return w
}

// learn records an exited task's peak: always in its run's own history,
// and for its label only after a clean exit (code 0, run not cancelled)
// with a peak measured over the task's whole life. A clean exit that ran
// at least a sample period, all of it in this pool, also teaches the label
// its average CPUs, cpu over wall: a shorter task's figure is noise, and
// is never charged past its first reading anyway.
func (p *Pool) learn(x *Task, code int, cpu, wall time.Duration) {
	j := x.Job
	if x.Peak != 0 {
		j.peaks.add(x.Peak)
	}
	if code != 0 || j.Cancelled {
		return
	}
	taught := false
	if x.Peak != 0 && !x.partial {
		j.label.add(sample{x.Peak, j.MemoryCap, j.MemoryNeed})
		taught = true
	}
	if wall >= p.Period && wall > 0 && !x.handed {
		rate := min(cpu.Seconds()/wall.Seconds(), MaxCPURate)
		j.label.cpus.add(math.Round(rate*1000) / 1000)
		taught = true
	}
	if wall > 0 && !x.handed {
		j.label.walls.add(math.Round(wall.Seconds()*1000) / 1000)
		taught = true
	}
	if taught {
		p.seq++
		j.label.used = p.seq
		p.changed = true
	}
}

// Learned is the p90 of every peak the label kept, and how many there are.
func (p *Pool) Learned(label string) (uint64, int) {
	w := p.profiles[label]
	if w == nil || len(w.ring) == 0 {
		return 0, 0
	}
	all := make([]uint64, len(w.ring))
	for i, s := range w.ring {
		all[i] = s.peak
	}
	slices.Sort(all)
	return all[(9*len(all)+9)/10-1], len(all)
}

// Learned is the p90 of the peaks this run learns from, those taken under
// a hard limit at least as large as its own by runs that declared at least
// its need, and how many there are.
func (j *Job) Learned() (uint64, int) { return j.label.under(j.learnKey()) }

func (j *Job) learnKey() learnKey { return learnKey{j.MemoryCap, j.MemoryNeed} }

// NeedSource is the memory one task of this job needs and where that comes
// from: "pinned" (--memory-need N!), "learned" (the label's p90 under
// this run's hard limit, see Learned),
// "declared" (--memory-need), or "cap" (--memory-max). A job with neither
// option has no need and is never held for memory.
func (j *Job) NeedSource() (uint64, string) {
	switch learned := j.label.need(j.learnKey()); {
	case j.MemoryNeed == 0 && j.MemoryCap == 0:
		return 0, ""
	case j.MemoryPinned && j.MemoryNeed > 0:
		return j.MemoryNeed, "pinned"
	case learned > 0 && (j.MemoryCap == 0 || learned < j.MemoryCap):
		return learned, "learned"
	case learned == 0 && j.MemoryNeed > 0:
		return j.MemoryNeed, "declared"
	}
	return j.MemoryCap, "cap"
}

// Need is the most memory one task of this job is expected to use; zero
// means it is never held for memory.
func (j *Job) Need() uint64 {
	need, _ := j.NeedSource()
	return need
}

// MemoryPeaks are the largest peak of any of the job's tasks and the p90
// of its recent tasks' peaks, or zeros before any task was measured.
func (j *Job) MemoryPeaks() (peak, p90 uint64) { return j.peaks.top, j.peaks.p90 }
