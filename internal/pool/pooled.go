package pool

import (
	"math"
	"slices"
	"time"
)

// Pooled reservations. A task's learned need is near the most it may use
// (p90 × 1.25), so reserving that for each of forty tasks sets aside far
// more than the forty use together, even when all are at their peak at
// once. So once a run has poolSamples peaks to learn from, poolOwn of them
// its own, its tasks are reserved for as a group: each task's expected
// growth, plus one allowance for the whole host. It never relies on tasks
// peaking at different times: Emdb's model tasks climb for minutes and end
// together.
//
// A task's expected peak is the mean of the learned peaks at least as large
// as its own so far, so a task that grows past the usual size is expected
// to be one of the large ones. The run's own newest poolOwn peaks are also
// judged alone, and the larger expectation counts: a batch may be mostly of
// the kind that is rare on its job's record, and all its tasks start before
// their growth shows (v0.5.4 review: 132% of the host). The allowance is
// poolSigmas standard deviations of the sum, with a correlation of
// poolCorrelation between tasks: one batch's inputs tend to be large
// together. A replay of real peaks found 20 on record too few: a job's
// first 20 tasks were light and the rest nearly twice as large.
//
// The total is never more than the needs themselves would set aside, so
// admission is never stricter than without pooling. Pinned, declared and
// cap needs, and a task past every peak on record, reserve their whole gap.
// While the memory pressure guard holds, and for poolRest after, nothing is
// pooled.
const (
	poolSamples     = 50 // peaks a run may learn from before it is pooled
	poolOwn         = 20 // peaks of its own before it is pooled
	poolSigmas      = 3
	poolCorrelation = 0.15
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

// ownPeaks are a run's newest poolOwn peaks from clean tasks measured over
// their whole life: a task that failed stopped short of what the work uses.
type ownPeaks struct {
	list []uint64 // oldest first
	spread
}

func (w *ownPeaks) add(v uint64) {
	w.list = append(w.list, v)
	w.list = w.list[max(0, len(w.list)-poolOwn):]
	w.spread = newSpread(w.list)
}

// expect is the peak a task of j is expected to reach, given its peak so
// far, and the standard deviation of that. It is false before the run has
// enough peaks, or past every peak on record.
func (j *Job) expect(peak uint64) (mean, sd float64, ok bool) {
	if j.label == nil || len(j.own.list) < poolOwn {
		return 0, 0, false
	}
	k := j.learnKey()
	j.label.under(k) // fills the cache
	v := j.label.cache[k]
	if v.n < poolSamples {
		return 0, 0, false
	}
	mean, sd, ok = v.all.above(peak)
	if m, s, own := j.own.above(peak); own && m > mean {
		mean, sd, ok = m, s, true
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
		if mean, sd, ok := j.expect(max(memory, peak)); ok {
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

// rest marks memory pressure. Its time comes with the next sample: a
// pressure reading carries none, and an idle pool takes no samples.
func (p *Pool) rest() { p.pressed, p.sums = true, nil }

// tick keeps the time for pooling and passing. Unlike lastSample it is not
// forgotten when the pool empties.
func (p *Pool) tick(now time.Time) {
	p.clock, p.sums = now, nil
	if p.pressed {
		p.poolAfter = now.Add(poolRest)
		p.pressed = p.guarded
	}
}

// pooling is false while memory pressure holds starts, and for a while
// after: the host has just shown that the estimates were too low.
func (p *Pool) pooling() bool { return !p.guarded && !p.pressed && !p.clock.Before(p.poolAfter) }

// sums is what running tasks may still grow into, added up once for every
// run a dispatch looks at. Whatever changes a live task, its need, the free
// reading, the front run or pooling clears it.
type sums struct {
	all   reservation
	clear bool   // the front run could start with every task that passed gone
	spare uint64 // memory for more passers that the front run will not need
}

func (p *Pool) reserved() *sums {
	if p.sums != nil {
		return p.sums
	}
	s := &sums{}
	var others reservation // without the tasks that passed
	free, pooled := p.free+p.passFreed, p.pooling()
	var passers uint64
	for t := range p.Live {
		s.all.add(t.Job, t.Memory, t.Peak, pooled)
		if t.passed {
			passers += max(t.Job.Need(), t.Memory)
			free += t.Memory
		} else {
			others.add(t.Job, t.Memory, t.Peak, pooled)
		}
	}
	if p.firstHeld != nil {
		s.clear = p.fitsBeside(others, p.firstHeld, free)
		room := p.free + p.passFreed + p.needUse()
		if taken := p.firstHeld.Need() + MemoryMargin + passers; room > taken {
			s.spare = room - taken
		}
	}
	p.sums = s
	return s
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
// with every task that passed gone. All that pass must also fit beside the
// front run once the other tasks exit, so a rare slow one cannot hold it
// then.
//
// These tests trust readings that may be late or miss memory, and in
// the v0.5.4 review an exit read as no memory freed let quick tasks refill
// it for good. So passing also comes in windows of passWall. Then none pass
// until all that did have ended and a new reading has judged the front run
// without them. This bounds its wait whatever the readings say, and a
// passer that turns out slow ends the passing until it is gone.
const passWall = 30 * time.Second

// quick means the job's recent clean tasks nearly all ended within passWall.
func (j *Job) quick() bool {
	if j.label == nil {
		return false
	}
	wall, n := j.label.walls.p90()
	return n >= minSamples && wall <= passWall.Seconds()
}

// mayPass means j may start ahead of the front of the memory queue.
func (p *Pool) mayPass(j *Job) bool {
	if !j.quick() || !p.passSince.IsZero() && p.clock.Sub(p.passSince) >= passWall {
		return false
	}
	s := p.reserved()
	return !s.clear && j.Need() <= s.spare
}

// notePass marks x if it starts ahead of the front, and opens the window.
func (p *Pool) notePass(x *Task) {
	if first := p.firstHeld; first == nil || first == x.Job || first.Waiting() == 0 || x.Job.Need() == 0 {
		return
	}
	x.passed = true
	if p.passSince.IsZero() {
		p.passSince = p.clock
	}
}

// endPasses closes the window at a reading taken with no passer left.
func (p *Pool) endPasses() {
	p.passFreed = 0
	for t := range p.Live {
		if t.passed {
			return
		}
	}
	p.passSince = time.Time{}
}
