// Package pressure translates OS observations into inputs to admission.
// macOS reports an enum. Linux reports a percentage of time spent stalled.
package pressure

import (
	"strconv"
	"strings"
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
	r := Reading{Source: "/proc/pressure/memory some avg10", Threshold: 10, State: Unknown}
	for _, line := range strings.Split(string(data), "\n") {
		if text, ok := strings.CutPrefix(line, "some avg10="); ok {
			raw, _, _ := strings.Cut(text, " ")
			pct, err := strconv.ParseFloat(raw, 64)
			if err == nil && pct >= 0 && pct <= 100 {
				r.Value = &pct
				r.State = Normal
				if pct >= float64(r.Threshold) {
					r.State = High
				}
			}
			break
		}
	}
	return r
}
