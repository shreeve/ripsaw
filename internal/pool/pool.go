// Package pool owns the admission policy. All transitions run on one event loop.
// It knows nothing about process IDs, clocks on the host, sockets or files.
package pool

import (
	"math"
	"slices"
	"time"
)

type Spec struct {
	Project string
	Label   string
	Count   int
	Max     int // concurrent attempts in this job, zero means no job limit
	Retries int
	Weight  int
}

type Job struct {
	Spec
	ID                    int
	Running, Done, Failed int
	Cancelled             bool
	next                  int
	retry                 []attempt
	service               float64
	project               *project
	warm                  bool
	pending, wide         int
}

type project struct {
	service float64
	weight  int
	refs    int
}
type attempt struct{ Index, Try int }

type Task struct {
	attempt
	Job      *Job
	Started  time.Time
	CPU      time.Duration // cumulative CPU time of the family
	Rate     float64       // most recent CPU seconds per wall second
	Pending  bool
	Misses   int
	previous float64
	wide     bool
	lastRead time.Time
}

type Pool struct {
	Budget, MaxLive int
	Period          time.Duration
	Jobs            []*Job
	Live            map[*Task]struct{}
	Pressure        bool
	projects        map[string]*project
	nextID          int
	lastSample      time.Time
}

func New(budget, maxLive int, period time.Duration) *Pool {
	return &Pool{Budget: budget, MaxLive: maxLive, Period: period, Live: make(map[*Task]struct{}), projects: make(map[string]*project)}
}

func (p *Pool) Add(s Spec) *Job {
	pr := p.projects[s.Project]
	if pr == nil {
		pr = &project{weight: max(1, s.Weight)}
		p.projects[s.Project] = pr
	} else if pr.refs == 0 {
		// A new batch can change the weight, but cannot erase recent service.
		w := max(1, s.Weight)
		pr.service *= float64(w) / float64(pr.weight)
		pr.weight = w
	}
	pr.refs++
	s.Weight = pr.weight
	p.nextID++
	j := &Job{ID: p.nextID, Spec: s, project: pr}
	p.Jobs = append(p.Jobs, j)
	return j
}

func (j *Job) Waiting() int {
	if j.Cancelled {
		return 0
	}
	return j.Count - j.next + len(j.retry)
}

func (j *Job) Complete() bool { return j.Waiting() == 0 && j.Running == 0 }

// Balance is derived. A new task debits one in both windows. A rising rate
// registers in one read. A drop must last two. Compare the sums so work
// moving between two live tasks is never charged twice. Exit removes a
// task from both windows immediately.
func (p *Pool) Free() float64 {
	var prev, cur float64
	for t := range p.Live {
		prev += t.previous
		cur += t.Rate
	}
	charge := max(prev, cur)
	// A few microseconds of housekeeping cannot tie up the last CPU.
	if charge < 0.01 {
		charge = 0
	}
	return float64(p.Budget) - charge
}

func (p *Pool) Blocked() string {
	switch {
	case len(p.Live) >= p.MaxLive:
		return "live limit"
	case p.Free() < 1:
		return "cpu"
	case p.Pressure && len(p.Live) > 0:
		return "memory pressure"
	}
	return ""
}

func (j *Job) Blocked() string {
	switch {
	case j.Waiting() == 0:
		return ""
	case j.Max > 0 && j.Running >= j.Max:
		return "job limit"
	case j.pending > 0 && (!j.warm || j.wide > 0):
		return "measuring launch"
	}
	return ""
}

// Prefer the project with least recent CPU service per unit of weight.
// Within that project compare jobs. Provisional launches are charged a
// period so a fast fill cannot give all of a wave to the first submission.
func (p *Pool) pick() *Job {
	var best *Job
	for _, j := range p.Jobs {
		if j.Waiting() == 0 || j.Blocked() != "" {
			continue
		}
		if best == nil || j.less(best) {
			best = j
		}
	}
	return best
}

func (j *Job) less(k *Job) bool {
	if j.project != k.project {
		a, b := j.project, k.project
		return a.service*float64(b.weight) < b.service*float64(a.weight)
	}
	return j.service < k.service
}

func (j *Job) account(seconds float64) {
	j.service += seconds
	j.project.service += seconds
}

func (p *Pool) Next(now time.Time) *Task {
	if p.Blocked() != "" {
		return nil
	}
	j := p.pick()
	if j == nil {
		return nil
	}
	var a attempt
	if j.next < j.Count {
		j.next++
		a = attempt{j.next, 1}
	} else {
		a = j.retry[0]
		j.retry = j.retry[1:]
	}
	x := &Task{attempt: a, Job: j, Started: now, lastRead: now, Pending: true, previous: 1, Rate: 1}
	p.Live[x] = struct{}{}
	j.Running++
	j.pending++
	j.account(p.Period.Seconds())
	return x
}

func (p *Pool) reconcile(x *Task, total time.Duration) {
	if x.Pending {
		x.Job.account(-p.Period.Seconds())
		x.Pending = false
		x.Job.pending--
	}
	delta := max(0, total-x.CPU)
	x.Job.account(delta.Seconds())
	x.CPU += delta
}

// Sample takes cumulative family CPU times. A missing read never means zero.
func (p *Pool) Sample(now time.Time, totals map[*Task]time.Duration) {
	if !p.lastSample.IsZero() {
		// Keep a short history for fairness. Pending charges do not decay.
		factor := math.Exp2(-now.Sub(p.lastSample).Seconds() / 2)
		for _, j := range p.Jobs {
			j.service *= factor
		}
		for name, pr := range p.projects {
			pr.service *= factor
			if pr.refs == 0 && pr.service < 1e-6 {
				delete(p.projects, name)
			}
		}
		for t := range p.Live {
			if t.Pending {
				t.Job.account((1 - factor) * p.Period.Seconds())
			}
		}
	}
	p.lastSample = now
	for x := range p.Live {
		total, ok := totals[x]
		if !ok || total < x.CPU {
			x.Misses++
			if x.Misses == 3 {
				// A lost meter must neither manufacture idle time nor hold an
				// old burst forever. Fall back to one token and pace new starts.
				p.reconcile(x, x.CPU)
				x.Rate, x.previous = 1, 1
				if !x.wide {
					x.wide = true
					x.Job.wide++
				}
			}
			continue
		}
		x.Misses = 0
		elapsed := now.Sub(x.lastRead)
		if elapsed < p.Period/2 {
			continue
		}
		x.previous, x.Rate = x.Rate, (total-x.CPU).Seconds()/elapsed.Seconds()
		x.lastRead = now
		p.reconcile(x, total)
		if x.Rate > 1.1 && !x.wide {
			x.wide = true
			x.Job.wide++
		}
		x.Job.warm = true
	}
}

func (p *Pool) Cancel(j *Job) {
	j.Cancelled = true
	j.retry = nil
	if j.Complete() {
		p.remove(j)
	}
}

func (p *Pool) remove(j *Job) {
	i := slices.Index(p.Jobs, j)
	if i < 0 {
		return
	}
	p.Jobs = slices.Delete(p.Jobs, i, i+1)
	j.project.refs--
	// Retain service between submissions while competitors are queued.
	if len(p.Jobs) == 0 {
		clear(p.projects)
		p.lastSample = time.Time{}
	}
}

// Finish is idempotent. Retries go behind fresh work and use a new debit.
func (p *Pool) Finish(x *Task, code int, cpu time.Duration) {
	if _, ok := p.Live[x]; !ok {
		return
	}
	delete(p.Live, x)
	j := x.Job
	p.reconcile(x, max(cpu, time.Millisecond))
	j.Running--
	if x.wide {
		j.wide--
	}
	j.warm = true
	switch {
	case code == 0:
		j.Done++
	case !j.Cancelled && x.Try <= j.Retries:
		j.retry = append(j.retry, attempt{x.Index, x.Try + 1})
	default:
		j.Failed++
	}
	if j.Complete() {
		p.remove(j)
	}
}
