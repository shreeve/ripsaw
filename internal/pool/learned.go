package pool

import "slices"

// Learned memory needs. Each task's peak, the largest reading over its
// life, joins a window of recent peaks for its label. Once a label has
// minSamples peaks, a task of a job that asks for memory admission needs
// the label's p90 peak × 1.25, rounded up to 64 MiB. That replaces a
// declared --memory-need, which is only a starting point unless pinned,
// and stays within --memory-max. A task that grows past its reservation is
// fine: its hard limit and the memory pressure guard still apply.
//
// A p90 over a window, not the largest use ever seen, so that one outlier
// cannot inflate every later task, and a workload that changes is relearned.

const (
	peakWindow  = 200      // recent peaks kept per label
	minSamples  = 5        // peaks before a label's need is learned
	needStep    = 64 << 20 // learned needs are whole multiples of this
	maxProfiles = 1024     // labels remembered; the least recently used go first
)

// peaks is a window of recent task peaks, in bytes.
type peaks struct {
	ring []uint64 // oldest at next once full
	next int
	p90  uint64
	top  uint64 // the largest peak ever added
	used uint64 // the pool's update sequence at the last add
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

// need is the learned need, or zero before minSamples peaks.
func (w *peaks) need() uint64 {
	if w == nil || len(w.ring) < minSamples {
		return 0
	}
	n := w.p90 + w.p90/4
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

// profile returns the label's window, creating it, and evicting the least
// recently used one beyond maxProfiles.
func (p *Pool) profile(label string) *peaks {
	if w := p.profiles[label]; w != nil {
		return w
	}
	if p.profiles == nil {
		p.profiles = make(map[string]*peaks)
	}
	if len(p.profiles) >= maxProfiles {
		var oldest string
		for name, w := range p.profiles {
			if oldest == "" || w.used < p.profiles[oldest].used {
				oldest = name
			}
		}
		delete(p.profiles, oldest)
	}
	w := &peaks{used: p.seq}
	p.profiles[label] = w
	return w
}

// learn records an exited task's peak for its job and label.
func (p *Pool) learn(x *Task) {
	if x.Peak == 0 {
		return // never measured
	}
	j := x.Job
	j.peaks.add(x.Peak)
	p.seq++
	j.label.used = p.seq
	j.label.add(x.Peak)
	p.changed = true
}

// Learned is the label's p90 peak and how many peaks it comes from.
func (p *Pool) Learned(label string) (uint64, int) {
	if w := p.profiles[label]; w != nil {
		return w.p90, len(w.ring)
	}
	return 0, 0
}

// NeedSource is the memory one task of this job needs and where that comes
// from: "pinned" (--memory-need N!), "learned" (the label's p90),
// "declared" (--memory-need), or "cap" (--memory-max). A job with neither
// option has no need and is never held for memory.
func (j *Job) NeedSource() (uint64, string) {
	switch learned := j.label.need(); {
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
