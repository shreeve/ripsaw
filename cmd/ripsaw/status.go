package main

import (
	"cmp"
	"fmt"
	"io"
	"maps"
	"os"
	"slices"
	"sort"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/shreeve/ripsaw/internal/cgroup"
	"github.com/shreeve/ripsaw/internal/meter"
	"github.com/shreeve/ripsaw/internal/pool"
	"github.com/shreeve/ripsaw/internal/pressure"
)

type jobView struct {
	SubmittedMS     int64  `json:"submitted_ms,omitempty"`
	Solo            bool   `json:"solo,omitempty"`
	ID              int    `json:"id"`
	Label           string `json:"label"`
	Weight          int    `json:"weight"`                     // in force for its project
	RequestedWeight int    `json:"requested_weight,omitempty"` // its run --weight, when that is not in force
	WeightSource    string `json:"weight_source,omitempty"`    // standing, capped or submitted
	Total           int    `json:"total"`
	Waiting         int    `json:"waiting"`
	Running         int    `json:"running"`
	Done            int    `json:"done"`
	Failed          int    `json:"failed"`
	Cancelled       int    `json:"cancelled,omitempty"`  // inputs that will never start
	HandedOff       int    `json:"handed_off,omitempty"` // inputs left out by set --run --last
	// Tasks that ended with a run --ok-exit code, by code. Done counts them.
	OkExits    map[int]int `json:"ok_exits,omitempty"`
	Held       string      `json:"held,omitempty"`
	DiskWaitMS *int64      `json:"disk_wait_ms,omitempty"`
	MaxLabel   int         `json:"max_label,omitempty"`
	MemoryMax  int64       `json:"memory_max_bytes,omitempty"`
	MemoryNeed uint64      `json:"memory_need_bytes,omitempty"` // in force; see memory_need_source
	// learned (the label's p90 peak × 1.25), declared, pinned or cap, and
	// the label's p90 peak and how many recent tasks it comes from.
	MemoryNeedSource string `json:"memory_need_source,omitempty"`
	MemoryP90        uint64 `json:"memory_p90_bytes,omitempty"`
	MemorySamples    int    `json:"memory_samples,omitempty"`
	// What the run's running tasks may still grow into (memory_reserved_bytes
	// is the sum over runs).
	MemorySetAside uint64 `json:"memory_set_aside_bytes,omitempty"`
	// The p90 of the job's recent clean tasks' average CPUs, once it has
	// enough: an unmeasured task is charged that (at least 1, at most the
	// budget) until its first reading.
	CPULearned float64 `json:"cpu_learned,omitempty"`
	// --disk-need, and the latest free space on the job's filesystem and
	// what running tasks with a need set aside there.
	DiskNeed     uint64  `json:"disk_need_bytes,omitempty"`
	DiskFree     *uint64 `json:"disk_free_bytes,omitempty"`
	DiskReserved uint64  `json:"disk_reserved_bytes,omitempty"`
	OutputDir    string  `json:"output_dir,omitempty"`
	Affinity     string  `json:"affinity,omitempty"`
	After        []int   `json:"after,omitempty"` // prerequisites still outstanding

	FirstStartMS int64 `json:"first_start_ms,omitempty"`
	jobStory
	jobDetail
}

// What a run runs, where, and how it failed: its run --name, the argv as
// submitted, its working directory, and the latest tasks that failed for
// good, oldest first, with how many more failed. The watch feed sends the
// name, command and directory once per connection.
type jobDetail struct {
	Name        string     `json:"name,omitempty"`
	Command     []string   `json:"command,omitempty"`
	Dir         string     `json:"dir,omitempty"`
	CommandMore int        `json:"command_more,omitempty"` // arguments left out to bound the reply
	Failures    []failure  `json:"failures,omitempty"`
	FailedMore  int        `json:"failed_more,omitempty"`
	Share       *shareView `json:"share,omitempty"` // set when held is "fair share"
}

func (s *server) jobDetail(j *pool.Job, bytes int) jobDetail {
	b := s.jobs[j]
	if b == nil {
		return jobDetail{}
	}
	d := jobDetail{Name: j.Name}
	if b.client != nil {
		d.Command, d.CommandMore = shownCommand(b.client.Args, bytes)
		d.Dir = b.client.Dir
	}
	d.Failures, d.FailedMore = b.failures, max(0, j.Failed-len(b.failures))
	return d
}

const commandBytes, watchCommandBytes = 4 << 10, 1 << 10

// The leading arguments that fit in a few KB, and how many were left out.
func shownCommand(args []string, bytes int) ([]string, int) {
	n := 0
	for i, a := range args {
		if n += len(a) + 1; n > bytes {
			return args[:i:i], len(args) - i
		}
	}
	return args, 0
}

type taskView struct {
	StartedMS int64         `json:"started_ms,omitempty"`
	Job       int           `json:"job"` // the run ID, by its v0.4 name
	Run       int           `json:"run"` // the same run ID
	Index     int           `json:"index"`
	Try       int           `json:"try"`
	PID       int           `json:"pid"`
	Seconds   float64       `json:"seconds"`
	CPU       float64       `json:"cpus"`
	Rebases   uint64        `json:"session_rebases,omitempty"`
	Misses    int           `json:"missed_samples,omitempty"`
	Pending   bool          `json:"pending"`
	Memory    uint64        `json:"memory_bytes,omitempty"`
	Resources *cgroup.Stats `json:"resources,omitempty"`
	Demand    *meter.Demand `json:"demand,omitempty"`
	group     *cgroup.Attempt
	probe     meter.Probe
	members   []int
}
type snapshot struct {
	// Always true from a pool. status --json without one prints only
	// "running": false and the client's version (idleStatus).
	Running        bool    `json:"running"`
	NowMS          int64   `json:"now_ms,omitempty"`
	Starts         *uint64 `json:"starts,omitempty"` // absent from older pools, zero in a fresh pool
	PoolVersion    string  `json:"pool_version,omitempty"`
	PoolStartedMS  int64   `json:"pool_started_ms,omitempty"` // when the pool started; in-place updates keep it
	ClientVersion  string  `json:"client_version,omitempty"`
	PoolRelease    string  `json:"pool_release,omitempty"`
	PendingRelease string  `json:"pending_release,omitempty"`
	Draining       bool    `json:"update_draining,omitempty"`
	UpdateError    string  `json:"update_error,omitempty"` // why the last handover was rolled back
	ClientRelease  string  `json:"client_release,omitempty"`

	Solo        *soloView         `json:"solo,omitempty"`
	PID         int               `json:"pid"`
	Automatic   bool              `json:"automatic"`
	Idle        string            `json:"idle"`
	Host        *meter.Host       `json:"host,omitempty"`
	CoreClasses []meter.CoreClass `json:"core_classes,omitempty"`
	Budget      int               `json:"budget"`
	BudgetAuto  bool              `json:"budget_automatic"`
	Capacity    cgroup.Capacity   `json:"capacity"`
	Accounting  string            `json:"accounting"`
	Fallback    string            `json:"cgroup_fallback,omitempty"`
	Resources   *cgroup.Stats     `json:"resources,omitempty"`
	Ancestors   []cgroup.Ancestor `json:"cpu_constraints,omitempty"`
	Balance     float64           `json:"balance"`
	Limit       int               `json:"max_live"`
	Interval    int64             `json:"sample_ms"`
	Pressure    bool              `json:"memory_pressure"`
	Memory      pressure.Reading  `json:"memory"`
	Disk        *diskView         `json:"disk,omitempty"`
	DiskReserve uint64            `json:"disk_reserve_bytes,omitempty"` // set --disk-reserve
	MemoryAge   int64             `json:"memory_state_ms"`
	// Memory new work can use, and what running tasks with a declared
	// need may still grow into.
	MemoryFree     *uint64 `json:"memory_free_bytes,omitempty"`
	MemoryReserved uint64  `json:"memory_reserved_bytes,omitempty"`
	// The run at the front of the memory queue, while any run waits for
	// memory (held "memory turn" or "memory need").
	MemoryTurn *memoryTurnView `json:"memory_turn,omitempty"`
	// Filesystems the pool can see with less free than the warning level.
	DiskLow   []diskLow `json:"disk_low,omitempty"`
	Warning   string    `json:"warning,omitempty"`
	Lingering int       `json:"lingering_groups,omitempty"` // attempt groups kept after cgroup.kill
	// Standing set --label limits, by label, kept until set to none.
	LabelLimits map[string]int `json:"label_limits,omitempty"`
	// Standing labels held lower by a waiting or running job's own
	// --max-label: the limit actually in force.
	LabelLowered map[string]int `json:"label_limits_lowered,omitempty"`
	// Standing set --project weights, the limit on a submitted weight, and
	// the percent of time ordinary work gets between solos. A pool before
	// v0.5 sends neither, and the client leaves them out too.
	ProjectWeights map[string]int `json:"project_weights,omitempty"`
	MaxWeight      int            `json:"max_weight,omitempty"`
	SoloGap        *int           `json:"solo_gap_pct,omitempty"`

	Jobs  []jobView  `json:"jobs"`
	Tasks []taskView `json:"tasks"`

	cpuView
}

// The terms admission uses, rounded like the balance so that
// available = min(balance, host_idle) and charge = budget - balance hold
// exactly in the published numbers.
type cpuView struct {
	Available   float64  `json:"available"`
	Charge      float64  `json:"charge"`
	HostIdle    *float64 `json:"host_idle,omitempty"` // absent when unread or with --host-idle=false
	CPULimit    string   `json:"cpu_limit,omitempty"` // "budget" or "host idle" while it holds starts
	DoneTotal   uint64   `json:"done_total"`          // tasks that exited 0 since this server started
	FailedTotal uint64   `json:"failed_total"`        // tasks that failed for good since then
}

func (s *server) cpuView() cpuView {
	p := s.pool
	balance := balanceValue(p.Free())
	v := cpuView{Available: balanceValue(p.Available()), Charge: roundAt(float64(p.Budget)-balance, 1e6),
		CPULimit: p.CPULimit(), DoneTotal: s.done, FailedTotal: s.failed}
	if idle, ok := p.HostIdle(); ok {
		idle = balanceValue(idle)
		v.HostIdle = &idle
	}
	return v
}

// memoryTurnView names the run at the front of the memory queue: its need,
// where the need comes from, and the largest need that fits now.
type memoryTurnView struct {
	Run    int    `json:"run"`
	Label  string `json:"label"`
	Name   string `json:"name,omitempty"`
	Need   uint64 `json:"need_bytes"`
	Source string `json:"source"`
	Fits   uint64 `json:"fits_bytes"`
	// What holds the front run itself when it is not its memory need, such
	// as disk space for a run with both needs: it keeps its memory turn.
	Held string `json:"held,omitempty"`
}

// memoryTurn is the front of the memory queue when held names a run held
// for memory, else nil.
func (s *server) memoryTurn(held []string) *memoryTurnView {
	if !slices.Contains(held, pool.MemoryTurn) && !slices.Contains(held, pool.MemoryNeed) {
		return nil
	}
	j := s.pool.MemoryFront()
	if j == nil {
		return nil
	}
	need, source := j.NeedSource()
	v := &memoryTurnView{Run: j.ID, Label: j.Label, Name: j.Name, Need: need, Source: source, Fits: s.pool.MemoryFits()}
	if why := s.pool.JobBlocked(j); why != pool.MemoryNeed {
		v.Held = why
	}
	return v
}

func view(j *pool.Job) jobView {
	need, from := j.NeedSource()
	v := jobView{Solo: j.Solo, ID: j.ID, Label: j.Label, Weight: j.Weight, Total: j.Count,
		Waiting: j.Waiting(), Running: j.Running, Done: j.Done, Failed: j.Failed, Cancelled: withdrawn(j), HandedOff: j.HandedOff, Held: j.Blocked(),
		MemoryNeed: need, MemoryNeedSource: from, DiskNeed: j.DiskNeed}
	if c, n := j.LearnedCPU(); n >= pool.MinSamples {
		v.CPULearned = roundAt(c, 100)
	}
	if j.Asked != j.Weight {
		v.RequestedWeight = j.Asked
	}
	return v
}

func durationText(d time.Duration) string {
	label := d.String()
	if d > 0 && d%time.Minute == 0 {
		label = strings.TrimSuffix(label, "0s")
		if d%time.Hour == 0 {
			label = strings.TrimSuffix(label, "0m")
		}
	}
	return label
}

func (s *server) jobView(j *pool.Job, now time.Time) jobView {
	row := view(j)
	if free, aside, ok := s.pool.FreeSpace(j); ok && j.DiskNeed > 0 {
		row.DiskFree, row.DiskReserved = &free, aside
	}
	if row.Waiting > 0 {
		row.Held = s.pool.JobBlocked(j)
		if row.Held == "" {
			row.Held = s.pool.Blocked()
		}
		if row.Held == pool.DiskWait {
			ms := int64(0)
			if t := s.disk.waits[j]; !t.IsZero() {
				ms = max(0, now.Sub(t).Milliseconds())
			}
			row.DiskWaitMS = &ms
		}
	}
	return row
}

func (s *server) status() *snapshot {
	p := s.pool
	now := time.Now()
	starts, gap := s.starts, p.SoloGap()
	v := &snapshot{
		Running: true, NowMS: now.UnixMilli(), Starts: &starts,
		PoolVersion: buildVersion(), PoolRelease: releaseTag, PoolStartedMS: s.began.UnixMilli(),
		PendingRelease: s.upgrade.Release, UpdateError: s.updateError,
		Solo: s.soloStatus(), PID: os.Getpid(), Automatic: s.cfg.limit == 0, Idle: durationText(s.cfg.idle),
		Host: s.host, Budget: p.Budget, Balance: p.Free(), cpuView: s.cpuView(), Limit: p.MaxLive,
		BudgetAuto: s.cfg.autoCPUs, Capacity: s.capacity,
		Interval: p.Period.Milliseconds(), Pressure: p.Guarded(), Memory: s.memory,
		Jobs: []jobView{}, Tasks: []taskView{}, LabelLimits: p.StandingLimits(),
		ProjectWeights: p.ProjectWeights(), MaxWeight: p.MaxWeight(), SoloGap: &gap,
	}
	for label, n := range v.LabelLimits {
		if in := p.LabelLimit(label); in < n {
			if v.LabelLowered == nil {
				v.LabelLowered = make(map[string]int)
			}
			v.LabelLowered[label] = in
		}
	}
	v.Accounting, v.Fallback = s.groups.Accounting()
	v.CoreClasses = s.coreClasses
	if !s.memorySince.IsZero() {
		v.MemoryAge = now.Sub(s.memorySince).Milliseconds()
	}
	if free, ok := p.FreeMemory(); ok {
		v.MemoryFree, v.MemoryReserved = &free, p.ReservedMemory()
	}
	book, turns := s.storyBook(now), s.turns()
	aside := p.SetAsideMemory()
	var held []string
	for _, j := range p.Jobs {
		row := s.jobView(j, now)
		var share *shareView
		row.Held, share = turns.hold(j, row.Held)
		row.MaxLabel = p.LabelLimit(j.Label)
		row.WeightSource = weightSource(v.ProjectWeights[j.Project], j.Weight, row.RequestedWeight, v.MaxWeight)
		if row.MemoryNeed > 0 {
			row.MemoryP90, row.MemorySamples = j.Learned()
		}
		row.MemorySetAside = aside[j]
		held = append(held, row.Held)
		row.After = j.AfterIDs()
		row.jobStory = s.story(j, row.Held, book)
		row.jobDetail = s.jobDetail(j, commandBytes)
		row.Share = share
		if b := s.jobs[j]; b != nil {
			row.SubmittedMS, row.FirstStartMS = b.submittedMS, b.firstStartMS
			row.MemoryMax = b.client.MemoryMax
			row.OutputDir = b.client.outputDir
			row.Affinity = b.client.Affinity
			row.OkExits = b.okExits
		}
		v.Jobs = append(v.Jobs, row)
	}
	v.MemoryTurn = s.memoryTurn(held)
	v.DiskLow = s.lowDisk.current()
	v.Disk = s.diskView(now, v.Jobs)
	v.DiskReserve = s.cfg.diskReserve
	var stale, fallback int
	for t, r := range s.procs {
		if t.Misses > 0 {
			stale++
		}
		if t.Misses >= 3 {
			fallback++
		}
		v.Tasks = append(v.Tasks, taskView{
			Job: t.Job.ID, Run: t.Job.ID, Index: t.Index, Try: t.Try, PID: r.pid,
			StartedMS: t.Started.UnixMilli(), Seconds: now.Sub(t.Started).Seconds(), CPU: t.Rate,
			Rebases: r.session.Rebases, Misses: t.Misses, Pending: t.Pending, Memory: t.Memory, group: r.group, Demand: r.demand,
			probe: r.probe, members: r.members,
		})
	}
	if stale > 0 {
		v.Warning = fmt.Sprintf("Incomplete CPU readings for %d live task(s)", stale)
		if s.scanErr != nil {
			v.Warning += " (" + s.scanErr.Error() + ")"
		}
		if fallback > 0 {
			v.Warning += fmt.Sprintf(", one-token fallback active for %d", fallback)
		}
	}
	if v.Lingering = s.groups.Lingering(); v.Lingering > 0 {
		if v.Warning != "" {
			v.Warning += ". "
		}
		v.Warning += fmt.Sprintf("%d attempt group(s) still hold processes after their tasks ended, likely in uninterruptible I/O", v.Lingering)
	}
	sort.Slice(v.Tasks, func(i, j int) bool { return v.Tasks[i].PID < v.Tasks[j].PID })
	return v
}

// Enrich the immutable snapshot on the connection goroutine. A task can
// finish before these optional diagnostic reads, so fields may be absent.
func (v *snapshot) diagnostics(groups *cgroup.Manager) {
	v.Resources, v.Ancestors = groups.Diagnostics()
	for i := range v.Tasks {
		t := &v.Tasks[i]
		t.Resources = t.group.Stats()
		if t.probe != nil && t.Misses == 0 {
			ids := t.members
			if t.group != nil {
				ids = t.group.PIDs()
			}
			if len(ids) != 0 {
				t.Demand = t.probe(ids)
			}
		}
	}
}

func (v *snapshot) write(w io.Writer) {
	fmt.Fprintf(w, "CPU balance %s of %d   •   %d/%d tasks live   •   %d ms sample\n", balanceText(v.Balance), v.Budget, len(v.Tasks), v.Limit, v.Interval)
	mode := "fixed"
	if v.Automatic {
		mode = "automatic"
	}
	idle := v.Idle
	if idle == "0s" {
		idle = "never"
	}
	fmt.Fprintf(w, "Pool PID %d   •   %s live limit   •   idle exit %s\n", v.PID, mode, idle)
	if v.Accounting == "cgroup-v2" {
		fmt.Fprintln(w, "Linux cgroup v2   •   project CPU weights active")
	} else if v.Fallback != "" {
		fmt.Fprintf(w, "Session accounting   •   %s\n", v.Fallback)
	}
	if c := v.Capacity; c.Quota > 0 {
		fmt.Fprintf(w, "Linux quota %s CPUs   •   %s   •   automatic budget %d\n", number(c.Quota), c.QuotaSource, c.Automatic)
	}
	if v.Capacity.Incomplete {
		fmt.Fprintln(w, "Some CPU limits could not be read.")
	}
	if r := v.Resources; r != nil {
		if r.Throttle != nil && r.Throttle.Throttled > 0 {
			fmt.Fprintf(w, "Pool throttled in %d of %d CPU periods\n", r.Throttle.Throttled, r.Throttle.Periods)
		}
		if r.MemoryHigh != nil {
			fmt.Fprintf(w, "Pool memory.high %d bytes   •   %d high events\n", *r.MemoryHigh, r.MemoryEvents["high"])
		}
	}
	if v.Draining {
		fmt.Fprintln(w, "Updating to", v.PendingRelease, "• new submissions waiting outside the pool while accepted runs finish")
	} else if v.PendingRelease != "" {
		fmt.Fprintln(w, "Update pending • switching to", v.PendingRelease, "when idle")
	}
	if v.UpdateError != "" {
		fmt.Fprintln(w, "Last update rolled back •", v.UpdateError)
	}
	if v.Solo != nil {
		fmt.Fprintln(w, v.Solo.message())
	}
	if h := v.Host; h != nil {
		fmt.Fprintf(w, "Host  %s busy   •   %s idle   •   %d logical CPUs", decimal(h.Busy), decimal(h.Idle), h.CPUs)
		if h.Runnable != nil {
			fmt.Fprintf(w, "   •   %.0f threads running or waiting", *h.Runnable)
		}
		fmt.Fprintln(w)
	}
	if v.HostIdle != nil && *v.HostIdle < v.Balance {
		// Name outside programs only when the host is busier than Ripsaw's own
		// charge: a pool full of its own work, or tasks just started and not
		// yet in the reading, also leave the host with less idle than the balance.
		outside := ""
		if h := v.Host; h != nil && h.Busy-v.Charge >= 1 {
			outside = fmt.Sprintf(" (programs outside Ripsaw use about %s)", decimal(h.Busy-v.Charge))
		}
		fmt.Fprintf(w, "Available %s, limited by host idle CPUs%s\n", balanceText(v.Available), outside)
	}
	if v.MemoryFree != nil && slices.ContainsFunc(v.Jobs, func(j jobView) bool { return j.MemoryNeed > 0 }) {
		fmt.Fprintf(w, "Memory  %s free   •   %s set aside for running tasks to grow into\n", bytesText(*v.MemoryFree), bytesText(v.MemoryReserved))
	}
	if needs := needsText(v.Jobs); needs != "" {
		fmt.Fprintln(w, "Memory needs  "+needs)
	}
	if t := v.MemoryTurn; t != nil {
		name := ""
		if t.Name != "" {
			name = fmt.Sprintf(" %q", t.Name)
		}
		held := ""
		if t.Held != "" {
			held = ", itself held by " + heldText(t.Held)
		}
		fmt.Fprintf(w, "Memory turn  run %d %s%s needs %s (%s)%s   •   %s fits now\n", t.Run, t.Label, name, bytesText(t.Need), t.Source, held, bytesText(t.Fits))
		if aside := asideText(v.Jobs); aside != "" {
			fmt.Fprintln(w, "Set aside  "+aside)
		}
	}
	if cpus := learnedCPUText(v.Jobs, v.Budget); cpus != "" {
		fmt.Fprintln(w, "Learned CPU  "+cpus)
	}
	if v.Memory.State != "" && v.Memory.State != pressure.Normal {
		fmt.Fprintf(w, "Memory %s for %ss", v.Memory.State, decimal(float64(v.MemoryAge)/1000))
		value := "unavailable"
		if v.Memory.Value != nil {
			value = decimal(*v.Memory.Value)
		}
		if v.Memory.Minute != nil {
			value += ", " + decimal(*v.Memory.Minute)
		}
		if v.Memory.OOMScope != "" {
			fmt.Fprintf(w, " (%s out of memory)", v.Memory.OOMScope)
		} else if v.Memory.Cause != "" {
			fmt.Fprintf(w, " (%s)", v.Memory.Cause)
		}
		fmt.Fprintf(w, "   •   %s %s   •   guard at %d\n", v.Memory.Source, value, v.Memory.Threshold)
		switch {
		case v.Pressure && v.Memory.State == pressure.Unknown:
			fmt.Fprintln(w, "Last high reading still applies. Waiting for a lower reading or an empty pool.")
		case v.Pressure:
			fmt.Fprintln(w, "Additional starts wait for a lower reading or an empty pool.")
		case v.Automatic:
			fmt.Fprintln(w, "Ordinary starts allowed. Extra slots require a normal memory reading.")
		}
	}
	if v.Disk != nil {
		v.Disk.print(w)
	}
	if v.DiskReserve > 0 {
		fmt.Fprintf(w, "Disk reserve  %s kept free beyond each --disk-need\n", bytesText(v.DiskReserve))
	}
	for _, d := range v.DiskLow {
		fmt.Fprintf(w, "Low disk  %s has %s free, below %s\n", d.Mount, bytesText(d.Free), bytesText(d.Threshold))
	}
	if len(v.LabelLimits) > 0 {
		var limits []string
		for _, label := range slices.Sorted(maps.Keys(v.LabelLimits)) {
			if in, ok := v.LabelLowered[label]; ok {
				limits = append(limits, fmt.Sprintf("%s %d (set %d, a run's --max-job is %d)", label, in, v.LabelLimits[label], in))
			} else {
				limits = append(limits, fmt.Sprintf("%s %d", label, v.LabelLimits[label]))
			}
		}
		fmt.Fprintln(w, "Job limits  "+strings.Join(limits, "   •   "))
	}
	if weights := weightsText(v); weights != "" {
		fmt.Fprintln(w, "Project weights  "+weights)
	}
	if v.Warning != "" {
		fmt.Fprintln(w, v.Warning)
	}
	if len(v.Jobs) == 0 {
		return
	}
	tw := tabwriter.NewWriter(w, 0, 0, 3, ' ', 0)
	// A NAME column only when a run has a run --name.
	named := slices.ContainsFunc(v.Jobs, func(j jobView) bool { return j.Name != "" })
	if named {
		fmt.Fprintln(tw, "RUN\tJOB\tNAME\tWAITING\tLIVE\tDONE\tFAILED\tHELD BY")
	} else {
		fmt.Fprintln(tw, "RUN\tJOB\tWAITING\tLIVE\tDONE\tFAILED\tHELD BY")
	}
	for _, j := range v.Jobs {
		if j.Solo {
			j.Label += " [SOLO]"
		}
		j.Held = heldText(j.Held)
		if j.Held == pool.Interlude && v.Solo != nil && v.Solo.InterludeMS > 0 {
			j.Held += " (" + v.Solo.left() + " left)"
		}
		if j.Held == "cpu" && v.CPULimit != "" {
			j.Held += " (" + v.CPULimit + ")"
		}
		if j.Share != nil {
			j.Held += " (" + j.Share.ShareProject + "'s turn)"
		}
		if j.DiskWaitMS != nil {
			j.Held += fmt.Sprintf(" for %s", time.Duration(*j.DiskWaitMS)*time.Millisecond)
		}
		if j.Held == pool.DiskSpace && j.DiskFree != nil {
			j.Held += fmt.Sprintf(" (%s each, %s free, %s set aside)", bytesText(j.DiskNeed), bytesText(*j.DiskFree), bytesText(j.DiskReserved))
		}
		if j.HandedOff > 0 {
			j.Held = strings.TrimPrefix(j.Held+fmt.Sprintf(", %d handed off", j.HandedOff), ", ")
		}
		if named {
			fmt.Fprintf(tw, "%d\t%s\t%s\t%d\t%d\t%d\t%d\t%s\n", j.ID, j.Label, cmp.Or(j.Name, "-"), j.Waiting, j.Running, j.Done, j.Failed, j.Held)
		} else {
			fmt.Fprintf(tw, "%d\t%s\t%d\t%d\t%d\t%d\t%s\n", j.ID, j.Label, j.Waiting, j.Running, j.Done, j.Failed, j.Held)
		}
	}
	tw.Flush()
	if len(v.Tasks) == 0 {
		return
	}
	fmt.Fprintln(tw, "RUN\tTASK\tTRY\tPID\tAGE\tLATEST CPU")
	for _, t := range v.Tasks {
		reading := decimal(t.CPU)
		if t.Pending {
			reading = "starting (" + decimal(max(1, t.CPU)) + ")"
		}
		if t.Misses >= 3 {
			reading = "estimate (1)"
		} else if t.Misses > 0 {
			reading += " (stale)"
		}
		if d := t.Demand; d != nil {
			reading += fmt.Sprintf("   •   ~%s runnable, ~%s waiting for CPU (%d ms)", decimal(d.Runnable), decimal(d.Waiting), d.IntervalMS)
			if d.Partial {
				reading += " (partial)"
			}
		}
		fmt.Fprintf(tw, "%d\t%d\t%d\t%d\t%ss\t%s\n", t.Job, t.Index, t.Try, t.PID, decimal(t.Seconds), reading)
	}
	tw.Flush()
}

// heldText is a hold reason in the words people read. JSON keeps the v0.4
// values ("label limit", "job limit", "after job N", "solo job N") through
// v0.5.x, since scripts and older apps match them.
func heldText(held string) string {
	switch {
	case held == "label limit":
		return "job limit"
	case held == "job limit":
		return "run limit"
	case held == "waiting for ordinary jobs":
		return "waiting for ordinary runs"
	case strings.HasPrefix(held, "after job "):
		return "after run " + held[len("after job "):]
	case strings.HasPrefix(held, "solo job "):
		return "solo run " + held[len("solo job "):]
	}
	return held
}

// fillOlder fills what a pool before v0.5 does not send: each task's run,
// the same ID as its job.
func (v *snapshot) fillOlder() {
	for i := range v.Tasks {
		v.Tasks[i].Run = cmp.Or(v.Tasks[i].Run, v.Tasks[i].Job)
	}
}

// needsText names each job's memory need in force and where it comes from.
func needsText(jobs []jobView) string {
	var out []string
	for _, j := range jobs {
		if j.MemoryNeed == 0 {
			continue
		}
		text := fmt.Sprintf("%s %s (%s)", j.Label, bytesText(j.MemoryNeed), j.MemoryNeedSource)
		switch j.MemoryNeedSource {
		case "": // a pool before v0.5
			text = fmt.Sprintf("%s %s", j.Label, bytesText(j.MemoryNeed))
		case "learned":
			text = fmt.Sprintf("%s %s (learned p90 %s from %s)", j.Label, bytesText(j.MemoryNeed), bytesText(j.MemoryP90), count(j.MemorySamples, "task"))
		}
		if !slices.Contains(out, text) {
			out = append(out, text)
		}
	}
	return capped(out)
}

// shownItems is how many entries a status line lists before "+N more".
const shownItems = 5

// capped joins the first shownItems entries and counts the rest: on pup
// the Memory needs line listed 90 per-case jobs.
func capped(items []string) string {
	if len(items) > shownItems {
		items = append(items[:shownItems:shownItems], fmt.Sprintf("+%d more", len(items)-shownItems))
	}
	return strings.Join(items, "   •   ")
}

// asideText breaks down the memory set aside by job, largest first: what
// its running tasks may still grow into (these sum to the reservation), of
// how many tasks × the need of each, its source, and beside a pinned or
// declared need the job's learned p90, so an over-pin shows.
func asideText(jobs []jobView) string {
	type part struct {
		label, source string
		need, p90     uint64
		aside         uint64
		samples, n    int
	}
	var parts []*part
	for _, j := range jobs {
		if j.Running == 0 || j.MemoryNeed == 0 || j.MemorySetAside == 0 {
			continue
		}
		i := slices.IndexFunc(parts, func(p *part) bool {
			return p.label == j.Label && p.need == j.MemoryNeed && p.source == j.MemoryNeedSource
		})
		if i < 0 {
			parts = append(parts, &part{label: j.Label, source: j.MemoryNeedSource, need: j.MemoryNeed})
			i = len(parts) - 1
		}
		parts[i].n += j.Running
		parts[i].aside += j.MemorySetAside
		if j.MemorySamples > parts[i].samples {
			parts[i].p90, parts[i].samples = j.MemoryP90, j.MemorySamples
		}
	}
	slices.SortStableFunc(parts, func(a, b *part) int {
		return cmp.Compare(b.aside, a.aside)
	})
	var out []string
	for _, p := range parts {
		from := p.source
		if (from == "pinned" || from == "declared") && p.samples > 0 {
			from += fmt.Sprintf(", learned p90 %s of %s", bytesText(p.p90), count(p.samples, "task"))
		}
		text := fmt.Sprintf("%s %s of %d × %s", p.label, bytesText(p.aside), p.n, bytesText(p.need))
		if from != "" {
			text += " (" + from + ")"
		}
		out = append(out, text)
	}
	return capped(out)
}

// learnedCPUText names each job whose unmeasured tasks are charged more
// than one CPU, by what its recent tasks used.
func learnedCPUText(jobs []jobView, budget int) string {
	var out []string
	for _, j := range jobs {
		text := fmt.Sprintf("%s %s", j.Label, decimal(j.CPULearned))
		if j.CPULearned > float64(budget) && budget > 0 {
			text += fmt.Sprintf(" (charged %d)", budget)
		}
		if j.CPULearned > 1 && !slices.Contains(out, text) {
			out = append(out, text)
		}
	}
	return capped(out)
}

// weightsText names the standing project weights and the projects whose
// submitted weight was clamped to --max-weight.
func weightsText(v *snapshot) string {
	var out []string
	for _, name := range slices.Sorted(maps.Keys(v.ProjectWeights)) {
		out = append(out, fmt.Sprintf("%s %d (set)", name, v.ProjectWeights[name]))
	}
	asked := map[string]int{}
	for _, j := range v.Jobs {
		project, _, _ := strings.Cut(j.Label, ":")
		if _, set := v.ProjectWeights[project]; !set && j.RequestedWeight > j.Weight && j.Weight == v.MaxWeight {
			asked[project] = max(asked[project], j.RequestedWeight)
		}
	}
	for _, name := range slices.Sorted(maps.Keys(asked)) {
		out = append(out, fmt.Sprintf("%s %d (asked %d, --max-weight %d)", name, v.MaxWeight, asked[name], v.MaxWeight))
	}
	return strings.Join(out, "   •   ")
}
