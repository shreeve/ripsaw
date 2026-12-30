package main

import (
	"cmp"
	"math"
	"os"
	"slices"
	"time"

	"github.com/shreeve/ripsaw/internal/meter"
	"github.com/shreeve/ripsaw/internal/pool"
	"github.com/shreeve/ripsaw/internal/pressure"
)

const watchGroupLimit = 16
const watchContributorLimit = 8

// Runs listed per job, and across a frame, so a viewer can page 20 runs and
// "Show N more" on a remote host while frames stay well under the line limit.
const watchMemberLimit = 40
const watchMemberTotal = 120

// The subscription has its own allowlist. In particular, a status snapshot
// can include output paths and per-process diagnostics. Neither belongs here.
type watchCounts struct {
	Jobs    int `json:"jobs"`
	Running int `json:"running"`
	Waiting int `json:"waiting"`
}

// One job (label): its runs' counts, limits and what they use. Field names
// keep their v0.4 words ("label", "jobs" for runs) and match status.
type watchGroup struct {
	Label string `json:"label"`
	watchCounts
	Progress *watchProgress `json:"progress,omitempty"`
	// The whole job so far: the runs that ended as well as those above, and
	// the total from run --job-total. Capability job_tally.
	Tally    *tally `json:"tally,omitempty"`
	MaxLabel int    `json:"max_label,omitempty"` // live limit shared by the job's runs
	// The project's weight in force, a run's request when that is not in
	// force, and why: "standing" (set --project), "capped" (--max-weight)
	// or "submitted" (run --weight).
	Weight          int    `json:"weight,omitempty"`
	RequestedWeight int    `json:"requested_weight,omitempty"`
	WeightSource    string `json:"weight_source,omitempty"`
	// The memory need in force for one task, as in status, with the job's
	// learned p90 and its sample count, and the memory its running tasks
	// use now (memory_tasks of them reported a reading).
	MemoryNeed       uint64   `json:"memory_need_bytes,omitempty"`
	MemoryNeedSource string   `json:"memory_need_source,omitempty"`
	MemoryP90        uint64   `json:"memory_p90_bytes,omitempty"`
	MemorySamples    int      `json:"memory_samples,omitempty"`
	MemoryUsed       uint64   `json:"memory_bytes,omitempty"`
	MemoryTasks      int      `json:"memory_tasks,omitempty"`
	CPUs             *float64 `json:"cpus"`
	// While CPUs is null because a task is not measured yet: what the
	// measured tasks use. A lower bound, so a viewer can still show a figure.
	Measured *float64       `json:"cpus_measured,omitempty"`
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
	// A single job's story, or for a label with several jobs the sums of
	// the additive fields, with each job listed in Jobs.
	jobStory
	jobDetail
	Jobs        []*watchMember `json:"jobs,omitempty"`
	OmittedJobs int            `json:"omitted_jobs,omitempty"`
}

// One job inside a label with several, so a reader can show a row per job.
// The field names match watchProgress so one decoder serves both.
type watchMember struct {
	watchTimes
	JobID     int    `json:"job_id"`
	Total     int    `json:"total"`
	Done      int    `json:"done"`
	Failed    int    `json:"failed"`
	Withdrawn int    `json:"withdrawn"`
	Running   int    `json:"running"`
	Waiting   int    `json:"waiting"`
	Held      string `json:"held,omitempty"`
	jobStory
	jobDetail
}

// Inputs that will never start: those cancel --waiting dropped, or for a
// cancelled job everything not finished or running.
func withdrawn(j *pool.Job) int {
	if !j.Cancelled {
		return j.Dropped
	}
	return j.Count - j.Done - j.Failed - j.Running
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
	p.Withdrawn += withdrawn(j)
}

type watchRemainder struct {
	Groups int `json:"groups"`
	watchCounts
	// The overflow's CPUs, as a group's: cpus once every task is measured,
	// else cpus_measured for those that are (v0.5.2; absent before).
	CPUs     *float64 `json:"cpus,omitempty"`
	Measured *float64 `json:"cpus_measured,omitempty"`
}

type watchDisk struct {
	*diskView
	Omitted int `json:"omitted_contributors,omitempty"`
}

type watchOverview struct {
	// Standing set --job limits for the jobs listed, standing project
	// weights, the cap on a submitted weight and the solo gap, as in status.
	LabelLimits    map[string]int `json:"label_limits,omitempty"`
	ProjectWeights map[string]int `json:"project_weights,omitempty"`
	MaxWeight      int            `json:"max_weight,omitempty"`
	SoloGap        *int           `json:"solo_gap_pct,omitempty"`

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
	CPUTicks   *cpuTicks        `json:"cpu_ticks,omitempty"`   // capability cpu_ticks
	HostMemory *hostMemory      `json:"host_memory,omitempty"` // capability host_memory
	MemoryTurn *memoryTurnView  `json:"memory_turn,omitempty"` // capability memory_turn
	DiskLow    []diskLow        `json:"disk_low,omitempty"`    // capability disk_low
	Counts     watchCounts      `json:"counts"`
	Groups     []*watchGroup    `json:"groups"`
	Omitted    watchRemainder   `json:"omitted"`

	cpuView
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
		PID: os.Getpid(), Budget: p.Budget, Balance: balanceValue(p.Free()), cpuView: s.cpuView(),
		Limit: p.MaxLive, SampleMS: p.Period.Milliseconds(), Starts: s.starts,
		Host: roundedHost(s.host), Memory: s.memory, Pressure: p.Guarded(),
		Groups: make([]*watchGroup, 0, min(watchGroupLimit, len(p.Jobs))),
	}
	v.Accounting, _ = s.groups.Accounting()
	v.Rates = s.watch.rates.current(now)
	v.CPUTicks = s.watch.ticks.current(now)
	if m := s.watch.rates.currentMemory(now); m != nil {
		// A copy: the reading is shared with other observers' frames.
		host := *m
		for t := range p.Live {
			host.Jobs += t.Memory
		}
		host.Jobs = min(host.Jobs, host.Total)
		host.Reserved = p.ReservedMemory()
		v.HostMemory = &host
	}
	byLabel := make(map[string]*watchGroup, watchGroupLimit)
	add := func(label string) *watchGroup {
		g, seen := byLabel[label]
		if seen {
			return g
		}
		if len(v.Groups) >= watchGroupLimit {
			return nil
		}
		g = &watchGroup{Label: label, MaxLabel: p.LabelLimit(label), CPUs: new(float64), Holds: make(map[string]int)}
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
	blocked, turns := p.Blocked(), s.turns()
	shares := make(map[*pool.Job]*shareView)
	diskHolds := make(map[string]int)
	members := make(map[*watchGroup][]*pool.Job, len(v.Groups))
	held := make(map[*pool.Job]string)
	var reasons []string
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
			members[g] = append(members[g], j)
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
		reason, shares[j] = turns.hold(j, reason)
		held[j] = reason
		reasons = append(reasons, reason)
		if g != nil && reason != "" {
			g.Holds[reason] += j.Waiting()
		}
		if reason == pool.DiskWait {
			diskHolds[j.Label] += j.Waiting()
		}
	}
	measured := make(map[*watchGroup]float64)
	var rest float64
	restExact, restMeasured, restLive := true, false, false
	for t := range p.Live {
		g := byLabel[t.Job.Label]
		if g == nil {
			// Overflow tasks count too, or a pool of many small jobs shows
			// its work as other programs'.
			restLive = true
			if t.Pending || t.Misses > 0 {
				restExact = false
			} else {
				rest += t.Rate
				restMeasured = true
			}
			continue
		}
		if t.Memory > 0 {
			g.MemoryUsed += t.Memory
			g.MemoryTasks++
		}
		if t.Pending || t.Misses > 0 {
			g.CPUs = nil
		} else {
			measured[g] += t.Rate
		}
	}
	for _, g := range v.Groups {
		if g.CPUs != nil {
			*g.CPUs = roundAt(measured[g], 100)
		} else if m, ok := measured[g]; ok {
			m = roundAt(m, 100)
			g.Measured = &m
		}
		for why, n := range g.Holds {
			if n == g.Waiting {
				g.Held = why
			}
		}
	}
	if restLive {
		rest = roundAt(rest, 100)
		if restExact {
			v.Omitted.CPUs = &rest
		} else if restMeasured {
			v.Omitted.Measured = &rest
		}
	}
	gap := p.SoloGap()
	v.ProjectWeights, v.MaxWeight, v.SoloGap = p.ProjectWeights(), p.MaxWeight(), &gap
	standing := p.StandingLimits()
	for _, g := range v.Groups {
		if n, ok := standing[g.Label]; ok {
			if v.LabelLimits == nil {
				v.LabelLimits = make(map[string]int)
			}
			v.LabelLimits[g.Label] = n
		}
		g.facts(p, members[g], v.ProjectWeights)
		g.Tally = s.tallies.view(g.Label, g.Progress)
	}
	s.addStories(now, v.Groups, members, held, shares)
	v.MemoryTurn = s.memoryTurn(reasons)
	v.DiskLow = s.lowDisk.current()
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

// A single job's group carries its story directly. A label with several jobs
// carries their sums plus one entry per job, those with running tasks first,
// so a reader can tell which job a solo is draining behind.
func (s *server) addStories(now time.Time, groups []*watchGroup, members map[*watchGroup][]*pool.Job, held map[*pool.Job]string, shares map[*pool.Job]*shareView) {
	book := s.storyBook(now)
	listed := 0 // members across the frame, in group order
	for _, g := range groups {
		jobs := members[g]
		p := g.Progress
		if p == nil {
			continue
		}
		if len(jobs) == 1 {
			p.jobStory = s.story(jobs[0], held[jobs[0]], book)
			p.jobDetail = s.jobDetail(jobs[0], watchCommandBytes)
			p.Share = shares[jobs[0]]
			continue
		}
		slices.SortStableFunc(jobs, func(a, b *pool.Job) int { return cmp.Compare(min(b.Running, 1), min(a.Running, 1)) })
		for _, j := range jobs {
			story := s.story(j, held[j], book)
			p.sum(story)
			if len(p.Jobs) == watchMemberLimit || listed == watchMemberTotal {
				p.OmittedJobs++
				continue
			}
			p.Jobs = append(p.Jobs, &watchMember{watchTimes: s.jobs[j].watchTimes(), JobID: j.ID, Total: j.Count,
				Done: j.Done, Failed: j.Failed, Withdrawn: withdrawn(j), Running: j.Running, Waiting: j.Waiting(), Held: held[j], jobStory: story,
				jobDetail: s.jobDetail(j, watchCommandBytes)})
			p.Jobs[len(p.Jobs)-1].Share = shares[j]
			listed++
		}
	}
}

// facts adds the job's weight and memory need, from its runs: one with
// running tasks first, as the popover describes the work in progress.
func (g *watchGroup) facts(p *pool.Pool, runs []*pool.Job, standing map[string]int) {
	var lead *pool.Job
	for _, j := range runs {
		if lead == nil || lead.Running == 0 && j.Running > 0 {
			lead = j
		}
	}
	if lead == nil {
		return
	}
	g.Weight = lead.Weight
	for _, j := range runs {
		if j.Asked != j.Weight && j.Project == lead.Project {
			g.RequestedWeight = max(g.RequestedWeight, j.Asked)
		}
	}
	g.WeightSource = weightSource(standing[lead.Project], g.Weight, g.RequestedWeight, p.MaxWeight())
	var needed *pool.Job
	for _, j := range runs {
		if need, _ := j.NeedSource(); need > 0 && (needed == nil || needed.Running == 0 && j.Running > 0) {
			needed = j
		}
	}
	if needed != nil {
		g.MemoryNeed, g.MemoryNeedSource = needed.NeedSource()
		g.MemoryP90, g.MemorySamples = needed.Learned()
	}
}

// weightSource says why a project has the weight in force: a standing
// set --project weight, a request capped by --max-weight, or the weight
// submitted. asked is the largest request not in force, if any.
func weightSource(standing, weight, asked, maxWeight int) string {
	switch {
	case standing > 0:
		return "standing"
	case asked > weight && weight == maxWeight:
		return "capped"
	}
	return "submitted"
}
