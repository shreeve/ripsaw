package pool

import (
	"math"
	"slices"
	"time"
)

// Pooled reservations. A task's learned need is near the most it may use
// (p90 × 1.25), so reserving that for each of forty tasks sets aside far
// more than the forty use together, even when all are at their peak at
// once. So once a run has poolSamples peaks to learn from, its tasks are
// reserved for as a group: each task's expected growth, plus one allowance
// for the whole host. It never relies on tasks peaking at different times:
// Emdb's model tasks climb for minutes and end together.
//
// A task's expected peak is the mean of the learned peaks at least as large
// as its own so far, so a task that grows past the usual size is expected
// to be one of the large ones. The allowance is poolSigmas standard
// deviations of the sum, with a correlation of poolCorrelation between
// tasks: the inputs of one batch tend to be large together. The newest
// poolRecent peaks are also judged alone, and the larger expectation
// counts, so a job whose tasks are growing is not judged by its past.
// poolSamples is well above the 20 that a replay of real peaks found too
// few: a job's first 20 tasks were light and the rest nearly twice as large.
//
// The total is never more than the needs themselves would set aside, so
// admission is never stricter than without pooling. Pinned, declared and
// cap needs, and a task past every peak on record, reserve their whole gap.
// While the memory pressure guard holds, and for poolRest after, nothing is
// pooled.
const (
	poolSamples     = 50 // peaks before a run's tasks are pooled
	poolRecent      = 20 // newest peaks also judged alone
	poolSigmas      = 3
	poolCorrelation = 0.1
	poolMinSpread   = 0.1 // least standard deviation, as a share of the mean
	poolRest        = 10 * time.Minute
)

// spread is a sorted window of peaks with suffix sums, so the mean and
// variance of the peaks at or above any size take one binary search.
type spread struct {
	sorted []uint64
	sum    []float64 // sum[i] is the sum of sorted[i:], in GiB
	square []float64
}

func newSpread(v []uint64) spread {
	s := spread{slices.Sorted(slices.Values(v)), make([]float64, len(v)+1), make([]float64, len(v)+1)}
	for i := len(v) - 1; i >= 0; i-- {
		x := float64(s.sorted[i]) / (1 << 30)
		s.sum[i], s.square[i] = s.sum[i+1]+x, s.square[i+1]+x*x
	}
	return s
}

// above is the mean and standard deviation, in bytes, of the peaks at
// least as large as peak. It is false when there are none.
func (s spread) above(peak uint64) (mean, sd float64, ok bool) {
	i, _ := slices.BinarySearch(s.sorted, peak)
	n := float64(len(s.sorted) - i)
	if n == 0 {
		return 0, 0, false
	}
	mean = s.sum[i] / n
	sd = math.Sqrt(max(0, s.square[i]/n-mean*mean))
	return mean * (1 << 30), max(sd, poolMinSpread*mean) * (1 << 30), true
}

// expect is the peak a task of a run learning by k is expected to reach,
// given its peak so far, and the standard deviation of that. It is false
// before poolSamples peaks, or past every peak on record.
func (w *profile) expect(k learnKey, peak uint64) (mean, sd float64, ok bool) {
	if w == nil {
		return 0, 0, false
	}
	w.under(k) // fills the cache
	v := w.cache[k]
	if v.n < poolSamples {
		return 0, 0, false
	}
	mean, sd, ok = v.all.above(peak)
	if m, s, recent := v.recent.above(peak); recent && m > mean {
		mean, sd = m, s
	}
	return mean, sd, ok
}

// reservation adds up what tasks may still grow into.
type reservation struct {
	full     uint64 // every task's need less its use
	fixed    uint64 // the part of it that is not pooled
	mean     float64
	variance float64
	sd       float64 // sum of the standard deviations
}

// add counts one task of j that uses memory now and has reached peak.
func (r *reservation) add(j *Job, memory, peak uint64, pooled bool) {
	need, source := j.NeedSource()
	if need <= memory {
		return
	}
	gap := need - memory
	r.full += gap
	if pooled && source == "learned" {
		if mean, sd, ok := j.label.expect(j.learnKey(), max(memory, peak)); ok {
			r.mean += max(0, mean-float64(memory))
			r.variance += sd * sd
			r.sd += sd
			return
		}
	}
	r.fixed += gap
}

func (r reservation) total() uint64 {
	allowance := poolSigmas * math.Sqrt((1-poolCorrelation)*r.variance+poolCorrelation*r.sd*r.sd)
	return min(r.full, r.fixed+uint64(math.Ceil(r.mean+allowance)))
}

// pooling is false while memory pressure holds starts, and for a while
// after: the host has just shown that the estimates were too low.
func (p *Pool) pooling() bool { return !p.guarded && !p.lastSample.Before(p.poolAfter) }

// reserved is what running tasks may still grow into. Tasks that passed
// the front of the memory queue are left out unless passers is set.
func (p *Pool) reserved(passers bool) reservation {
	var r reservation
	pooled := p.pooling()
	for t := range p.Live {
		if passers || !t.passed {
			r.add(t.Job, t.Memory, t.Peak, pooled)
		}
	}
	return r
}

// fitsBeside means one more task of j fits in free memory beside r.
func (p *Pool) fitsBeside(r reservation, j *Job, free uint64) bool {
	r.add(j, 0, 0, p.pooling())
	return free >= r.total()+MemoryMargin
}

// Passing the memory queue. Runs with a need wait behind the first one held
// for memory, so that a stream of small tasks cannot starve a large one.
// That also held 25 MiB unit tests, which take seconds, behind a build that
// had to wait minutes for memory whatever they did.
//
// So a run may pass if its need fits now, its tasks are quick (their p90
// run time is at most passWall), and the front run could not start even
// with every task that passed gone. As soon as only passers stand in its
// way, no more pass, and the front waits only for those to exit. A passer
// that turns out slow therefore stops the passing by itself.
const passWall = 30 * time.Second

// quick means the job's recent clean tasks nearly all ended within passWall.
func (j *Job) quick() bool {
	if j.label == nil {
		return false
	}
	wall, n := j.label.walls.p90()
	return n >= minSamples && wall <= passWall.Seconds()
}

// mayPass means j may start ahead of first, the front of the memory queue.
func (p *Pool) mayPass(j, first *Job) bool {
	if !j.quick() {
		return false
	}
	free := p.free
	for t := range p.Live {
		if t.passed {
			free += t.Memory
		}
	}
	return !p.fitsBeside(p.reserved(false), first, free)
}
