package pool

import "slices"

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
}

func (w *peaks) add(v uint64) {
	if len(w.ring) < peakWindow {
		w.ring = append(w.ring, v)
	} else {
		w.ring[w.next] = v
		w.next = (w.next + 1) % peakWindow
	}
	w.top = max(w.top, v)
	sorted := slices.Sorted(slices.Values(w.ring))
	w.p90 = sorted[(9*len(sorted)+9)/10-1] // nearest rank
}

// list is the window, oldest first.
func (w *peaks) list() []uint64 {
	return append(slices.Clone(w.ring[w.next:]), w.ring[:w.next]...)
}

// sample is one task's peak and the hard limit it ran under, zero for none.
type sample struct{ peak, cap uint64 }

// profile is a label's window of recent peaks that a run may learn from.
type profile struct {
	ring  []sample // oldest at next once full
	next  int
	used  uint64                  // the pool's update sequence at the last add
	cache map[uint64]learnedPeaks // by a run's hard limit, cleared on add
}

type learnedPeaks struct {
	p90 uint64
	n   int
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

// under is the p90 of the peaks a run with hard limit limit may learn
// from, and how many there are.
func (w *profile) under(limit uint64) (uint64, int) {
	if w == nil {
		return 0, 0
	}
	if v, ok := w.cache[limit]; ok {
		return v.p90, v.n
	}
	var use []uint64
	for _, s := range w.ring {
		if covers(s.cap, limit) {
			use = append(use, s.peak)
		}
	}
	var v learnedPeaks
	if v.n = len(use); v.n > 0 {
		slices.Sort(use)
		v.p90 = use[(9*v.n+9)/10-1] // nearest rank
	}
	if w.cache == nil {
		w.cache = make(map[uint64]learnedPeaks)
	}
	w.cache[limit] = v
	return v.p90, v.n
}

// need is the learned need for a run with hard limit limit, or zero before
// minSamples peaks it may learn from.
func (w *profile) need(limit uint64) uint64 {
	p90, n := w.under(limit)
	if n < minSamples {
		return 0
	}
	return roundNeed(p90)
}

func roundNeed(p90 uint64) uint64 {
	n := p90 + p90/4
	return max(needStep, (n+needStep-1)/needStep*needStep)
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
// with a peak measured over the task's whole life.
func (p *Pool) learn(x *Task, code int) {
	if x.Peak == 0 {
		return // never measured
	}
	j := x.Job
	j.peaks.add(x.Peak)
	if code != 0 || j.Cancelled || x.partial {
		return
	}
	p.seq++
	j.label.used = p.seq
	j.label.add(sample{x.Peak, j.MemoryCap})
	p.changed = true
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
// a hard limit at least as large as its own, and how many there are.
func (j *Job) Learned() (uint64, int) { return j.label.under(j.MemoryCap) }

// NeedSource is the memory one task of this job needs and where that comes
// from: "pinned" (--memory-need N!), "learned" (the label's p90 under
// this run's hard limit, see Learned),
// "declared" (--memory-need), or "cap" (--memory-max). A job with neither
// option has no need and is never held for memory.
func (j *Job) NeedSource() (uint64, string) {
	switch learned := j.label.need(j.MemoryCap); {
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
