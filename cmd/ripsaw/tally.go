package main

import (
	"math"
	"time"
)

// A finished run leaves its job's row, so a job submitted as many small runs
// could never show how far along it is. The pool keeps each job's outcomes
// through a pause with nothing running or waiting, then counts afresh: a
// long pause for a job of known size that is going well. Otherwise the next
// run is more likely a new attempt, which must not start at the old count.
const (
	tallyIdle  = 10 * time.Minute
	tallyShort = time.Minute
)

// tally is one job's outcomes across the runs that have ended, and the size
// of the whole job when run --job-total gave one.
type tally struct {
	Total     int   `json:"total,omitempty"`
	Done      int   `json:"done"`
	Failed    int   `json:"failed"`
	Withdrawn int   `json:"withdrawn"`
	StartMS   int64 `json:"first_start_ms,omitempty"`

	runs int       // outstanding
	idle time.Time // when the last one ended
	over bool      // that one was cancelled, so the job was stopped
}

func (t *tally) add(done, failed, withdrawn int) {
	t.Done, t.Failed, t.Withdrawn = clampAdd(t.Done, done), clampAdd(t.Failed, failed), clampAdd(t.Withdrawn, withdrawn)
}

func (t *tally) ended() int { return clampAdd(clampAdd(t.Done, t.Failed), t.Withdrawn) }

func clampAdd(a, b int) int {
	if b > math.MaxInt-a {
		return math.MaxInt
	}
	return a + b
}

// expired says a job with no runs is over.
func (t *tally) expired(now time.Time) bool {
	keep := tallyShort
	if t.Total > 0 && t.Failed == 0 && t.Withdrawn == 0 {
		keep = tallyIdle
	}
	return t.runs == 0 && (t.over || now.Sub(t.idle) >= keep || t.Total > 0 && t.ended() >= t.Total)
}

// stale says a run arriving now starts a new job of the same name: the last
// one is over, or this one has another total.
func (t *tally) stale(total int, now time.Time) bool {
	return t.expired(now) || t.runs == 0 && total > 0 && t.Total > 0 && total != t.Total
}

type tallies struct {
	jobs  map[string]*tally
	swept time.Time
}

// submitted counts a run in. The latest total given holds for the job.
func (ts *tallies) submitted(job string, total int, now time.Time) {
	if ts.jobs == nil {
		ts.jobs = make(map[string]*tally)
	}
	if now.Sub(ts.swept) >= time.Minute {
		ts.swept = now
		for name, t := range ts.jobs {
			if t.expired(now) {
				delete(ts.jobs, name)
			}
		}
	}
	t := ts.jobs[job]
	if t == nil || t.stale(total, now) {
		t = &tally{}
		ts.jobs[job] = t
	}
	t.runs++
	if total > 0 {
		t.Total = total
	}
}

func (ts *tallies) started(job string, now time.Time) {
	if t := ts.jobs[job]; t != nil && t.StartMS == 0 {
		t.StartMS = now.UnixMilli()
	}
}

func (ts *tallies) ended(job string, done, failed, withdrawn int, cancelled bool, now time.Time) {
	t := ts.jobs[job]
	if t == nil {
		return
	}
	t.add(done, failed, withdrawn)
	if t.runs--; t.runs <= 0 {
		t.runs, t.idle, t.over = 0, now, cancelled
	}
}

// view is the job's tally with its outstanding runs' outcomes added, or nil
// when it would say no more than the group's own progress does.
func (ts *tallies) view(job string, p *watchProgress) *tally {
	t := ts.jobs[job]
	if t == nil || p == nil || t.Total == 0 && t.ended() == 0 {
		return nil
	}
	v := *t
	v.add(p.Done, p.Failed, p.Withdrawn)
	return &v
}

// savedTally is a tally as an update hands it over. The runs outstanding are
// counted again from the queue.
type savedTally struct {
	tally
	IdleMS int64 `json:"idle_ms,omitempty"`
	Over   bool  `json:"over,omitempty"`
}

func (ts *tallies) save() map[string]savedTally {
	out := make(map[string]savedTally, len(ts.jobs))
	for job, t := range ts.jobs {
		v := savedTally{tally: *t, Over: t.over}
		if t.runs == 0 {
			v.IdleMS = t.idle.UnixMilli()
		}
		out[job] = v
	}
	return out
}

func (ts *tallies) restore(saved map[string]savedTally, outstanding []string, now time.Time) {
	ts.jobs, ts.swept = make(map[string]*tally, len(saved)), now
	for job, v := range saved {
		t := v.tally
		t.runs, t.idle, t.over = 0, now, v.Over
		if v.IdleMS > 0 {
			t.idle = time.UnixMilli(v.IdleMS)
		}
		ts.jobs[job] = &t
	}
	for _, job := range outstanding {
		t := ts.jobs[job]
		if t == nil { // an older pool kept no tally
			t = &tally{}
			ts.jobs[job] = t
		}
		t.runs++
	}
}
