package main

import (
	"fmt"
	"os"
	"time"

	"github.com/shreeve/ripsaw/internal/cgroup"
	"github.com/shreeve/ripsaw/internal/pool"
	"github.com/shreeve/ripsaw/internal/storage"
)

// The CPU scan supplies session counters on macOS. For Linux attempts,
// the reader receives immutable group handles and a unique attempt key.
// The reader never touches the live pool, blocks dispatch or starts jobs.
type diskTarget struct {
	task  *pool.Task
	group *cgroup.Attempt
	key   uint64
}
type diskInput struct {
	targets  map[int]diskTarget
	sessions map[int]storage.Task
	previous *uint64
	interval time.Duration
}
type diskReader func(diskInput) storage.Snapshot
type diskResult struct {
	epoch   uint64
	targets map[int]diskTarget
	sample  storage.Snapshot
}
type diskMonitor struct {
	read            diskReader
	epoch           uint64
	busy            bool
	sent, at, since time.Time
	detector        storage.Detector
	window          *storage.Window
	full            *uint64
	warm            bool
	evidence        map[*pool.Task]storage.Evidence
	waits           map[*pool.Job]time.Time
}

func (s *server) resetDisk() {
	d := &s.disk
	s.pool.ObserveIO(time.Now(), nil)
	*d = diskMonitor{epoch: d.epoch + 1, busy: d.busy, read: d.read, waits: d.waits}
}

func (s *server) diskDue(now time.Time) bool {
	d := &s.disk
	return s.cfg.disk != "" && s.cfg.disk != "off" && !d.busy && now.Sub(d.sent) >= 450*time.Millisecond
}

func (s *server) startDisk(at time.Time, sessions map[int]storage.Task) {
	d := &s.disk
	d.sent, d.busy = at, true
	targets := make(map[int]diskTarget, len(s.procs))
	for t, r := range s.procs {
		targets[r.pid] = diskTarget{task: t, group: r.group, key: uint64(t.Started.UnixNano())}
	}
	read, epoch := d.read, d.epoch
	input := diskInput{targets: targets, sessions: sessions, previous: d.full, interval: at.Sub(d.at)}
	go func() {
		sample := read(input)
		sample.At = at
		sample.Duration = time.Since(at)
		s.post(diskResult{epoch, targets, sample})
	}()
}

func (s *server) acceptDisk(result diskResult, now time.Time) {
	d := &s.disk
	d.busy = false
	if result.epoch != d.epoch {
		return
	}
	if now.Sub(result.sample.At) >= pool.DiskExpiry {
		s.resetDisk()
		return
	}
	result.sample.Labels = make(map[int]string)
	for pid, target := range result.targets {
		if r := s.procs[target.task]; r != nil && r.pid == pid {
			result.sample.Labels[pid] = target.task.Job.Label
		} else {
			delete(result.sample.Tasks, pid)
		}
	}
	wasSlow := d.window.Slow()
	w, matched := d.detector.Observe(result.sample)
	d.warm = d.at.IsZero() && (result.sample.FullUS != nil || len(result.sample.Devices) > 0)
	d.window, d.at, d.full = w, result.sample.At, result.sample.FullUS
	if w.Slow() != wasSlow || d.since.IsZero() {
		d.since = d.at
	}
	d.evidence = make(map[*pool.Task]storage.Evidence)
	var active map[*pool.Task]string
	if s.cfg.disk == "auto" {
		active = make(map[*pool.Task]string)
	}
	for pid, e := range matched {
		t := result.targets[pid].task
		if p := s.procs[t]; p == nil || p.pid != pid {
			continue
		}
		d.evidence[t] = e
		if active != nil {
			active[t] = e.Direction
		}
	}
	s.pool.ObserveIO(d.at, active)
}

func (s *server) endDiskWait(j *pool.Job, now time.Time) {
	if begin, ok := s.disk.waits[j]; ok {
		delete(s.disk.waits, j)
		if s.cfg.trace {
			fmt.Fprintf(os.Stderr, "%d disk-release job=%d label=%q held_ms=%d\n", now.UnixMilli(), j.ID, j.Label, now.Sub(begin).Milliseconds())
		}
	}
}

// Called after refill, so the recorded wait is time when disk I/O alone
// prevented a start. Submission age may include other unrelated holds.
func (s *server) trackDisk(now time.Time) {
	d := &s.disk
	if len(d.waits) == 0 && (len(d.evidence) == 0 || s.cfg.disk != "auto") {
		return
	}
	for j := range d.waits {
		if j.Waiting() > 0 && !j.Cancelled && s.pool.JobBlocked(j) == pool.DiskWait {
			continue
		}
		s.endDiskWait(j, now)
	}
	if len(d.evidence) == 0 || s.cfg.disk != "auto" {
		return
	}
	for _, j := range s.pool.Jobs {
		if j.Waiting() == 0 || !d.waits[j].IsZero() || s.pool.JobBlocked(j) != pool.DiskWait {
			continue
		}
		if d.waits == nil {
			d.waits = map[*pool.Job]time.Time{}
		}
		d.waits[j] = now
		b := s.jobs[j]
		if b != nil && !b.diskNotified && b.client.Notices && len(b.client.out) < cap(b.client.out)-1 {
			b.client.out <- reply{More: true, Notice: fmt.Sprintf("Disk I/O is delaying new starts for %s. Observed %s. Running tasks continue. Recovery or the last contributor exiting can release the wait sooner.", j.Label, s.diskReason(j.Label, now))}
			b.diskNotified = true
		}
		if s.cfg.trace {
			fmt.Fprintf(os.Stderr, "%d disk-hold job=%d label=%q waiting=%d source=%s reason=%q\n", now.UnixMilli(), j.ID, j.Label, j.Waiting(), d.window.Source, s.diskReason(j.Label, now))
		}
	}
}

func (s *server) expireDisk(now time.Time) {
	d := &s.disk
	if !d.at.IsZero() && now.Sub(d.at) >= pool.DiskExpiry {
		s.resetDisk()
	}
	s.pool.AdvanceIO(now)
}
