package main

import (
	"fmt"
	"io"
	"sort"
	"time"

	"github.com/shreeve/ripsaw/internal/pool"
	"github.com/shreeve/ripsaw/internal/storage"
)

type diskView struct {
	Mode         string      `json:"mode"`
	State        string      `json:"state"`
	Source       string      `json:"source,omitempty"`
	SampleMS     int64       `json:"sample_ms,omitempty"`
	AgeMS        int64       `json:"age_ms,omitempty"`
	StallMS      int64       `json:"stall_ms,omitempty"`
	Full         *float64    `json:"full_pct,omitempty"`
	WriteMS      *float64    `json:"write_ms,omitempty"`
	ReadMS       *float64    `json:"read_ms,omitempty"`
	Rule         string      `json:"trigger,omitempty"`
	Release      string      `json:"release,omitempty"`
	Waiting      int         `json:"waiting"`
	Contributors []diskMatch `json:"contributors,omitempty"`
}

type diskMatch struct {
	LabelBytes  uint64   `json:"label_bytes,omitempty"`
	DeviceBytes uint64   `json:"device_bytes,omitempty"`
	Job         int      `json:"job"`
	Index       int      `json:"index"`
	Label       string   `json:"label"`
	Direction   string   `json:"direction"`
	Bytes       uint64   `json:"matched_bytes"`
	SpanMS      int64    `json:"span_ms"`
	AverageMS   *float64 `json:"average_ms,omitempty"`
	Overlap     *float64 `json:"overlap,omitempty"`
	Full        *float64 `json:"full_pct,omitempty"`
	Some        *float64 `json:"attempt_some_pct,omitempty"`
	Waiting     int      `json:"waiting,omitempty"`
	NextMS      int64    `json:"next_ms,omitempty"`
}

func diskNumber(n float64) *float64 { n = roundAt(n, 100); return &n }

func (s *server) matchView(t *pool.Task, now time.Time) diskMatch {
	e := s.disk.evidence[t]
	w := s.disk.window
	m := diskMatch{LabelBytes: e.LabelBytes, DeviceBytes: e.DeviceBytes, Job: t.Job.ID, Index: t.Index, Label: t.Job.Label, Direction: e.Direction, Bytes: e.Bytes, SpanMS: e.Span.Milliseconds()}
	if w.Source == "linux-psi" {
		m.Full = diskNumber(w.FullPct)
		m.Some = diskNumber(w.WaitPct[s.procs[t].pid])
	} else if e.Direction == "write" {
		m.AverageMS, m.Overlap = diskNumber(w.AvgWriteMS), diskNumber(w.WriteOverlap)
	} else {
		m.AverageMS, m.Overlap = diskNumber(w.AvgReadMS), diskNumber(w.ReadOverlap)
	}
	if _, next := s.pool.IOPacing(t); !next.IsZero() {
		m.NextMS = max(1, next.Sub(now).Milliseconds())
	}
	return m
}

func (m diskMatch) description() string {
	msg := fmt.Sprintf("job %d %s task %d · %s %s MiB in %dms", m.Job, m.Label, m.Index, m.Direction, decimal(float64(m.Bytes)/(1<<20)), m.SpanMS)
	if m.LabelBytes > m.Bytes {
		msg += fmt.Sprintf(" · matching label %s MiB", decimal(float64(m.LabelBytes)/(1<<20)))
	}
	if m.AverageMS != nil && m.Overlap != nil {
		msg += fmt.Sprintf(" · %s ms/op, %s overlapping", decimal(*m.AverageMS), decimal(*m.Overlap))
	}
	if m.Full != nil && m.Some != nil {
		msg += fmt.Sprintf(" · host full stalls %s%%, task stalls %s%%", decimal(*m.Full), decimal(*m.Some))
	}
	if m.NextMS > 0 && m.Waiting > 0 {
		msg += fmt.Sprintf(" · next trial in %dms", m.NextMS)
	}
	return msg
}

func (s *server) diskReason(label string, now time.Time) string {
	for t := range s.disk.evidence {
		if _, next := s.pool.IOPacing(t); t.Job.Label == label && !next.IsZero() {
			item := s.matchView(t, now)
			item.Waiting = 1
			return item.description()
		}
	}
	return "disk I/O"
}

func (s *server) diskView(now time.Time, jobs []jobView) *diskView {
	held := make(map[string]int)
	for _, j := range jobs {
		if j.Held == pool.DiskWait {
			held[j.Label] += j.Waiting
		}
	}
	return s.diskSummary(now, held)
}

func (s *server) diskSummary(now time.Time, held map[string]int) *diskView {
	if s.cfg.disk == "" {
		return nil
	}
	d := &s.disk
	v := &diskView{Mode: s.cfg.disk, State: "warming"}
	switch {
	case v.Mode == "off":
		v.State = "off"
		return v
	case len(s.procs) == 0:
		v.State = "idle"
		return v
	case d.at.IsZero():
		if d.busy && now.Sub(d.sent) >= pool.DiskExpiry {
			v.State = "unavailable"
		}
		return v
	}
	v.AgeMS = max(0, now.Sub(d.at).Milliseconds())
	w := d.window
	if d.warm && now.Sub(d.at) < pool.DiskExpiry {
		return v
	}
	if w == nil || now.Sub(d.at) >= pool.DiskExpiry {
		v.State = "unavailable"
		return v
	}
	v.State, v.Source, v.SampleMS = "normal", w.Source, w.Interval.Milliseconds()
	if w.Source == "linux-psi" {
		v.Full = diskNumber(w.FullPct)
		v.Rule = fmt.Sprintf("two samples with host full and task some stalls >= %d%% plus >= 256 KiB of matching I/O", storage.MinimumPSI)
	} else {
		if w.WriteOps > 0 {
			v.WriteMS = diskNumber(w.AvgWriteMS)
		}
		if w.ReadOps > 0 {
			v.ReadMS = diskNumber(w.AvgReadMS)
		}
		v.Rule = fmt.Sprintf("two samples >= %d ms/op with >= %d overlapping, fresh same-label traffic >= 512 KiB/s and >= 20%% share over recent samples", storage.MinimumMS, storage.MinimumOverlap)
	}
	if !w.Slow() {
		return v
	}
	v.State = "pressure"
	v.StallMS = max(0, d.at.Sub(d.since).Milliseconds()) + v.SampleMS
	for _, n := range held {
		v.Waiting += n
	}
	if v.Waiting > 0 {
		v.Release = fmt.Sprintf("Release on recovery, missing evidence or last contributor exit. Allow one trial per matching label every %s even during pressure. Evidence expires in %dms.", pool.DiskTrial, max(0, pool.DiskExpiry.Milliseconds()-v.AgeMS))
	}
	for t := range d.evidence {
		if s.procs[t] == nil {
			continue
		}
		item := s.matchView(t, now)
		if item.NextMS > 0 {
			item.Waiting = held[item.Label]
		}
		v.Contributors = append(v.Contributors, item)
	}
	sort.Slice(v.Contributors, func(i, j int) bool {
		a, b := v.Contributors[i], v.Contributors[j]
		if a.Waiting != b.Waiting {
			return a.Waiting > b.Waiting
		}
		if a.Job != b.Job {
			return a.Job < b.Job
		}
		return a.Index < b.Index
	})
	return v
}

func (d *diskView) print(w io.Writer) {
	if d.State != "pressure" {
		if d.Mode == "off" {
			fmt.Fprintln(w, "Disk I/O monitoring off")
			return
		}
		if d.State == "unavailable" {
			fmt.Fprintf(w, "Disk I/O (%s) · reading unavailable · no starts delayed by disk I/O\n", d.Mode)
			return
		}
		fmt.Fprintf(w, "Disk I/O (%s) · %s\n", d.Mode, d.State)
		return
	}
	fmt.Fprintf(w, "Disk I/O pressure (%s, %s) for %s · ", d.Mode, d.Source, time.Duration(d.StallMS)*time.Millisecond)
	if d.Waiting > 0 {
		fmt.Fprintf(w, "%d waiting for disk I/O\n", d.Waiting)
	} else {
		fmt.Fprintln(w, "no starts delayed by disk I/O")
	}
	if len(d.Contributors) == 0 {
		switch {
		case d.Full != nil:
			fmt.Fprintf(w, "  Host full stalls %s%%", decimal(*d.Full))
		default:
			if d.ReadMS != nil {
				fmt.Fprintf(w, "  Read %s ms/op", decimal(*d.ReadMS))
			}
			if d.WriteMS != nil {
				fmt.Fprintf(w, "  Write %s ms/op", decimal(*d.WriteMS))
			}
		}
		fmt.Fprintln(w, " · no matching live task established")
	}
	for _, m := range d.Contributors {
		fmt.Fprintln(w, "  Observed", m.description())
	}
	if d.Release != "" {
		fmt.Fprintln(w, " ", d.Release)
	}
}
