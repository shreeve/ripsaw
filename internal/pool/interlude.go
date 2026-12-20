package pool

import "time"

// Solo interludes. On pup on 2026-12-19, back-to-back host-wide solos left
// the host about 99% idle for most of a day: between two solos each waiting
// job got one start. So when a host-wide solo that ran releases the pool
// while ordinary work waits, an interlude opens. Ordinary jobs run as usual
// and no solo may take the barrier until it ends, after
//
//	max(MinInterlude, run × gap / (1 − gap))
//
// where run is the solo's time from its first start to its release and gap
// is set --solo-gap. Ordinary work thus gets at least that share of the
// time. It opens, and lasts, only while an ordinary run could start now or
// is held only until running tasks are read or exit: a run held by its own
// limit (--max, --max-job), memory or disk space, or --after cannot use the
// time, so holding the solo for it would idle the host (v0.5.0 review: a
// solo held for an hour on an empty pool behind a run waiting for disk
// space, the v0.4.11 freeze again). The one start owed to each run waiting
// at the release still holds afterwards (turns). A partitioned solo left
// other CPUs to everyone else, so it opens none.

// Interlude is the hold reason of the next solo while an interlude lasts.
const Interlude = "interlude"

// MinInterlude is the shortest interlude, after a short solo.
const MinInterlude = 30 * time.Second

// DefaultSoloGap is the share of time, in percent, left to ordinary work
// between solos.
const DefaultSoloGap = 25

// MaxSoloGap keeps solos possible: at 90% each still gets a tenth.
const MaxSoloGap = 90

type interlude struct {
	pending bool      // a solo released; the next dispatch knows the time
	began   time.Time // that solo's first start, zero if unknown
	ends    time.Time // when the interlude ends, zero for none
}

// open is whether an interlude holds the next solo.
func (g *interlude) open() bool { return g.pending || !g.ends.IsZero() }

// release opens an interlude after solo j, if it ran on the whole host and
// ordinary work waits. The pool has no clock: the next dispatch sets the end.
func (p *Pool) release(j *Job) {
	if j.next > 0 && len(j.Reserve) == 0 && p.soloGap > 0 && p.ordinaryCanStart() {
		p.gap = interlude{pending: true, began: j.began}
	}
}

// ordinaryCanStart means an ordinary run waits that could use the time: it
// could start now, or is held only by the pool's CPU or live limit or by
// readings of its running tasks, which clear as they run or exit.
func (p *Pool) ordinaryCanStart() bool {
	for _, j := range p.Jobs {
		if !j.Solo && j.Waiting() > 0 && passing(p.JobBlocked(j)) {
			return true
		}
	}
	return false
}

// passing holds clear with no change to a run's own limits or needs.
func passing(why string) bool {
	switch why {
	case "", "cpu", "live limit", "measuring launch", "incomplete CPU reading", DiskWait,
		"memory pressure", "memory warning", "memory reading unavailable":
		return true
	}
	return false
}

// advanceInterlude runs before each dispatch.
func (p *Pool) advanceInterlude(now time.Time) {
	g := &p.gap
	if g.pending {
		*g = interlude{ends: p.InterludeEnds(now)}
	}
	if !g.ends.IsZero() && (!now.Before(g.ends) || !p.ordinaryCanStart()) {
		g.ends = time.Time{}
	}
}

// InterludeEnds is when the interlude ends, or zero without one.
func (p *Pool) InterludeEnds(now time.Time) time.Time {
	g := p.gap
	if !g.pending {
		return g.ends
	}
	var run time.Duration
	if !g.began.IsZero() {
		run = max(0, now.Sub(g.began))
	}
	return now.Add(max(MinInterlude, run*time.Duration(p.soloGap)/time.Duration(100-p.soloGap)))
}

// SetSoloGap changes the share of time left to ordinary work between solos
// (set --solo-gap), in percent. Zero disables interludes and ends one.
func (p *Pool) SetSoloGap(pct int) {
	p.soloGap = pct
	p.changed = true
	if pct == 0 {
		p.gap = interlude{}
	}
}

// SoloGap is the share of time left to ordinary work between solos.
func (p *Pool) SoloGap() int { return p.soloGap }
