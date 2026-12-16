package storage

import "time"

// Evidence matches recent traffic to observed stalls, before grouping by label.
// It describes participation. A simultaneous writer need not be the cause.
type Evidence struct {
	Direction               string
	Bytes                   uint64
	Span                    time.Duration
	LabelBytes, DeviceBytes uint64
}

type Detector struct {
	previous Snapshot
	recent   []*Window
}

// Observe a single time-ordered stream. A new identity must establish an
// uninterrupted record. Missing readings are never permission to wait.
func (d *Detector) Observe(now Snapshot) (*Window, map[int]Evidence) {
	w := Compare(d.previous, now)
	d.previous = now
	if w == nil {
		d.recent = nil
		return nil, nil
	}
	return w, d.match(w, now.Labels)
}

func (d *Detector) match(w *Window, labels map[int]string) map[int]Evidence {
	evidence := map[int]Evidence{}
	if w.Source == "linux-psi" {
		d.recent = nil
		for id := range w.WaitPct {
			x := w.Matched[id]
			switch {
			case x.Write >= 256<<10:
				evidence[id] = Evidence{Direction: "write", Bytes: x.Write, Span: w.Interval}
			case x.Read >= 256<<10:
				evidence[id] = Evidence{Direction: "read", Bytes: x.Read, Span: w.Interval}
			}
		}
		return evidence
	}
	// On macOS the task and storage clocks need not coincide. A single
	// interval can falsely implicate a small writer during delayed writeback.
	// Require a trailing history, a substantial share and current activity.
	if w.DeviceID == 0 || len(d.recent) > 0 && d.recent[0].DeviceID != w.DeviceID {
		d.recent = nil
	}
	if w.DeviceID == 0 {
		return nil
	}
	d.recent = append(d.recent, w)
	var elapsed time.Duration
	for _, x := range d.recent {
		elapsed += x.Interval
	}
	for len(d.recent) > 1 && elapsed-d.recent[0].Interval >= 1800*time.Millisecond {
		elapsed -= d.recent[0].Interval
		d.recent = d.recent[1:]
	}
	if elapsed < 1800*time.Millisecond || (!w.SlowWrite && !w.SlowRead) {
		return nil
	}
	if w.SlowRead {
		d.contributors("read", elapsed, labels, evidence)
	}
	if w.SlowWrite {
		d.contributors("write", elapsed, labels, evidence)
	}
	return evidence
}

// Sum only currently active, continuously identified contributors. A
// sibling that exited or stopped writing cannot vouch for a later attempt.
func (d *Detector) contributors(direction string, elapsed time.Duration, labels map[int]string, out map[int]Evidence) {
	type group struct {
		label  string
		single int
	}
	key := func(id int) group {
		if l := labels[id]; l != "" {
			return group{label: l}
		}
		return group{single: id}
	}
	traffic := func(a Amount) uint64 {
		if direction == "write" {
			return a.Write
		}
		return a.Read
	}
	var device uint64
	for _, w := range d.recent {
		n := traffic(Amount{w.ReadBytes, w.WriteBytes})
		if device+n < device {
			return
		}
		device += n
	}
	if device == 0 {
		return
	}
	perTask := map[int]uint64{}
	total := map[group]uint64{}
	current := d.recent[len(d.recent)-1]
next:
	for id, v := range current.Matched {
		if traffic(v) == 0 {
			continue
		}
		var n uint64
		for _, w := range d.recent {
			x, ok := w.Matched[id]
			if !ok {
				continue next
			}
			if n+traffic(x) < n {
				return
			}
			n += traffic(x)
		}
		k := key(id)
		if total[k]+n < total[k] {
			return
		}
		total[k] += n
		perTask[id] = n
	}
	for id, n := range perTask {
		combined := total[key(id)]
		// At least 512 KiB/s and 20% of same-direction device traffic.
		if combined < 1+(device-1)/5 || combined < uint64(elapsed)*(512<<10)/uint64(time.Second) {
			continue
		}
		out[id] = Evidence{Direction: direction, Bytes: n, Span: elapsed, LabelBytes: combined, DeviceBytes: device}
	}
}
