package meter

import "time"

// Demand summarizes the same live processes at both ends of an interval.
// Runnable includes threads running on CPU. Waiting estimates the part that
// was ready to run but did not receive CPU time. Neither changes admission.
type Demand struct {
	Source     string  `json:"source"`
	Runnable   float64 `json:"runnable_threads"`
	Waiting    float64 `json:"waiting_threads"`
	IntervalMS int64   `json:"interval_ms"`
	Partial    bool    `json:"partial,omitempty"`
}

// The process CPU counter here excludes reaped children. Their time is
// already charged to the session, and their runnable time is unavailable.
type activity struct {
	start         uint64
	cpu, runnable time.Duration
}
type Observation struct {
	at   time.Time
	live map[int]activity
}

func (r Reading) Observe(root int, at time.Time) Observation {
	return Observation{at, r.live[root]}
}

func (now Observation) Since(old Observation) *Demand {
	period := now.at.Sub(old.at)
	if period <= 0 || len(now.live) == 0 || len(old.live) == 0 {
		return nil
	}
	var matched int
	var run, wait time.Duration
	for pid, b := range now.live {
		a, ok := old.live[pid]
		if !ok || a.start != b.start || a.start == 0 || b.cpu < a.cpu || b.runnable < a.runnable {
			continue
		}
		dcpu, drun := b.cpu-a.cpu, b.runnable-a.runnable
		// Counters can be updated at slightly different instants.
		run += drun
		wait += max(0, drun-dcpu)
		matched++
	}
	if matched == 0 {
		return nil
	}
	return &Demand{
		Source:     demandSource,
		Runnable:   float64(run) / float64(period),
		Waiting:    float64(wait) / float64(period),
		IntervalMS: period.Milliseconds(),
		Partial:    matched != len(now.live) || matched != len(old.live),
	}
}

// A Probe collects optional thread statistics on the status connection.
// Each attempt owns one probe. Concurrent clients share its last interval.
type Probe func([]int) *Demand

// CoreClass describes one hardware performance level, where available, the
// fastest first. CPUs are its logical CPU numbers, as CPUTicks counts them.
// One second of CPU time costs the same on every core.
type CoreClass struct {
	Name     string `json:"name"`
	Physical int    `json:"physical"`
	Logical  int    `json:"logical"`
	CPUs     []int  `json:"cpus,omitempty"`
}
