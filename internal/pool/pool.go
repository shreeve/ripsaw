// Package pool owns the admission policy. All transitions run on one event loop.
// It knows nothing about process IDs, clocks on the host, sockets or files.
package pool

import (
	"maps"
	"math"
	"slices"
	"strconv"
	"time"

	"github.com/shreeve/ripsaw/internal/cpuset"
	"github.com/shreeve/ripsaw/internal/pressure"
)

// MaxName bounds a run's display name, in bytes.
const MaxName = 120

type Spec struct {
	Project string
	Label   string
	// Name is the run's own display name (run --name), one line of at most
	// MaxName bytes. Unlike the job, it plays no part in scheduling.
	Name     string `json:",omitempty"`
	Count    int
	Max      int // concurrent attempts in this job, zero means no job limit
	MaxLabel int `json:",omitempty"` // shared live limit across submissions with this label
	Retries  int
	Weight   int
	Solo     bool  // only this job may start once existing tasks have drained
	After    []int `json:",omitempty"` // job IDs that must exit before any task starts
	// MemoryNeed is the most memory one task is expected to use, in bytes.
	// A task starts only when that much is free; see memory.go.
	MemoryNeed uint64 `json:",omitempty"`
	// MemoryPinned keeps MemoryNeed (run --memory-need N!) rather than
	// replacing it with the label's learned need.
	MemoryPinned bool `json:",omitempty"`
	// MemoryCap is the hard limit on one task (run --memory-max), set by the
	// server. Without a declared need, a task may grow up to it.
	MemoryCap uint64 `json:",omitempty"`
	// DiskNeed is the most one task is expected to write, in bytes, to the
	// filesystem of its working directory; see space.go. DiskDevice names
	// that filesystem, set by the server.
	DiskNeed   uint64 `json:",omitempty"`
	DiskDevice uint64 `json:",omitempty"`

	// Set by the server, never by a client. Reserve gives a partitioned
	// solo its own CPUs. Pinned is a job's own placement (run --on).
	Reserve cpuset.Set `json:"-"`
	Pinned  cpuset.Set `json:"-"`
}

type Job struct {
	Spec
	ID                    int
	Asked                 int // the weight its submission asked for
	Running, Done, Failed int
	Retried               int // failed attempts put back in the queue
	Dropped               int // unstarted inputs withdrawn by cancel --waiting
	HandedOff             int // unstarted inputs left out by set --run --last
	Cancelled             bool
	trimmed               bool // no more starts, retries included
	next                  int
	retry                 []attempt
	service               float64
	project               *project
	warm                  bool
	pending, wide         int
	after                 []*Job    // prerequisites outstanding at submission
	removed               bool      // every attempt has exited
	began                 time.Time // its first start
	label                 *profile  // its label's recent task peaks, shared
	peaks                 peaks     // its own tasks' recent peaks
	own                   ownPeaks  // the clean ones, for pooling (pooled.go)
	strict                bool      // lost the memory turn as too large (chooseFirstHeld)
}

type project struct {
	service float64
	weight  int
	asked   int // the weight its current batch asked for
	refs    int
}
type attempt struct{ Index, Try int }

type Task struct {
	ioLast string
	paced  bool
	attempt
	Job             *Job
	Started         time.Time
	CPU             time.Duration // cumulative CPU time of the family
	Memory          uint64        // latest memory use of the family, in bytes
	Peak            uint64        // largest memory use seen, at most the hard limit
	Rate            float64       // most recent CPU seconds per wall second
	Pending         bool
	Misses          int
	previous        float64
	previousPending bool
	quietSamples    int
	wide            bool
	lastRead        time.Time
	rebase          bool // restored by a handover: the next reading is a baseline
	handed          bool // restored by a handover: its CPU time covers part of its life
	// floor is a learned start charge above one CPU, kept as the least it is
	// charged while it ramps up (learned.go); zero once it is released.
	floor   float64
	rampTo  float64 // a reading this high ends the floor
	partial bool    // restored without its peak so far: its label does not learn from it
	// Away means every thread runs outside the reserved CPUs of the
	// partitioned solo. Next sets it for a start under a reservation, which
	// the server must launch outside those CPUs. The server sets it for an
	// older task once it has moved and verified every thread.
	Away bool
	// passed means it started ahead of the front of the memory queue.
	passed bool
}

// SampledAt lets diagnostics follow the same intervals as the CPU meter.
// The scheduler skips readings less than half a period apart.
func (t *Task) SampledAt(at time.Time) bool {
	return !t.Pending && t.Misses == 0 && t.lastRead.Equal(at)
}

// Asleep means the last two valid readings were both below the noise cutoff.
func (t *Task) Asleep() bool { return t.quietSamples == 2 }

type Pool struct {
	paced           map[string]*pace
	ioExpires       time.Time
	Budget, MaxLive int
	regular         int // live commands allowed without evidence of idle work
	memory          pressure.Level
	Period          time.Duration
	Jobs            []*Job
	Live            map[*Task]struct{}
	guarded         bool
	projects        map[string]*project
	labelLimits     map[string]int // smallest --max-label among outstanding submissions
	standing        map[string]int // set --label limits, kept until removed
	solo            *Job
	turn            map[*Job]bool // ordinary jobs still owed a start after a solo
	nextID          int
	lastSample      time.Time
	idle            [2]float64 // previous and latest host idle CPUs
	idleKnown       bool
	free            uint64 // memory new work can use, from the latest reading
	freeKnown       bool
	sums            *sums               // reservations of live tasks, until something changes (pooled.go)
	clock           time.Time           // the latest sample, kept when the pool empties
	pressed         bool                // memory pressure since the latest sample
	poolAfter       time.Time           // no pooled reservations before then
	passSince       time.Time           // when tasks began to pass the memory queue, or zero
	passFreed       uint64              // memory of passers that ended since the latest reading
	firstHeld       *Job                // the first job held for memory, from the latest reading
	space           map[uint64]uint64   // free disk space by device, from the latest reading
	spaceFirst      map[uint64]*Job     // the first job held for disk space, by device
	reserve         uint64              // set --disk-reserve, or zero for SpaceMargin
	profiles        map[string]*profile // recent task peaks by label
	seq             uint64              // counts peaks learned, to order profiles by use
	changed         bool                // standing state changed since Standing was last read
	weights         map[string]int      // set --project weights, kept until none
	maxWeight       int                 // set --max-weight, the limit on a submitted weight
	soloGap         int                 // set --solo-gap, percent
	gap             interlude           // ordinary work's time between solos
}

func New(budget, maxLive int, period time.Duration) *Pool {
	p := &Pool{Live: make(map[*Task]struct{}), projects: make(map[string]*project), maxWeight: DefaultMaxWeight, soloGap: DefaultSoloGap}
	p.Configure(budget, maxLive, period)
	return p
}

// JobSequence survives an idle binary handoff, so an old cancel ID cannot
// accidentally name a newly submitted job in the same manager process.
func (p *Pool) JobSequence() int { return p.nextID }

func (p *Pool) ResumeAfter(id int) { p.nextID = max(p.nextID, id) }

// Configure changes admission in place. A lower ceiling can leave the pool
// temporarily over budget. Running tasks keep their history and queue position.
func (p *Pool) Configure(budget, maxLive int, period time.Duration) {
	if period != p.Period {
		// Each unmeasured launch has exactly one period of provisional
		// service. Reconcile will subtract the new period on the next read.
		for _, j := range p.Jobs {
			j.account(float64(j.pending) * (period - p.Period).Seconds())
		}
	}
	p.Period, p.Budget = period, budget
	p.regular, p.MaxLive = maxLive, maxLive
	if maxLive == 0 {
		p.regular = 4 * budget
		p.MaxLive = p.regular + budget
	}
}

func (p *Pool) Add(s Spec) *Job {
	asked := max(1, s.Weight)
	pr := p.projects[s.Project]
	if pr == nil {
		pr = &project{weight: p.weightFor(s.Project, asked), asked: asked}
		p.projects[s.Project] = pr
	} else if pr.refs == 0 {
		// A new batch can change the weight, but cannot erase recent service.
		pr.asked = asked
		p.reweigh(s.Project, pr)
	}
	pr.refs++
	s.Weight = pr.weight
	p.nextID++
	j := &Job{ID: p.nextID, Spec: s, Asked: asked, project: pr, label: p.profile(s.Label)}
	// A prerequisite that already finished needs no wait. The server
	// rejects an ID this pool never issued.
	for _, id := range s.After {
		for _, k := range p.Jobs {
			if k.ID == id && !slices.Contains(j.after, k) {
				j.after = append(j.after, k)
			}
		}
	}
	p.Jobs = append(p.Jobs, j)
	p.includeLimit(j)
	p.claimSolo()
	return j
}

// Prerequisite is the oldest job named by run --after that still has work
// or live attempts, or nil once all have exited, whatever their outcome.
func (j *Job) Prerequisite() *Job {
	for _, k := range j.after {
		if !k.removed {
			return k
		}
	}
	return nil
}

// AfterIDs lists the prerequisites j still waits for, oldest first.
func (j *Job) AfterIDs() []int {
	var ids []int
	for _, k := range j.after {
		if !k.removed {
			ids = append(ids, k.ID)
		}
	}
	return ids
}

// Outstanding finds a job that still has work or live attempts.
func (p *Pool) Outstanding(id int) *Job {
	for _, j := range p.Jobs {
		if j.ID == id {
			return j
		}
	}
	return nil
}

// DependsOn reports whether j named k in run --after.
func (j *Job) DependsOn(k *Job) bool { return slices.Contains(j.after, k) }

// A solo waiting for a prerequisite cannot take the barrier: it would
// hold back the very job it waits for.
func (p *Pool) claimSolo() {
	if p.solo != nil {
		return
	}
	for _, j := range p.Jobs {
		if j.Solo && j.Prerequisite() == nil {
			p.solo = j
			return
		}
	}
}

// Reserved is the CPU list of a partitioned solo that holds the barrier.
// Other jobs then keep running on the remaining CPUs.
func (p *Pool) Reserved() cpuset.Set {
	if o := p.solo; o != nil && len(p.turn) == 0 && !p.gap.open() {
		return o.Reserve
	}
	return nil
}

// ReservedBudget is the part of the budget a partitioned solo spends.
// Everyone else shares the remainder.
func (p *Pool) ReservedBudget() int { return min(len(p.Reserved()), p.Budget) }

// Draining lists the live tasks of other jobs that solo j waits for. A
// partitioned solo skips tasks pinned elsewhere and tasks the server has
// moved off its CPUs.
func (p *Pool) Draining(j *Job) []*Task {
	var out []*Task
	for t := range p.Live {
		if t.Job == j {
			continue
		}
		if len(j.Reserve) > 0 && ((t.Away && p.solo == j) || (len(t.Job.Pinned) > 0 && !t.Job.Pinned.Overlaps(j.Reserve))) {
			continue
		}
		out = append(out, t)
	}
	slices.SortFunc(out, func(a, b *Task) int {
		if c := a.Started.Compare(b.Started); c != 0 {
			return c
		}
		return a.Job.ID - b.Job.ID
	})
	return out
}

// sideCharge mirrors Free for one side of a partition: the owner's tasks,
// or everyone else's.
func (p *Pool) sideCharge(solo bool) (charge float64, live int) {
	var prev, cur window
	for t := range p.Live {
		if (t.Job == p.solo) == solo {
			prev.add(t.charged(t.previous), t.previousPending)
			cur.add(t.charged(t.Rate), t.Pending)
			live++
		}
	}
	return max(prev.charge(), cur.charge()), live
}

// sideLimit applies the CPU rule to one side of a partitioned solo. The
// owner spends its reserved CPUs, everyone else the rest of the budget.
// Idle time on the reserved CPUs is at most what the owner leaves unused,
// and only the owner can use it.
func (p *Pool) sideLimit(solo bool) string {
	charge, live := p.sideCharge(solo)
	budget := p.ReservedBudget()
	if !solo {
		budget = p.Budget - budget
	}
	free := float64(budget) - charge
	if free < 1 {
		return "budget"
	}
	idle, ok := p.HostIdle()
	if !ok || live == 0 {
		return ""
	}
	if !solo {
		owner, _ := p.sideCharge(true)
		idle -= max(0, float64(len(p.solo.Reserve))-owner)
	}
	if min(free, idle) < 1 {
		return "host idle"
	}
	return ""
}

// OthersAvailable is what jobs outside a partitioned solo may spend.
func (p *Pool) OthersAvailable() float64 {
	charge, live := p.sideCharge(false)
	free := float64(p.Budget-p.ReservedBudget()) - charge
	if idle, ok := p.HostIdle(); ok && live > 0 {
		owner, _ := p.sideCharge(true)
		free = min(free, max(0, idle-max(0, float64(len(p.solo.Reserve))-owner)))
	}
	return free
}

// Solo is the oldest outstanding solo request. A request first yields to
// any outstanding ordinary turns, then drains other work and runs alone.
// Once started it keeps ownership until the last attempt actually exits.
func (p *Pool) Solo() *Job { return p.solo }

// Turns counts ordinary submissions entitled to a start ahead of this solo.
func (p *Pool) Turns() int {
	if p.solo == nil {
		return 0
	}
	return len(p.turn)
}

func (j *Job) Waiting() int {
	if j.Cancelled {
		return 0
	}
	return j.Count - j.next + len(j.retry)
}

func (j *Job) Complete() bool { return j.Waiting() == 0 && j.Running == 0 }

// Unstarted counts inputs that never had a first attempt.
func (j *Job) Unstarted() int { return j.Count - j.next }

// Apply the noise cutoff only to measured use. Adding an unmeasured
// launch must debit its whole start charge (one token, or its job's learned
// CPUs) even if earlier readings fell below the cutoff.
type window struct {
	measured int64
	pending  int64
}

// Sum millionths of a CPU. Map order must never change a yes/no decision
// at a token boundary.
const unitsPerCPU = 1_000_000
const quietThreshold = 0.01

// An unmeasured task's rate is its start charge, never below one token.
func (w *window) add(rate float64, pending bool) {
	if pending {
		w.pending += int64(math.Round(max(1, rate) * unitsPerCPU))
	} else {
		w.measured += int64(math.Round(rate * unitsPerCPU))
	}
}

func (w window) charge() float64 {
	if w.measured < quietThreshold*unitsPerCPU {
		return float64(w.pending) / unitsPerCPU
	}
	return float64(w.pending+w.measured) / unitsPerCPU
}

// Compare aggregate windows so a transfer between tasks is never billed
// twice. Exits remove a task from both windows immediately.
func (p *Pool) Free() float64 {
	var prev, cur window
	for t := range p.Live {
		prev.add(t.charged(t.previous), t.previousPending)
		cur.add(t.charged(t.Rate), t.Pending)
	}
	return float64(p.Budget) - max(prev.charge(), cur.charge())
}

// SetHostIdle records the host's idle CPUs over the last sampling period.
// An unreadable interval drops the host term until a fresh reading, so
// admission falls back to the budget alone rather than to a stale number.
func (p *Pool) SetHostIdle(idle float64, ok bool) {
	switch {
	case !ok:
		p.idleKnown = false
	case !p.idleKnown:
		p.idle, p.idleKnown = [2]float64{idle, idle}, true
	default:
		p.idle = [2]float64{p.idle[1], idle}
	}
}

// HostIdle mirrors the charge: the lower of the last two readings, so one
// quiet interval cannot open admission. Launches no reading has seen yet
// cost their start charge, as they do in the charge. Never below zero.
func (p *Pool) HostIdle() (float64, bool) {
	if !p.idleKnown {
		return 0, false
	}
	idle := min(p.idle[0], p.idle[1])
	for t := range p.Live {
		if t.Pending {
			idle -= max(1, t.Rate)
		}
	}
	return max(0, idle), true
}

// Available is the smaller of the budget's balance and the host's idle CPUs.
// Both describe the same CPUs, so taking the minimum never counts Ripsaw's
// own work twice. It only stops Ripsaw promising CPUs other programs hold.
func (p *Pool) Available() float64 {
	free := p.Free()
	if idle, ok := p.HostIdle(); ok && idle < free {
		return idle
	}
	return free
}

// CPULimit names the term that holds starts, or "" if neither does. An empty
// pool may always start one task on its budget, so load outside Ripsaw can
// slow the pool to one task at a time but never stop it.
func (p *Pool) CPULimit() string {
	if p.Reserved() != nil {
		return p.sideLimit(false)
	}
	if p.Free() < 1 {
		return "budget"
	}
	if idle, ok := p.HostIdle(); ok && idle < 1 && len(p.Live) > 0 {
		return "host idle"
	}
	return ""
}

// SetPressure separates the latest observation from the guard. An unreadable
// sample cannot establish recovery from critical pressure. A fresh warning
// allows ordinary launches again. Only normal permits extra live slots.
func (p *Pool) SetPressure(level pressure.Level) {
	switch level {
	case pressure.Normal, pressure.Warning:
		p.guarded = false
	case pressure.Critical, pressure.High:
		p.guarded = true
		p.rest()
	default:
		level = pressure.Unknown
	}
	p.memory = level
}

func (p *Pool) Guarded() bool { return p.guarded }

func (p *Pool) Blocked() string {
	switch {
	case len(p.Live) >= p.MaxLive:
		return "live limit"
	case p.Reserved() == nil && p.CPULimit() != "":
		// A partition checks CPU per side, in ordinaryBlock.
		return "cpu"
	case p.guarded && len(p.Live) > 0:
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

// JobBlocked applies the per-job rules, including the automatic live limit.
// Each start beyond regular needs a different, observed idle command outside
// the candidate job. A single sleeping batch cannot fill the extra places.
// Re-evaluate on each start. No persistent assignments survive a wake-up.
func (p *Pool) JobBlocked(j *Job) string {
	if why := p.ordinaryBlock(j); why != "" {
		return why
	}
	// Name disk I/O only when this launch could otherwise proceed.
	if g := p.paced[j.Label]; g != nil && !g.next.IsZero() && !j.Solo && j.Waiting() > 0 && p.Blocked() == "" {
		return DiskWait
	}
	return ""
}

func (p *Pool) ordinaryBlock(j *Job) string {
	if k := j.Prerequisite(); k != nil {
		return "after job " + strconv.Itoa(k.ID)
	}
	side := false // one side of a partitioned solo
	if owner := p.solo; owner != nil {
		reserved := len(p.turn) == 0 && len(owner.Reserve) > 0
		switch {
		case p.gap.open() && j == owner:
			return Interlude
		case p.gap.open() && j.Solo:
			return "solo job " + strconv.Itoa(owner.ID)
		case p.gap.open():
			// Ordinary work runs as usual.
		case len(p.turn) != 0 && j == owner:
			return "waiting for ordinary jobs"
		case len(p.turn) != 0 && p.turn[j]:
			// Apply the usual gates below to each job in this finite set.
		case j != owner && j.Solo:
			// Another solo, even one with CPUs to spare, waits its turn.
			return "solo job " + strconv.Itoa(owner.ID)
		case reserved && j != owner && !j.Pinned.Overlaps(owner.Reserve):
			side = true
		case j != owner:
			return "solo job " + strconv.Itoa(owner.ID)
		case reserved:
			if len(p.Draining(j)) > 0 {
				return "draining other tasks"
			}
			side = true
		case len(p.Live) != j.Running:
			return "draining other tasks"
		}
	}
	if why := j.Blocked(); why != "" {
		return why
	}
	if p.rampHold(j) {
		return "measuring launch"
	}
	if side {
		if p.sideLimit(j == p.solo) != "" {
			return "cpu"
		}
		// Keep live places for the owner as well as CPUs.
		if j != p.solo && len(p.Live)-p.solo.Running >= p.MaxLive-min(p.ReservedBudget(), p.MaxLive-1) {
			return "live limit"
		}
	}
	if limit := p.LabelLimit(j.Label); limit > 0 && len(p.Live) >= limit {
		for t := range p.Live {
			if t.Job.Label == j.Label {
				limit--
				if limit == 0 {
					return "label limit"
				}
			}
		}
	}
	if why := p.memoryBlock(j); why != "" {
		return why
	}
	if why := p.spaceBlock(j); why != "" {
		return why
	}
	extra := len(p.Live) - p.regular
	if extra < 0 {
		return ""
	}
	if len(p.Live) >= p.MaxLive {
		return "live limit"
	}
	idle := 0
	for t := range p.Live {
		if t.Misses != 0 {
			return "incomplete CPU reading"
		}
		if t.Job != j && t.quietSamples == 2 {
			idle++
		}
	}
	if idle <= extra {
		return "live limit"
	}
	// A warning explains a wait only if a normal reading could release it.
	if p.memory == pressure.Normal {
		return ""
	}
	if why := p.Blocked(); why != "" {
		return why
	}
	if p.memory == pressure.Warning {
		return "memory warning"
	}
	return "memory reading unavailable"
}

// Prefer the project with least recent CPU service per unit of weight.
// Within that project compare jobs. Provisional launches are charged a
// period so a fast fill cannot give all of a wave to the first submission.
func (p *Pool) pick() *Job {
	if j := p.solo; j != nil && len(p.turn) == 0 && len(j.Reserve) == 0 && !p.gap.open() {
		if j.Waiting() > 0 && p.JobBlocked(j) == "" {
			return j
		}
		return nil
	}
	// An empty pool starts anything. The front of the memory queue goes first,
	// or quick tasks that keep emptying the pool could take each such start.
	if first := p.firstHeld; first != nil && len(p.Live) == 0 && first.Waiting() > 0 && p.JobBlocked(first) == "" {
		return first
	}
	var best *Job
	for _, j := range p.Jobs {
		if j.Waiting() == 0 || p.JobBlocked(j) != "" {
			continue
		}
		if best == nil || j.less(best) {
			best = j
		}
	}
	return best
}

// lapseTurns ends the turns of jobs held for disk space while no task runs.
// Nothing in the pool can free that space, and the queued solo and every
// other job wait for the turns, so an idle host would start nothing.
// Holds that clear on their own, or once running tasks exit, keep their turn.
func (p *Pool) lapseTurns() {
	if len(p.turn) == 0 || len(p.Live) != 0 {
		return
	}
	for j := range p.turn {
		if why := p.JobBlocked(j); why == DiskSpace || why == DiskTurn {
			delete(p.turn, j)
		}
	}
}

// NextUp is the job that gets the next start once CPU frees: the project
// with least recent service per weight, then its least-served job.
func (p *Pool) NextUp() *Job { return p.pick() }

// ProjectWeight is the weight the job's project holds now.
func (j *Job) ProjectWeight() int { return j.project.weight }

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
	p.AdvanceIO(now)
	p.advanceInterlude(now)
	if p.Blocked() != "" {
		return nil
	}
	p.lapseTurns()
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
	// Until it ramps up, the task costs at least its job's learned CPUs,
	// within its side's share of a partitioned solo.
	charge := j.StartCharge(p.sideBudget(j))
	x := &Task{attempt: a, Job: j, Started: now, lastRead: now, Pending: true, previousPending: true, previous: charge, Rate: charge}
	if charge > 1 && j.Count == 1 {
		// A one-task run. A batch's tasks follow its own measuring-launch
		// and wide rules, which a floor would only slow (second review).
		x.floor = charge
		x.rampTo = min(charge, rampReached*j.label.cpus.median())
		j.label.ramping++
	}
	// The server starts every other job's task outside a reservation.
	x.Away = p.Reserved() != nil && j != p.solo
	p.Live[x] = struct{}{}
	if j.began.IsZero() {
		j.began = now
	}
	delete(p.turn, j)
	p.notePass(x)
	p.sums = nil
	if j == p.firstHeld {
		p.firstHeld = nil // its task now reserves its need
	}
	if p.spaceFirst[j.DiskDevice] == j {
		delete(p.spaceFirst, j.DiskDevice) // its task now sets aside its need
	}
	if group := p.paced[j.Label]; group != nil {
		group.next = now.Add(DiskTrial)
	}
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
	p.tick(now)
	for x := range p.Live {
		if x.floor > 0 && now.Sub(x.Started) >= RampBound {
			x.release()
		}
		total, ok := totals[x]
		if ok && x.rebase {
			// A new meter's cumulative count can differ from the old one's.
			// Keep the saved rates and measure from here.
			x.rebase = false
			x.CPU, x.lastRead, x.Misses = total, now, 0
			continue
		}
		if !ok || total < x.CPU {
			x.Misses++
			x.quietSamples = 0
			if x.Misses == 3 {
				// A lost meter must neither manufacture idle time nor hold an
				// old burst forever. Fall back to one token and pace new starts.
				p.reconcile(x, x.CPU)
				x.Rate, x.previous = 1, 1
				x.previousPending = false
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
		x.previousPending = x.Pending
		x.previous, x.Rate = x.Rate, (total-x.CPU).Seconds()/elapsed.Seconds()
		x.lastRead = now
		p.reconcile(x, total)
		if x.floor > 0 && x.Rate >= x.rampTo {
			x.release()
		}
		if x.Rate < quietThreshold {
			x.quietSamples = min(2, x.quietSamples+1)
		} else {
			x.quietSamples = 0
		}
		// A task may change phases repeatedly. Throttle immediately on a
		// rise, then unthrottle once both readings show serial or idle work.
		// A start charge is no reading.
		wide := x.Rate > 1.1 || !x.previousPending && x.previous > 1.1
		if wide != x.wide {
			x.wide = wide
			if wide {
				x.Job.wide++
			} else {
				x.Job.wide--
			}
		}
		x.Job.warm = true
	}
}

// Withdraw drops a job's unstarted inputs and queued retries, and stops
// further retries. Running attempts continue. The job ends when they exit.
// It returns how many inputs it dropped.
func (p *Pool) Withdraw(j *Job) int {
	n := j.Waiting()
	j.Dropped += n
	j.next, j.retry, j.trimmed = j.Count, nil, true
	delete(p.turn, j)
	if j.Complete() {
		p.remove(j)
	}
	return n
}

// Last stops j from starting a first attempt of any input above n, counted
// from 1 within this job. Inputs above n that never started are left out
// and counted in HandedOff; those already started, and their retries, carry
// on. It returns how many it left out and the job's new last input: n, or
// the highest input already started if that is above n. Count shrinks to
// it, so the job's other counts and its end follow as usual.
func (p *Pool) Last(j *Job, n int) (dropped, last int) {
	last = max(n, j.next, 0)
	if j.Cancelled || last >= j.Count {
		return 0, min(last, j.Count)
	}
	dropped = j.Count - last
	j.Count = last
	j.HandedOff += dropped
	if j.Complete() {
		p.remove(j)
	}
	return dropped, last
}

// SetMax changes a running job's concurrency limit. Zero removes it. A
// lower limit only holds new starts; running attempts continue.
func (j *Job) SetMax(n int) { j.Max = n }

// SetLabelLimit records a standing limit for this exact label and
// replaces the --max-label of every outstanding submission with it. The
// standing limit also applies to later submissions. Zero removes both. It
// reports how many outstanding submissions have the label.
func (p *Pool) SetLabelLimit(label string, n int) int {
	if n == 0 {
		delete(p.standing, label)
	} else {
		if p.standing == nil {
			p.standing = make(map[string]int)
		}
		p.standing[label] = n
	}
	found := 0
	for _, j := range p.Jobs {
		if j.Label == label {
			j.MaxLabel = n
			found++
		}
	}
	p.relimit(label)
	return found
}

// StandingLimits are the limits set with SetLabelLimit, by label.
func (p *Pool) StandingLimits() map[string]int { return maps.Clone(p.standing) }

func (p *Pool) Cancel(j *Job) {
	j.Cancelled = true
	j.retry = nil
	if j.Complete() {
		p.remove(j)
	}
}

// LabelLimit is the smallest of the label's standing limit and the limits
// requested by its outstanding submissions. The cap counts live commands
// only. It never sets aside CPU for a label.
func (p *Pool) LabelLimit(label string) int {
	return positiveMin(p.standing[label], p.labelLimits[label])
}

// JobLabelLimit is the limit that applies to this job by its own
// --max-label and the standing limit, leaving out other submissions.
func (p *Pool) JobLabelLimit(j *Job) int { return positiveMin(j.MaxLabel, p.standing[j.Label]) }

func positiveMin(a, b int) int {
	if a == 0 || b > 0 && b < a {
		return b
	}
	return a
}

func (p *Pool) includeLimit(j *Job) {
	if j.MaxLabel == 0 {
		return
	}
	if p.labelLimits == nil {
		p.labelLimits = make(map[string]int)
	}
	p.labelLimits[j.Label] = positiveMin(p.labelLimits[j.Label], j.MaxLabel)
}

// relimit recomputes the label's smallest limit among outstanding submissions.
func (p *Pool) relimit(label string) {
	delete(p.labelLimits, label)
	for _, j := range p.Jobs {
		if j.Label == label {
			p.includeLimit(j)
		}
	}
}

func (p *Pool) remove(j *Job) {
	i := slices.Index(p.Jobs, j)
	if i < 0 {
		return
	}
	p.Jobs = slices.Delete(p.Jobs, i, i+1)
	j.removed = true
	delete(p.turn, j)
	if j.MaxLabel > 0 && p.labelLimits[j.Label] == j.MaxLabel {
		p.relimit(j.Label)
	}
	if p.solo == j {
		p.solo = nil
		// Snapshot once, when a solo that actually ran releases the pool.
		// Each waiting ordinary submission gets one attempt before another
		// solo can take over. Further arrivals cannot extend the handoff.
		// Keep those turns even if the next solo arrives just after release.
		// A partitioned solo held back only jobs pinned to its CPUs, and a
		// job still waiting for a prerequisite could not use a turn.
		for _, other := range p.Jobs {
			if !other.Solo && j.next > 0 && other.Waiting() > 0 && other.Prerequisite() == nil &&
				(len(j.Reserve) == 0 || other.Pinned.Overlaps(j.Reserve)) {
				if p.turn == nil {
					p.turn = make(map[*Job]bool)
				}
				p.turn[other] = true
			}
		}
		p.release(j)
	}
	p.claimSolo()
	j.project.refs--
	// Retain service between submissions while competitors are queued.
	if len(p.Jobs) == 0 {
		clear(p.projects)
		p.lastSample = time.Time{}
	}
}

// Finish is idempotent. Retries go behind fresh work and use a new debit.
// Its job learns no CPU from it; see FinishAt.
func (p *Pool) Finish(x *Task, code int, cpu time.Duration) { p.FinishAt(x, code, cpu, time.Time{}) }

// FinishAt is Finish for a task that ended at ended: a clean exit also
// teaches its job the task's average CPUs (learned.go).
func (p *Pool) FinishAt(x *Task, code int, cpu time.Duration, ended time.Time) {
	if _, ok := p.Live[x]; !ok {
		return
	}
	delete(p.Live, x)
	if x.passed {
		p.passFreed += x.Memory
	}
	p.sums = nil
	p.releaseIO(x)
	x.release()
	j := x.Job
	var wall time.Duration
	if !ended.IsZero() {
		wall = ended.Sub(x.Started)
	}
	p.learn(x, code, max(x.CPU, cpu), wall)
	p.reconcile(x, max(cpu, time.Millisecond))
	j.Running--
	if x.wide {
		j.wide--
	}
	j.warm = true
	switch {
	case code == 0:
		j.Done++
	case !j.Cancelled && !j.trimmed && x.Try <= j.Retries:
		j.retry = append(j.retry, attempt{x.Index, x.Try + 1})
		j.Retried++
	default:
		j.Failed++
	}
	if j.Complete() {
		p.remove(j)
	}
}
