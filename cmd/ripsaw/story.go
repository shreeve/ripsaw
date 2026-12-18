package main

import (
	"math"
	"time"

	"github.com/shreeve/ripsaw/internal/pool"
)

// One job's story for status and watch: its limits, sums over finished
// attempts, and an ETA. Counts are published even at zero so a reader can
// tell a new server's zero from an old server's missing field.
type jobStory struct {
	Max            int    `json:"max,omitempty"`
	TimeoutMS      int64  `json:"timeout_ms,omitempty"`
	Retries        int    `json:"retries,omitempty"` // tries after the first, as submitted
	Retried        int    `json:"retried"`
	FinishedN      int    `json:"finished_n"`       // exited attempts, retried failures included
	FinishedWallMS int64  `json:"finished_wall_ms"` // their summed wall time
	FinishedCPUMS  int64  `json:"finished_cpu_ms"`  // their summed CPU time
	FastExits      int    `json:"fast_exits"`       // exit 0 in under a second
	Asleep         int    `json:"asleep"`           // live tasks with two quiet readings
	OldestStartMS  int64  `json:"oldest_start_ms,omitempty"`
	ETALoMS        *int64 `json:"eta_lo_ms,omitempty"`
	ETAHiMS        *int64 `json:"eta_hi_ms,omitempty"`
	ETAReason      string `json:"eta_reason,omitempty"`
}

// A task that failed for good: its input index, last exit code and, when
// the pool knows it, why: "memory limit", "pool out of memory", "host out
// of memory", "timeout" or a cgroup cleanup failure.
type failure struct {
	Index int    `json:"index"`
	Code  int    `json:"code"`
	Error string `json:"error,omitempty"`
}

const keptFailures = 5

// Keep only the latest few, in a fresh array so a published story never changes.
func (b *batch) fail(index, code int, why string) {
	n := min(len(b.failures), keptFailures-1)
	b.failures = append(append(make([]failure, 0, keptFailures), b.failures[len(b.failures)-n:]...), failure{index, code, why})
}

const (
	etaMinFinished = 5
	starvedAfter   = 2 * time.Minute
	fastExit       = time.Second
	// A task that mostly sleeps still holds a live place. Without a floor
	// its fair concurrency would be unbounded.
	minTaskCPU = 0.05
)

// Exited attempts of one job. Fast exits stay in the sums: an ETA needs the
// true mean, and a quick task is still a task.
type finishedSums struct {
	n, fast    int
	wall, cpu  time.Duration
	belowSince time.Time // running below half its fair concurrency since
}

func (f *finishedSums) add(wall, cpu time.Duration, code int) {
	f.n++
	f.wall += wall
	f.cpu += cpu
	if code == 0 && wall < fastExit {
		f.fast++
	}
}

// Mean wall seconds per attempt and CPUs per running attempt.
func (f *finishedSums) mean() float64 { return max(f.wall.Seconds()/float64(f.n), 0.001) }
func (f *finishedSums) each() float64 { return f.cpu.Seconds() / max(f.wall.Seconds(), 0.001) }

type liveJob struct {
	n, asleep int
	oldest    time.Time
	age       time.Duration
}

// Built once per snapshot so a story costs O(1) per job.
type storyBook struct {
	now     time.Time
	live    map[*pool.Job]*liveJob
	jobs    map[string]int // outstanding jobs per project
	weights int            // sum of weights over projects with outstanding jobs
	cpus    float64        // what Ripsaw could use now: its charge plus what is available
}

func (s *server) storyBook(now time.Time) *storyBook {
	p := s.pool
	b := &storyBook{now: now, live: make(map[*pool.Job]*liveJob), jobs: make(map[string]int), cpus: float64(p.Budget)}
	if idle, ok := p.HostIdle(); ok {
		b.cpus = min(b.cpus, float64(p.Budget)-p.Free()+idle)
	}
	for _, j := range p.Jobs {
		if b.jobs[j.Project]++; b.jobs[j.Project] == 1 {
			b.weights += max(1, j.Weight)
		}
	}
	for t := range p.Live {
		l := b.live[t.Job]
		if l == nil {
			l = &liveJob{oldest: t.Started}
			b.live[t.Job] = l
		}
		l.n++
		if t.Asleep() {
			l.asleep++
		}
		if t.Started.Before(l.oldest) {
			l.oldest = t.Started
		}
		l.age += now.Sub(t.Started)
	}
	return b
}

// Fair concurrency: how many tasks this job would run at its weighted share
// of the CPUs and live places, given its CPU per task and its own limits.
// Projects split by weight. Jobs within a project split evenly.
func (b *storyBook) fair(p *pool.Pool, j *pool.Job, each float64) float64 {
	if b.weights == 0 || b.jobs[j.Project] == 0 {
		return 1
	}
	share := float64(max(1, j.Weight)) / float64(b.weights) / float64(b.jobs[j.Project])
	c := min(b.cpus*share/max(each, minTaskCPU), float64(p.MaxLive)*share, float64(j.Running+j.Waiting()))
	if j.Max > 0 {
		c = min(c, float64(j.Max))
	}
	if l := p.LabelLimit(j.Label); l > 0 {
		c = min(c, float64(l))
	}
	return max(c, 1)
}

// trackShares runs on each tick, so "starved" means a sustained shortfall
// rather than whatever the moment of a status request shows.
func (s *server) trackShares(now time.Time) {
	if len(s.jobs) == 0 {
		return
	}
	book := s.storyBook(now)
	for j, b := range s.jobs {
		f := &b.sums
		if f.n < etaMinFinished || j.Waiting() == 0 || float64(j.Running) >= book.fair(s.pool, j, f.each())/2 {
			f.belowSince = time.Time{}
		} else if f.belowSince.IsZero() {
			f.belowSince = now
		}
	}
}

// ETA = waiting ÷ rate + tail. The rate is concurrency ÷ mean duration.
// Observed concurrency (running now) and fair concurrency bound it; the
// faster gives eta_lo, the slower eta_hi. The tail is what the running
// tasks still need on average: mean duration less their mean age.
func (s *server) story(j *pool.Job, held string, book *storyBook) jobStory {
	v := jobStory{Max: j.Max, Retries: j.Retries, Retried: j.Retried}
	b := s.jobs[j]
	if b == nil {
		return v
	}
	f := &b.sums
	if b.client != nil {
		v.TimeoutMS = b.client.Timeout.Milliseconds()
	}
	v.FinishedN, v.FinishedWallMS, v.FinishedCPUMS, v.FastExits = f.n, f.wall.Milliseconds(), f.cpu.Milliseconds(), f.fast
	l := book.live[j]
	if l != nil {
		v.Asleep, v.OldestStartMS = l.asleep, l.oldest.UnixMilli()
	}
	waiting := j.Waiting()
	switch {
	case j.Running == 0 && waiting > 0 && held != "":
		v.ETAReason = "waiting_for_cpu"
		return v
	case f.n < etaMinFinished:
		v.ETAReason = "too_few"
		return v
	}
	d := f.mean()
	fair, now := book.fair(s.pool, j, f.each()), float64(max(j.Running, 1))
	tail := 0.0
	if l != nil {
		tail = max(0, d-l.age.Seconds()/float64(l.n))
	}
	lo, hi := float64(waiting)*d/max(now, fair)+tail, float64(waiting)*d/min(now, fair)+tail
	v.ETALoMS, v.ETAHiMS = millis(lo), millis(hi)
	v.ETAReason = "ok"
	if !f.belowSince.IsZero() && book.now.Sub(f.belowSince) > starvedAfter {
		v.ETAReason = "starved"
	}
	return v
}

func millis(seconds float64) *int64 {
	ms := int64(math.Round(min(seconds, 1e12) * 1000))
	return &ms
}

// Sums for a label header. Limits and ETAs belong to single jobs.
func (v *jobStory) sum(o jobStory) {
	v.Retried += o.Retried
	v.FinishedN += o.FinishedN
	v.FinishedWallMS += o.FinishedWallMS
	v.FinishedCPUMS += o.FinishedCPUMS
	v.FastExits += o.FastExits
	v.Asleep += o.Asleep
	if o.OldestStartMS != 0 && (v.OldestStartMS == 0 || o.OldestStartMS < v.OldestStartMS) {
		v.OldestStartMS = o.OldestStartMS
	}
}
