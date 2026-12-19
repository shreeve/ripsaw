package main

import (
	"fmt"
	"syscall"
	"time"

	"github.com/shreeve/ripsaw/internal/pool"
)

// Free disk space for run --disk-need. This is not the disk I/O guard in
// disk.go: it reads how much the filesystem of a job's working directory
// can still hold, and the pool sets aside each running task's need.

// freeSpace is what an unprivileged writer may still write on the
// filesystem that holds dir, and that filesystem's device.
func freeSpace(dir string) (free, device uint64, ok bool) {
	var st syscall.Stat_t
	var fs syscall.Statfs_t
	if syscall.Stat(dir, &st) != nil || syscall.Statfs(dir, &fs) != nil {
		return 0, 0, false
	}
	return fs.Bavail * spaceUnit(&fs), uint64(st.Dev), true
}

// diskDevice names the filesystem of a job with a disk need at submission.
// A need on a directory the pool cannot read is refused: its task could
// not start there either.
func (c *client) diskDevice() error {
	c.Spec.DiskDevice = 0
	if c.Spec.DiskNeed == 0 {
		return nil
	}
	_, device, ok := freeSpace(c.Dir)
	if !ok {
		return fmt.Errorf("--disk-need: cannot read the free space of %s", c.Dir)
	}
	c.Spec.DiskDevice = device
	return nil
}

// measureSpace reads the free space on each filesystem that holds the
// working directory of a job with a disk need, once per filesystem.
func (s *server) measureSpace(now time.Time) {
	s.spaceAt = now
	free := make(map[uint64]uint64)
	for _, j := range s.pool.Jobs {
		b := s.jobs[j]
		if _, ok := free[j.DiskDevice]; ok || j.DiskNeed == 0 || b == nil {
			continue
		}
		// A directory moved to another filesystem gives no reading.
		if n, device, ok := freeSpace(b.client.Dir); ok && device == j.DiskDevice {
			free[device] = n
		}
	}
	s.pool.SetSpace(free)
	s.noticeSpaceWait()
}

// freshSpace reads free space again before a start that depends on it,
// when the latest reading is a sample old or missing.
func (s *server) freshSpace(now time.Time) {
	if now.Sub(s.spaceAt) < s.pool.Period {
		return
	}
	for _, j := range s.pool.Jobs {
		if j.DiskNeed > 0 {
			s.measureSpace(now)
			return
		}
	}
}

// noticeSpaceWait tells a submitter once that its job waits for disk
// space: it may wait until someone frees space.
func (s *server) noticeSpaceWait() {
	for _, j := range s.pool.Jobs {
		b := s.jobs[j]
		if b == nil || b.spaceNotified || j.Waiting() == 0 || s.pool.JobBlocked(j) != pool.DiskSpace {
			continue
		}
		b.spaceNotified = true
		free, setAside, _ := s.pool.FreeSpace(j)
		kept := bytesText(pool.SpaceMargin) + " kept free while any run"
		if s.cfg.diskReserve > 0 {
			kept = bytesText(s.cfg.diskReserve) + " kept free (set --disk-reserve)"
		}
		s.tell(j, fmt.Sprintf("job %d waits for disk space: a task may write %s (--disk-need), and %s is free with %s set aside for running tasks and %s. Running tasks continue.",
			j.ID, bytesText(j.DiskNeed), bytesText(free), bytesText(setAside), kept))
	}
}
