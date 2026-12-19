package main

import (
	"fmt"
	"os"
	"runtime"
	"syscall"
	"time"

	"github.com/shreeve/ripsaw/internal/meter"
	"github.com/shreeve/ripsaw/internal/pool"
)

// codeMemory is the exit code of a task stopped for memory, as for a
// SIGKILL from the Linux OOM killer.
const codeMemory = 137

// macWatchdog reports whether this pool enforces --memory-max itself.
// macOS has no cgroups, so the pool samples each task session's physical
// footprint and stops the whole session when it passes the limit.
func macWatchdog() bool { return runtime.GOOS == "darwin" }

// memoryLimit is the ceiling for one task on macOS: its --memory-max, or
// else the Mac's physical memory. A task bigger than the whole machine is
// a runaway that would only fill swap and then the disk.
func (s *server) memoryLimit(c *client) uint64 {
	if c != nil && c.MemoryMax > 0 {
		return uint64(c.MemoryMax)
	}
	return s.physical
}

// memoryCap is a client's --memory-max as the pool counts it.
func (c *client) memoryCap() uint64 { return min(uint64(max(c.MemoryMax, 0)), pool.MaxMemoryNeed) }

// enforceMemory stops each macOS task session over its limit at once, with
// SIGKILL to every member, because swap can grow by gigabytes a minute.
func (s *server) enforceMemory(reading meter.Reading, now time.Time) {
	if reading.Memory == nil || !macWatchdog() {
		return
	}
	for t, r := range s.procs {
		if r.group != nil || r.reaped != nil || r.overMemory {
			continue
		}
		b := s.jobs[t.Job]
		if b == nil {
			continue
		}
		use, ok := reading.Memory[r.pid]
		limit := s.memoryLimit(b.client)
		if !ok || limit == 0 || use.Bytes <= limit {
			continue
		}
		s.stopForMemory(t, r, use, limit, now)
	}
}

func (s *server) stopForMemory(t *pool.Task, r *process, use meter.Footprint, limit uint64, now time.Time) {
	r.overMemory = true
	r.stopped, r.stoppedAt = codeMemory, now
	if r.timer != nil {
		r.timer.Stop()
		r.timer = nil
	}
	syscall.Kill(-r.pid, syscall.SIGKILL)
	for _, pid := range use.PIDs {
		syscall.Kill(pid, syscall.SIGKILL)
	}
	why := "--memory-max"
	if b := s.jobs[t.Job]; b == nil || b.client.MemoryMax <= 0 {
		why = "this Mac's physical memory"
	}
	fmt.Fprintf(os.Stderr, "ripsaw: job %d (%s) task %d try %d: memory %s passed %s (%s); stopped %d processes\n",
		t.Job.ID, t.Job.Label, t.Index, t.Try, bytesText(use.Bytes), why, bytesText(limit), len(use.PIDs))
	s.record("memory", t, codeMemory, fmt.Sprintf(" bytes=%d limit=%d pids=%d", use.Bytes, limit, len(use.PIDs)))
}

// measureMemory gives the pool each task's memory and the memory new work
// can use: the host's available memory, or less under a limit on the pool.
func (s *server) measureMemory(reading meter.Reading, now time.Time) {
	s.memoryAt = now
	use := make(map[*pool.Task]uint64, len(s.procs))
	for t, r := range s.procs {
		if r.group != nil {
			if bytes, ok := r.group.Memory(); ok {
				use[t] = bytes
				continue
			}
		}
		if f, ok := reading.Memory[r.pid]; ok {
			use[t] = f.Bytes
		}
	}
	free, ok := meter.AvailableMemory()
	if room, limited := s.groups.Headroom(); limited && (!ok || room < free) {
		free, ok = room, true
	}
	s.pool.SetMemory(free, ok, use)
	s.noticeMemoryWait(free)
}

// noticeMemoryWait tells a submitter once why its job waits for memory: it
// may wait long, and the need may come only from its --memory-max.
func (s *server) noticeMemoryWait(free uint64) {
	for _, j := range s.pool.Jobs {
		b := s.jobs[j]
		if b == nil || b.memoryNotified || j.Need() == 0 || j.Waiting() == 0 || s.pool.JobBlocked(j) != pool.MemoryNeed {
			continue
		}
		b.memoryNotified = true
		need, from := j.NeedSource()
		s.tell(j, fmt.Sprintf("job %d waits for memory: a task may need %s (%s), and %s is free with %s set aside for running tasks. Running tasks continue.",
			j.ID, bytesText(need), sourceText(from), bytesText(free), bytesText(s.pool.ReservedMemory())))
	}
}

// freshMemory reads free memory again before a start that depends on it,
// when the latest reading is a sample old or missing: the pool samples
// only while tasks run, and a handover starts without a reading. Task
// readings keep their last values until the next sample.
func (s *server) freshMemory(now time.Time) {
	if now.Sub(s.memoryAt) < s.pool.Period {
		return
	}
	for _, j := range s.pool.Jobs {
		if j.Need() > 0 && j.Waiting() > 0 {
			s.measureMemory(meter.Reading{}, now)
			return
		}
	}
}

func bytesText(n uint64) string {
	const gib, mib = 1 << 30, 1 << 20
	if n >= gib {
		return fmt.Sprintf("%.1f GiB", float64(n)/gib)
	}
	return fmt.Sprintf("%.0f MiB", float64(n)/mib)
}

// sourceText says where a need comes from, in a submitter's terms.
func sourceText(from string) string {
	switch from {
	case "learned":
		return "learned from its label's recent tasks"
	case "cap":
		return "its --memory-max"
	}
	return from + " --memory-need"
}
