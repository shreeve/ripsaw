package main

import (
	"math"
	"os"
	"time"

	"github.com/shreeve/ripsaw/internal/meter"
	"github.com/shreeve/ripsaw/internal/pool"
	"github.com/shreeve/ripsaw/internal/pressure"
)

const watchGroupLimit = 16
const watchContributorLimit = 8

// The subscription has its own allowlist. In particular, a status snapshot
// can include output paths and per-process diagnostics. Neither belongs here.
type watchCounts struct {
	Jobs    int `json:"jobs"`
	Running int `json:"running"`
	Waiting int `json:"waiting"`
}

type watchGroup struct {
	Label string `json:"label"`
	watchCounts
	Progress *watchProgress `json:"progress,omitempty"`
	CPUs     *float64       `json:"cpus"`
	Held     string         `json:"held,omitempty"`
	Holds    map[string]int `json:"holds"`
}

// Input outcomes for the submissions still present at this snapshot.
// A retry stays in waiting/running until it has a terminal outcome.
type watchProgress struct {
	watchTimes
	Total     int `json:"total"`
	Done      int `json:"done"`
	Failed    int `json:"failed"`
	Withdrawn int `json:"withdrawn"`
	JobID     int `json:"job_id,omitempty"`
}

func (g *watchGroup) add(j *pool.Job) {
	g.watchCounts.add(j)
	if g.Jobs == 1 {
		g.Progress = &watchProgress{JobID: j.ID}
	}
	p := g.Progress
	if p == nil || j.Count > math.MaxInt-p.Total {
		// Never publish a partial or wrapped progress fraction.
		g.Progress = nil
		return
	}
	if g.Jobs > 1 {
		p.JobID = 0
		p.watchTimes = watchTimes{}
	}
	p.Total += j.Count
	p.Done += j.Done
	p.Failed += j.Failed
	if j.Cancelled {
		p.Withdrawn += j.Count - j.Done - j.Failed - j.Running
	}
}

type watchRemainder struct {
	Groups int `json:"groups"`
	watchCounts
}

type watchDisk struct {
	*diskView
	Omitted int `json:"omitted_contributors,omitempty"`
}

type watchOverview struct {
	PID        int              `json:"pid"`
	Budget     int              `json:"budget"`
	Balance    float64          `json:"balance"`
	Limit      int              `json:"max_live"`
	SampleMS   int64            `json:"sample_ms"`
	Starts     uint64           `json:"starts"`
	Accounting string           `json:"accounting"`
	Host       *meter.Host      `json:"host"`
	Memory     pressure.Reading `json:"memory"`
	Pressure   bool             `json:"memory_pressure"`
	Disk       *watchDisk       `json:"disk"`
	Rates      *watchRates      `json:"rates,omitempty"`
	Counts     watchCounts      `json:"counts"`
	Groups     []*watchGroup    `json:"groups"`
	Omitted    watchRemainder   `json:"omitted"`
}

func (n *watchCounts) add(j *pool.Job) {
	n.Jobs++
	n.Running += j.Running
	n.Waiting += j.Waiting()
}

// Called once per observation interval across subscribers. No expansion of
// a batch into inputs, full snapshots, per-PID probes or filesystem reads.
func (s *server) overview(now time.Time) *watchOverview {
	p := s.pool
	v := &watchOverview{
		PID: os.Getpid(), Budget: p.Budget, Balance: balanceValue(p.Free()),
		Limit: p.MaxLive, SampleMS: p.Period.Milliseconds(), Starts: s.starts,
		Host: roundedHost(s.host), Memory: s.memory, Pressure: p.Guarded(),
		Groups: make([]*watchGroup, 0, min(watchGroupLimit, len(p.Jobs))),
	}
	v.Accounting, _ = s.groups.Accounting()
	v.Rates = s.watch.rates.current(now)
	byLabel := make(map[string]*watchGroup, watchGroupLimit)
	add := func(label string) *watchGroup {
		g, seen := byLabel[label]
		if seen {
			return g
		}
		if len(v.Groups) >= watchGroupLimit {
			return nil
		}
		g = &watchGroup{Label: label, CPUs: new(float64), Holds: make(map[string]int)}
		v.Groups = append(v.Groups, g)
		byLabel[label] = g
		return g
	}
	if j := p.Solo(); j != nil {
		add(j.Label)
	}
	// Pool jobs are in submission order. Keep the owner first, then labels
	// with live work, then the oldest waiting labels.
	for _, j := range p.Jobs {
		if len(v.Groups) == watchGroupLimit {
			break
		}
		if j.Running > 0 {
			add(j.Label)
		}
	}
	blocked := p.Blocked()
	diskHolds := make(map[string]int)
	for _, j := range p.Jobs {
		v.Counts.add(j)
		g := add(j.Label)
		if g == nil {
			v.Omitted.add(j)
			if s.cfg.disk != "auto" || len(s.disk.evidence) == 0 {
				continue
			}
		} else {
			g.add(j)
			if g.Jobs == 1 && g.Progress != nil {
				g.Progress.watchTimes = s.jobs[j].watchTimes()
			}
		}
		if j.Waiting() == 0 {
			continue
		}
		reason := p.JobBlocked(j)
		if reason == "" {
			reason = blocked
		}
		if g != nil && reason != "" {
			g.Holds[reason] += j.Waiting()
		}
		if reason == pool.DiskWait {
			diskHolds[j.Label] += j.Waiting()
		}
	}
	for t := range p.Live {
		g := byLabel[t.Job.Label]
		if g == nil || g.CPUs == nil {
			continue
		}
		if t.Pending || t.Misses > 0 {
			g.CPUs = nil
		} else {
			*g.CPUs += t.Rate
		}
	}
	for _, g := range v.Groups {
		if g.CPUs != nil {
			*g.CPUs = roundAt(*g.CPUs, 100)
		}
		for why, n := range g.Holds {
			if n == g.Waiting {
				g.Held = why
			}
		}
	}
	v.Omitted.Groups = len(s.watch.labels) - len(v.Groups)
	if d := s.diskSummary(now, diskHolds); d != nil {
		v.Disk = &watchDisk{diskView: d}
		if n := len(d.Contributors); n > watchContributorLimit {
			v.Disk.Omitted = n - watchContributorLimit
			d.Contributors = append([]diskMatch(nil), d.Contributors[:watchContributorLimit]...)
		}
	}
	return v
}
