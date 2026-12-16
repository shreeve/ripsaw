// Package storage compares short, consecutive measurements. The thresholds
// are a conservative pilot policy. CPU accounting remains independent.
package storage

import "time"

type Counter struct{ Operations, Bytes, TimeNS uint64 }
type Device struct {
	ID          uint64
	Read, Write Counter
}
type Amount struct{ Read, Write uint64 }
type Member struct {
	Start uint64
	Bytes Amount
}
type Task struct {
	Identity uint64
	Bytes    *Amount // use only if cgroup io.stat is available for both samples
	Members  map[int]Member
	WaitUS   *uint64
}
type Snapshot struct {
	At       time.Time
	Duration time.Duration
	Devices  []Device
	FullUS   *uint64
	Tasks    map[int]Task
	Labels   map[int]string
}
type Window struct {
	Interval                  time.Duration
	DeviceID                  uint64
	WaitPct                   map[int]float64
	Source                    string
	WriteBytes, ReadBytes     uint64
	WriteOps, ReadOps         uint64
	AvgWriteMS, AvgReadMS     float64
	WriteOverlap, ReadOverlap float64
	FullPct                   float64
	SlowWrite, SlowRead       bool
	Matched                   map[int]Amount
}

const (
	MinimumMS      = 5
	MinimumOverlap = 2
	MinimumPSI     = 10
)

func HostStalled(previous, current *uint64, span time.Duration) bool {
	if previous == nil || current == nil || span < 250*time.Millisecond || span > 1250*time.Millisecond {
		return false
	}
	value, ok := delta(*current, *previous)
	us := uint64(span.Microseconds())
	return ok && value <= us && value*100 >= us*MinimumPSI
}

func (w *Window) Slow() bool {
	return w != nil && (w.SlowWrite || w.SlowRead || w.FullPct >= MinimumPSI)
}

func delta(b, a uint64) (uint64, bool) {
	if b < a {
		return 0, false
	}
	return b - a, true
}
func change(b, a Amount) (Amount, bool) {
	x, ok := delta(b.Read, a.Read)
	y, also := delta(b.Write, a.Write)
	return Amount{x, y}, ok && also
}
func diff(b, a Task) (Amount, bool) {
	if b.Identity == 0 || a.Identity != b.Identity {
		return Amount{}, false
	}
	if a.Bytes != nil && b.Bytes != nil {
		return change(*b.Bytes, *a.Bytes)
	}
	var t Amount
	found := false
	for pid, now := range b.Members {
		prev, ok := a.Members[pid]
		if !ok || prev.Start == 0 || prev.Start != now.Start {
			continue
		}
		d, ok := change(now.Bytes, prev.Bytes)
		if !ok {
			continue
		}
		if t.Read+d.Read < t.Read || t.Write+d.Write < t.Write {
			return Amount{}, false
		}
		t.Read += d.Read
		t.Write += d.Write
		found = true
	}
	return t, found
}
func activity(b, a Counter, elapsed time.Duration) (uint64, uint64, float64, float64, bool) {
	bytes, x := delta(b.Bytes, a.Bytes)
	ops, y := delta(b.Operations, a.Operations)
	ns, z := delta(b.TimeNS, a.TimeNS)
	if !(x && y && z) {
		return 0, 0, 0, 0, false
	}
	if ops == 0 {
		return bytes, 0, 0, 0, bytes == 0 && ns == 0
	}
	return bytes, ops, float64(ns) / float64(ops) / 1e6, float64(ns) / float64(elapsed), true
}

// Compare uses two monotonic snapshots. Missing readings cannot make a hold.
// Device times reflect completed operations, which may cross sample boundaries.
func Compare(a, b Snapshot) *Window {
	dt := b.At.Sub(a.At)
	if a.At.IsZero() || dt < 250*time.Millisecond || dt > 1250*time.Millisecond ||
		a.Duration < 0 || b.Duration < 0 || a.Duration > dt/4 || b.Duration > dt/4 {
		return nil
	}
	w := &Window{Interval: dt, Matched: map[int]Amount{}}
	if b.FullUS != nil && a.FullUS != nil {
		us, ok := delta(*b.FullUS, *a.FullUS)
		if !ok || us > uint64(dt.Microseconds()) {
			return nil
		}
		w.Source = "linux-psi"
		w.WaitPct = make(map[int]float64)
		w.FullPct = 100 * float64(us) / float64(dt.Microseconds())
	} else {
		if a.FullUS != nil || b.FullUS != nil || len(a.Devices) == 0 || len(a.Devices) != len(b.Devices) {
			return nil
		}
		devices := map[uint64]Device{}
		for _, d := range a.Devices {
			if _, exists := devices[d.ID]; exists || d.ID == 0 {
				return nil
			}
			devices[d.ID] = d
		}
		found := false
		for _, d := range b.Devices {
			prev, ok := devices[d.ID]
			if !ok {
				return nil
			}
			delete(devices, d.ID)
			wb, wo, wm, wc, x := activity(d.Write, prev.Write, dt)
			rb, ro, rm, rc, y := activity(d.Read, prev.Read, dt)
			if !x || !y {
				return nil
			}
			if wo == 0 && ro == 0 {
				continue
			}
			// Task bytes on macOS lack a device ID. Do not match a task
			// when there is concurrent activity on more than one device.
			if found {
				return nil
			}
			found = true
			w.DeviceID = d.ID
			w.WriteBytes, w.WriteOps, w.AvgWriteMS, w.WriteOverlap = wb, wo, wm, wc
			w.ReadBytes, w.ReadOps, w.AvgReadMS, w.ReadOverlap = rb, ro, rm, rc
			w.SlowWrite = wm >= MinimumMS && wc >= MinimumOverlap
			w.SlowRead = rm >= MinimumMS && rc >= MinimumOverlap
		}
		w.Source = "darwin-block"
	}
	for key, t := range b.Tasks {
		old, ok := a.Tasks[key]
		if !ok {
			continue
		}
		use, ok := diff(t, old)
		if !ok {
			continue
		}
		w.Matched[key] = use
		if w.Source == "linux-psi" {
			// A task can be a victim of I/O, so observed waits alone
			// cannot identify a writer. Require fresh bytes in the same group.
			if w.FullPct < MinimumPSI || old.WaitUS == nil || t.WaitUS == nil {
				continue
			}
			stalled, ok := delta(*t.WaitUS, *old.WaitUS)
			if !ok || stalled > uint64(dt.Microseconds()) || stalled*100 < uint64(dt.Microseconds())*MinimumPSI {
				continue
			}
			w.WaitPct[key] = 100 * float64(stalled) / float64(dt.Microseconds())
		}
	}
	return w
}
