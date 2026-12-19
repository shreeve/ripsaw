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

// A plain number is bytes. Optional suffixes are binary multiples.
func memorySize(raw string) (int64, error) {
	s := strings.ToUpper(raw)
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
	// One outstanding job (request ID) or label (request Spec.Label).
	JobMax   *int    `json:",omitempty"`
	JobNeed  *uint64 `json:",omitempty"` // bytes, zero removes it
	LabelMax *int    `json:",omitempty"`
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
				return errors.New("expected a whole number, or none with --job or --label")
			}
			*dst = int(n)
			return nil
		}
	}
	maxHelp := "live command ceiling (0 for automatic)"
	if r.Op == "set" {
		maxHelp += "; with --job, that job's --max (0 or none removes it)"
	}
	f.Func("max", maxHelp, limit(&values.limit))
	var job, labelLimit int
	var label string
	var need uint64
	if r.Op == "set" {
		f.IntVar(&job, "job", 0, "change --max or --memory-need of this running job")
		f.Func("memory-need", "with --job, that job's --memory-need, e.g. 2G (0 or none removes it)", func(raw string) error {
			if raw == "none" || raw == "0" {
				need = 0
				return nil
			}
			n, err := memorySize(raw)
			need = uint64(n)
			return err
		})
		f.StringVar(&label, "label", "", "set a standing --max-label for this exact label, kept for later jobs")
		f.Func("max-label", "with --label, the new limit (0 or none removes it)", limit(&labelLimit))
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
	var seen []string
	f.Visit(func(opt *flag.Flag) {
		if opt.Name != "json" {
			seen = append(seen, opt.Name)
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
		}
	})
	// One job or one label at a time, never mixed with pool settings.
	switch {
	case job != 0 || label != "":
		want := []string{"job", "max", "memory-need"}
		if label != "" {
			want = []string{"label", "max-label"}
		}
		other := slices.ContainsFunc(seen, func(name string) bool { return !slices.Contains(want, name) })
		if job < 0 || other || len(seen) < 2 || !slices.Contains(seen, want[0]) {
			return cfg, fail(2, "use set --job ID with --max N, --memory-need SIZE or both, or set --label L --max-label N")
		}
		if job == 0 {
			r.Spec.Label, r.Changes = label, changes{LabelMax: &labelLimit}
			return cfg, -1
		}
		r.ID, r.Changes = job, changes{}
		if slices.Contains(seen, "max") {
			r.Changes.JobMax = &values.limit
		}
		if slices.Contains(seen, "memory-need") {
			if need > pool.MaxMemoryNeed {
				return cfg, fail(2, "--memory-need is at most 1024T")
			}
			r.Changes.JobNeed = &need
		}
		return cfg, -1
	case none || slices.Contains(seen, "max-label"):
		return cfg, fail(2, "none and --max-label need --job or --label")
	case slices.Contains(seen, "memory-need"):
		return cfg, fail(2, "--memory-need needs --job")
	}
	if r.Op == "set" && r.Changes == (changes{}) {
		return cfg, fail(2, "set needs --cpus, --max, --sample, --disk, --disk-reserve, --idle, --job or --label")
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
