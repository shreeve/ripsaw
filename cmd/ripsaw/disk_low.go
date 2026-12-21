package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"
)

// Low-disk warning. On 2026-12-21 pop's data volume reached 0 bytes free
// with no warning, and every command failed. The disk reserve guards only
// runs that declare --disk-need, so the pool also reads, every few seconds
// and off the dispatch loop, the free space of the filesystems it can see:
// its own directory, its home and temporary directory, and each live
// task's working directory and TMPDIR, one reading per device. One below
// the host's reserve (diskLowDefault with the default reserve) is named in
// status and the watch feed. It warns only: nothing new is held.

// diskLowEvery is how often the pool reads free space for the warning.
const diskLowEvery = 5 * time.Second

// diskLowDefault is the warning level while the reserve is the default:
// the 2 GiB reserve is room for the system, so warn before it is reached.
const diskLowDefault = 5 << 30

// diskLow is a filesystem with less free space than the warning level.
type diskLow struct {
	Mount     string `json:"mount"`
	Free      uint64 `json:"free_bytes"`
	Threshold uint64 `json:"threshold_bytes"`
}

type lowRequest struct {
	paths     []string
	threshold uint64
}

// lowDisk is the latest warning, written by its sampler goroutine.
type lowDisk struct {
	mu  sync.Mutex
	low []diskLow
	at  time.Time // when the loop last asked for a reading
}

func (d *lowDisk) current() []diskLow {
	d.mu.Lock()
	defer d.mu.Unlock()
	return slices.Clone(d.low)
}

// sample reads each request's paths until the channel closes. A slow
// filesystem blocks only this goroutine: the loop never waits to send.
func (d *lowDisk) sample(requests <-chan lowRequest) {
	for r := range requests {
		low := lowSpace(r.paths, r.threshold)
		d.mu.Lock()
		d.low = low
		d.mu.Unlock()
	}
}

// lowSpace names each filesystem among paths, once per device, with less
// than threshold free.
func lowSpace(paths []string, threshold uint64) []diskLow {
	seen := make(map[uint64]bool)
	var low []diskLow
	for _, dir := range paths {
		if !filepath.IsAbs(dir) {
			continue // relative to what? The pool's directory is not the task's.
		}
		var st syscall.Stat_t
		var fs syscall.Statfs_t
		if syscall.Stat(dir, &st) != nil || seen[uint64(st.Dev)] || syscall.Statfs(dir, &fs) != nil {
			continue
		}
		seen[uint64(st.Dev)] = true
		if free := fs.Bavail * spaceUnit(&fs); free < threshold {
			low = append(low, diskLow{Mount: mountPoint(dir, &fs), Free: free, Threshold: threshold})
		}
	}
	return low
}

// diskThreshold is the warning level: the host's reserve, or
// diskLowDefault while the reserve is the default.
func (s *server) diskThreshold() uint64 {
	if s.cfg.diskReserve > 0 {
		return s.cfg.diskReserve
	}
	return diskLowDefault
}

// checkDisk asks the sampler for a reading every diskLowEvery, without
// waiting for it: a request still being read drops this one.
func (s *server) checkDisk(now time.Time, requests chan<- lowRequest) {
	if now.Sub(s.lowDisk.at) < diskLowEvery {
		return
	}
	s.lowDisk.at = now
	paths := []string{os.TempDir()}
	if s.listener != nil {
		paths = append(paths, filepath.Dir(s.listener.Addr().String()))
	}
	if home, err := os.UserHomeDir(); err == nil {
		paths = append(paths, home)
	}
	for t := range s.procs {
		if b := s.jobs[t.Job]; b != nil && b.client != nil {
			paths = append(paths, b.client.Dir)
			for _, kv := range b.client.Env {
				if v, ok := strings.CutPrefix(kv, "TMPDIR="); ok && v != "" {
					// A relative TMPDIR is the task's, from its directory.
					if !filepath.IsAbs(v) {
						v = filepath.Join(b.client.Dir, v)
					}
					paths = append(paths, v)
				}
			}
		}
	}
	slices.Sort(paths)
	select {
	case requests <- lowRequest{slices.Compact(paths), s.diskThreshold()}:
	default:
	}
}
