// Package pressure translates OS observations into inputs to admission.
// macOS reports an enum. Linux reports a percentage of time spent stalled.
package pressure

import (
	"strconv"
	"strings"
	"time"
)

type Level string

const (
	Normal   Level = "normal"
	Warning  Level = "warning"
	Critical Level = "critical"
	High     Level = "high"
	Unknown  Level = "unknown"
)

// Value is absent for an unreadable sample. Threshold is the value at which
// the pool restricts all growth, in the native units of Source.
type Reading struct {
	State     Level    `json:"state"`
	Source    string   `json:"source"`
	Value     *float64 `json:"value,omitempty"`
	Threshold int      `json:"threshold"`
	// Linux only: whether reclaim or swap ran at 1,000 pages per second or more
	// in the latest window of at least one second, and MemAvailable as a
	// percentage of MemTotal.
	Reclaiming   *bool    `json:"reclaiming,omitempty"`
	AvailablePct *float64 `json:"available_pct,omitempty"`
	// Linux only: the one-minute PSI average beside Value's ten seconds.
	Minute *float64 `json:"value_60s,omitempty"`
	// Why the state is high: CauseShort, CauseMinute or CauseOOM.
	Cause string `json:"cause,omitempty"`
	// With CauseOOM, what ran out of memory: OOMPool or OOMHost.
	OOMScope string `json:"oom_scope,omitempty"`
}

const (
	CauseShort  = "stalled over 10 s"
	CauseMinute = "stalled over 1 min"
	CauseOOM    = "out-of-memory kill"
)

const (
	OOMPool = "pool" // the pool's cgroup reached its memory limit
	OOMHost = "host" // the host, or a group above the pool, ran out
)

// MinuteFloor is the ten-second value below which a high one-minute average
// counts as recovered. Under thrash the ten-second value swings between near
// zero and its peak, so the one-minute average alone would admit work in the
// troughs; once a burst has truly ended the ten-second value stays near zero.
const MinuteFloor = 1

// OOMHold is how long the guard stays on after the kernel killed a process
// because the pool or the host ran out of memory.
const OOMHold = time.Minute

// AfterOOM marks a reading taken within OOMHold of an out-of-memory kill.
func (r Reading) AfterOOM(scope string) Reading {
	if r.State != Critical {
		r.State = High
	}
	r.Cause, r.OOMScope = CauseOOM, scope
	return r
}

// ShortSupplyPct is the MemAvailable share below which stalled memory counts
// as high pressure even without observed reclaim.
const ShortSupplyPct = 10

// Supply separates reclaim from compaction. Memory PSI counts both. Only
// reclaim, swap or a short supply means another task could push the host
// into swapping; compaction stalls with memory to spare do not.
type Supply struct {
	Known        bool
	Reclaiming   bool
	AvailablePct float64
}

// LinuxSupply reads memory PSI and lowers a high reading to a warning when the
// host is neither reclaiming nor short of memory. An unknown supply keeps the
// high reading.
func LinuxSupply(psi []byte, s Supply) Reading {
	r := Linux(psi)
	if !s.Known {
		return r
	}
	reclaiming, available := s.Reclaiming, s.AvailablePct
	r.Reclaiming, r.AvailablePct = &reclaiming, &available
	if r.State == High && !reclaiming && available >= ShortSupplyPct {
		r.State, r.Cause = Warning, ""
	}
	return r
}

func Darwin(level int) Reading {
	r := Reading{Source: "kern.memorystatus_vm_pressure_level", Threshold: 4, State: Unknown}
	if level < 0 {
		return r
	}
	v := float64(level)
	r.Value = &v
	// XNU returns a single dispatch pressure level, not an ordinal scale.
	switch level {
	case 1:
		r.State = Normal
	case 2:
		r.State = Warning
	case r.Threshold:
		r.State = Critical
	}
	return r
}

func Linux(data []byte) Reading {
	r := Reading{Source: "/proc/pressure/memory some avg10, avg60", Threshold: 10, State: Unknown}
	for _, line := range strings.Split(string(data), "\n") {
		text, ok := strings.CutPrefix(line, "some avg10=")
		if !ok {
			continue
		}
		raw, rest, _ := strings.Cut(text, " ")
		pct, err := strconv.ParseFloat(raw, 64)
		if err != nil || !(pct >= 0 && pct <= 100) {
			break
		}
		r.Value = &pct
		r.State = Normal
		if minute, ok := strings.CutPrefix(rest, "avg60="); ok {
			raw, _, _ := strings.Cut(minute, " ")
			if v, err := strconv.ParseFloat(raw, 64); err == nil && v >= 0 && v <= 100 {
				r.Minute = &v
			}
		}
		limit := float64(r.Threshold)
		switch {
		case pct >= limit:
			r.State, r.Cause = High, CauseShort
		case r.Minute != nil && *r.Minute >= limit && pct >= MinuteFloor:
			r.State, r.Cause = High, CauseMinute
		}
		break
	}
	return r
}
