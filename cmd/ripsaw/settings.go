package main

import (
	"errors"
	"flag"
	"fmt"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/shreeve/ripsaw/internal/cgroup"
	"github.com/shreeve/ripsaw/internal/pool"
)

// A plain number is bytes. Suffixes count by 1024: 6G, 6GB and 6GiB agree.
func memorySize(raw string) (int64, error) {
	s := strings.ToUpper(raw)
	if t, ok := strings.CutSuffix(s, "B"); ok { // 6GB, as status prints it
		t = strings.TrimSuffix(t, "I")
		if t == "" || !strings.Contains("KMGT", t[len(t)-1:]) {
			t = "" // refused below
		}
		s = t
	}
	shift := 0
	if len(s) > 0 {
		if i := strings.IndexByte("KMGT", s[len(s)-1]); i >= 0 {
			shift = 10 * (i + 1)
			s = s[:len(s)-1]
		}
	}
	n, err := strconv.ParseUint(s, 10, 63-shift)
	if err != nil || n == 0 {
		return 0, errors.New("expected a positive byte count, optionally followed by K, M, G or T")
	}
	return int64(n) << shift, nil
}

// Send only fields the caller supplied. Each request is applied to the
// current settings by the scheduler, so concurrent edits cannot overwrite
// unrelated fields with client defaults.
type changes struct {
	CPUs, Max    *int
	AutoCPUs     bool
	Sample, Idle *time.Duration
	Disk         *string
	DiskReserve  *uint64 `json:",omitempty"` // bytes, zero restores the default
	// One outstanding run (request ID) or job (request Spec.Label). The
	// field names are the wire's and keep their v0.4 names.
	JobMax    *int    `json:",omitempty"`
	JobNeed   *uint64 `json:",omitempty"` // bytes, zero removes it
	JobPinned bool    `json:",omitempty"` // the need ends with !, so learning does not replace it
	LabelMax  *int    `json:",omitempty"`
	// The highest RIPSAW_INDEX a run may still start (set --run --last).
	JobLast *int `json:",omitempty"`
	// One project's standing weight (request Spec.Project), zero removes it.
	ProjectWeight *int `json:",omitempty"`
	// Pool policy kept across restarts in the pool's state file.
	MaxWeight *int `json:",omitempty"`
	SoloGap   *int `json:",omitempty"` // percent
}

// weights reports changes an older pool does not know.
func (d changes) weights() bool {
	return d.ProjectWeight != nil || d.MaxWeight != nil || d.SoloGap != nil || d.JobPinned
}

// needSize reads a memory need, pinned by a trailing !.
func needSize(raw string) (uint64, bool, error) {
	raw, pinned := strings.CutSuffix(raw, "!")
	n, err := memorySize(raw)
	return uint64(n), pinned, err
}

func defaults() config {
	return config{disk: "observe", budget: min(runtime.NumCPU(), runtime.GOMAXPROCS(0)), autoCPUs: true, hostIdle: true, period: 100 * time.Millisecond}
}

func (s *server) refreshLimits() {
	s.lastLimits = time.Now()
	s.applyCapacity(s.groups.Capacity())
}

func (s *server) applyCapacity(next cgroup.Capacity) {
	// A failed read is not evidence that a quota was lifted.
	if next.Incomplete && s.capacity.Automatic > 0 && next.Automatic > s.capacity.Automatic {
		s.capacity.Incomplete = true
		return
	}
	s.capacity = next
	if s.cfg.autoCPUs && next.Automatic != s.cfg.budget {
		s.cfg.budget = next.Automatic
		s.pool.Configure(s.cfg.budget, s.cfg.limit, s.cfg.period)
	}
}

func (cfg config) apply(delta changes, affinity int) (config, error) {
	if delta.AutoCPUs && delta.CPUs != nil {
		return config{}, errors.New("conflicting CPU budgets")
	}
	if delta.AutoCPUs {
		cfg.autoCPUs = true
	}
	if delta.CPUs != nil {
		cfg.budget = *delta.CPUs
		cfg.autoCPUs = false
	}
	if delta.Max != nil {
		cfg.limit = *delta.Max
	}
	if delta.Sample != nil {
		cfg.period = *delta.Sample
	}
	if delta.Idle != nil {
		cfg.idle = *delta.Idle
	}
	if delta.DiskReserve != nil {
		cfg.diskReserve = *delta.DiskReserve
	}
	if delta.Disk != nil {
		switch *delta.Disk {
		case "auto", "observe", "off":
			cfg.disk = *delta.Disk
		default:
			return config{}, errors.New("--disk must be auto, observe or off")
		}
	}
	ceiling := max(runtime.NumCPU(), affinity)
	switch {
	case delta.CPUs != nil && (cfg.budget < 1 || cfg.budget > ceiling):
		return config{}, fmt.Errorf("--cpus must be between 1 and %d", ceiling)
	case cfg.limit < 0:
		return config{}, errors.New("--max must be positive or 0 for automatic")
	case cfg.period < 10*time.Millisecond || cfg.period > time.Second || cfg.period%time.Millisecond != 0:
		return config{}, errors.New("--sample must be 10 to 1000 whole milliseconds")
	case cfg.idle < 0:
		return config{}, errors.New("--idle cannot be negative")
	}
	return cfg, nil
}

func settings(f *flag.FlagSet, args []string, r *request, asJSON *bool) (config, int) {
	cfg := defaults()
	var values config
	f.Func("cpus", "CPU budget (whole number or auto)", func(raw string) error {
		r.Changes.AutoCPUs = raw == "auto"
		if r.Changes.AutoCPUs {
			return nil
		}
		n, err := strconv.ParseInt(raw, 0, strconv.IntSize)
		if err != nil {
			return errors.New("expected a whole number or auto")
		}
		values.budget = int(n)
		return nil
	})
	diskHelp := "disk policy (auto, observe, off)"
	if r.Op == "serve" {
		diskHelp += "; default auto, or observe for an isolated pool (RIPSAW_HOME) or a bad config file"
	}
	f.StringVar(&values.disk, "disk", "", diskHelp)
	f.Func("disk-reserve", "free space kept beyond every --disk-need, e.g. 15G (none for the default 2G); kept across restarts", func(raw string) error {
		if raw == "none" || raw == "0" {
			values.diskReserve = 0
			return nil
		}
		n, err := memorySize(raw)
		if err == nil && n > pool.MaxDiskNeed {
			err = errors.New("at most 1024T")
		}
		values.diskReserve = uint64(n)
		return err
	})
	none := false
	limit := func(dst *int) func(string) error {
		return func(raw string) error {
			if raw == "none" {
				none, *dst = true, 0
				return nil
			}
			n, err := strconv.ParseInt(raw, 0, strconv.IntSize)
			if err != nil || n < 0 {
				return errors.New("expected a whole number, or none with --run or --job")
			}
			*dst = int(n)
			return nil
		}
	}
	maxHelp := "live command ceiling (0 for automatic)"
	if r.Op == "set" {
		maxHelp += "; with --run, that run's --max (0 or none removes it)"
	}
	f.Func("max", maxHelp, limit(&values.limit))
	var run, labelLimit, weight, maxWeight, soloGap, last int
	var label, project string
	var need uint64
	var pinned, aliased bool
	// Each of --run, --job and --label names the one run or job to change.
	var targets []string
	target := func(t string) {
		if !slices.Contains(targets, t) {
			targets = append(targets, t)
		}
	}
	// A run ID has no leading zero: before v0.5, set --job read 010 as
	// octal, run 8.
	runID := func(raw string) (int, error) {
		n, err := strconv.Atoi(raw)
		if err != nil || n <= 0 || raw[0] == '0' {
			return 0, errors.New("expected a positive run ID without leading zeros")
		}
		target("run " + raw)
		return n, nil
	}
	jobName := func(raw string) error {
		if !validJob(raw) {
			return errors.New("expected a project:name job")
		}
		label = raw
		target("job " + raw)
		return nil
	}
	if r.Op == "set" {
		f.Func("run", "change --max or --memory-need of this outstanding run", func(raw string) (err error) {
			run, err = runID(raw)
			return err
		})
		// --job takes a job name, or as before v0.5 a run ID: all digits
		// is a run ID. --label and --max-label are the names before v0.5.
		f.Func("job", "set a standing --max-job for this job (project:name), kept for later runs", func(raw string) (err error) {
			if raw != "" && strings.Trim(raw, "0123456789") == "" {
				run, err = runID(raw)
				aliased = true
				return err
			}
			return jobName(raw)
		})
		f.Func("memory-need", "with --run, that run's --memory-need, e.g. 2G, or 2G! to pin it (0 or none removes it)", func(raw string) error {
			if raw == "none" || raw == "0" {
				need, pinned = 0, false
				return nil
			}
			var err error
			need, pinned, err = needSize(raw)
			return err
		})
		f.Func("last", "with --run, start no task whose RIPSAW_INDEX is above this, so the rest can run elsewhere; prints the handoff flags", func(raw string) error {
			n, err := strconv.Atoi(raw)
			if err != nil || n < 0 {
				return errors.New("expected a RIPSAW_INDEX, 0 or more")
			}
			last = n
			return nil
		})
		f.Func("label", "old name for --job NAME", jobName)
		for _, name := range []string{"max-job", "max-label"} {
			f.Func(name, "with --job, the new limit (0 or none removes it)", limit(&labelLimit))
		}
		f.StringVar(&project, "project", "", "set a standing weight for this project, applied at once and kept across restarts")
		f.Func("weight", "with --project, its weight, beating any run --weight (none returns it to the submissions)", func(raw string) error {
			if raw == "none" {
				weight = 0
				return nil
			}
			n, err := strconv.Atoi(raw)
			if err != nil || n < 1 || n > pool.WeightLimit {
				return fmt.Errorf("expected a weight from 1 to %d, or none", pool.WeightLimit)
			}
			weight = n
			return nil
		})
		f.Func("max-weight", fmt.Sprintf("the most weight a run --weight gets (default %d); kept across restarts", pool.DefaultMaxWeight), func(raw string) error {
			n, err := strconv.Atoi(raw)
			if err != nil || n < 1 || n > pool.WeightLimit {
				return fmt.Errorf("expected a weight from 1 to %d", pool.WeightLimit)
			}
			maxWeight = n
			return nil
		})
		f.Func("solo-gap", fmt.Sprintf("percent of the time ordinary work gets between solos (default %d, 0 for one start per waiting run); kept across restarts", pool.DefaultSoloGap), func(raw string) error {
			n, err := strconv.Atoi(strings.TrimSuffix(raw, "%"))
			if err != nil || n < 0 || n > pool.MaxSoloGap {
				return fmt.Errorf("expected a percentage from 0 to %d", pool.MaxSoloGap)
			}
			soloGap = n
			return nil
		})
	}
	f.DurationVar(&values.period, "sample", 0, "CPU measurement interval (10ms to 1s)")
	f.DurationVar(&values.idle, "idle", 0, "exit after this much idle time (0 for never)")
	if r.Op == "serve" {
		f.IntVar(&values.limit, "max-live", 0, "alias for --max")
		f.BoolVar(&cfg.trace, "trace", false, "write admission events to stderr")
		f.BoolVar(&cfg.hostIdle, "host-idle", true, "never count more CPUs available than the host has idle")
		f.StringVar(&cfg.groups.Mode, "cgroup", "auto", "Linux cgroup v2 mode (auto, required, off)")
		f.Float64Var(&cfg.groups.CPUMax, "cpu-max", 0, "Linux CPU bandwidth ceiling across all workers, e.g. 1.5 (0 for none)")
		f.Int64Var(&cfg.groups.MemoryHigh, "memory-high", 0, "Linux memory.high in bytes across all workers (0 for none)")
	} else {
		f.BoolVar(asJSON, "json", false, "print machine-readable status")
		hideAliases(f, "", "label", "max-label")
	}
	if code := parse(f, args); code >= 0 {
		return cfg, code
	}
	if f.NArg() != 0 {
		return cfg, fail(2, "unexpected arguments")
	}
	if err := cfg.groups.Validate(); err != nil {
		return cfg, fail(2, err)
	}
	if len(targets) > 1 {
		return cfg, fail(2, fmt.Sprintf("set names %s: change one run or job at a time", strings.Join(targets, " and ")))
	}
	var seen []string
	f.Visit(func(opt *flag.Flag) {
		// Old names count as the new ones. --job with a run ID is --run.
		name := opt.Name
		switch {
		case name == "job" && aliased:
			name = "run"
		case name == "label":
			name = "job"
		case name == "max-label":
			name = "max-job"
		}
		if name != "json" && !slices.Contains(seen, name) {
			seen = append(seen, name)
		}
		switch opt.Name {
		case "cpus":
			if !r.Changes.AutoCPUs {
				r.Changes.CPUs = &values.budget
			}
		case "max", "max-live":
			r.Changes.Max = &values.limit
		case "disk":
			r.Changes.Disk = &values.disk
		case "disk-reserve":
			r.Changes.DiskReserve = &values.diskReserve
		case "sample":
			r.Changes.Sample = &values.period
		case "idle":
			r.Changes.Idle = &values.idle
		case "max-weight":
			r.Changes.MaxWeight = &maxWeight
		case "solo-gap":
			r.Changes.SoloGap = &soloGap
		}
	})
	// One run, job or project at a time, never mixed with pool settings.
	switch {
	case run != 0 || label != "" || project != "":
		want := []string{"run", "max", "memory-need"}
		if label != "" {
			want = []string{"job", "max-job"}
		}
		if project != "" {
			want = []string{"project", "weight"}
		}
		if slices.Contains(seen, "last") {
			want = []string{"run", "last"}
		}
		other := slices.ContainsFunc(seen, func(name string) bool { return !slices.Contains(want, name) })
		if other || len(seen) < 2 || !slices.Contains(seen, want[0]) {
			if label != "" && slices.Contains(seen, "max") {
				return cfg, fail(2, "a job's limit is --max-job: set --job "+label+" --max-job N. --max with --run RUN limits one run")
			}
			if slices.Contains(seen, "last") {
				return cfg, fail(2, "use set --run RUN --last K on its own")
			}
			return cfg, fail(2, "use set --run RUN with --max N, --memory-need SIZE or both, set --run RUN --last K, set --job project:name --max-job N, or set --project P --weight N")
		}
		if project != "" {
			r.Spec.Project, r.Changes = project, changes{ProjectWeight: &weight}
			return cfg, -1
		}
		if run == 0 {
			r.Spec.Label, r.Changes = label, changes{LabelMax: &labelLimit}
			return cfg, -1
		}
		r.ID, r.Changes = run, changes{}
		if slices.Contains(seen, "last") {
			r.Changes.JobLast = &last
			return cfg, -1
		}
		if slices.Contains(seen, "max") {
			r.Changes.JobMax = &values.limit
		}
		if slices.Contains(seen, "memory-need") {
			if need > pool.MaxMemoryNeed {
				return cfg, fail(2, "--memory-need is at most 1024T")
			}
			r.Changes.JobNeed, r.Changes.JobPinned = &need, pinned
		}
		return cfg, -1
	case none || slices.Contains(seen, "max-job"):
		return cfg, fail(2, "none and --max-job need --run or --job")
	case slices.Contains(seen, "weight"):
		return cfg, fail(2, "--weight needs --project")
	case slices.Contains(seen, "memory-need"):
		return cfg, fail(2, "--memory-need needs --run")
	case slices.Contains(seen, "last"):
		return cfg, fail(2, "--last needs --run")
	}
	if r.Op == "set" && r.Changes == (changes{}) {
		return cfg, fail(2, "set needs --cpus, --max, --sample, --disk, --disk-reserve, --idle, --max-weight, --solo-gap, --run, --job or --project")
	}
	if r.Op == "serve" && r.Changes.Disk == nil {
		cfg.disk = startupDiskMode()
	}
	if r.Op == "serve" && r.Changes.DiskReserve == nil {
		cfg.diskReserve = startupDiskReserve()
	}
	next, err := cfg.apply(r.Changes, 0)
	if err != nil {
		return cfg, fail(2, err)
	}
	return next, -1
}
