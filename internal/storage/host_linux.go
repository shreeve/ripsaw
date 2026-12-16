package storage

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

func Host() Snapshot {
	start := time.Now()
	s := Snapshot{At: start}
	if b, e := os.ReadFile("/proc/pressure/io"); e == nil {
		s.FullUS = total(b, "full")
	}
	s.Duration = time.Since(start)
	return s
}

func birth(proc string) uint64 {
	data, e := os.ReadFile(filepath.Join(proc, "stat"))
	if e != nil {
		return 0
	}
	s := string(data)
	k := strings.LastIndex(s, ")")
	if k < 0 {
		return 0
	}
	cols := strings.Fields(s[k+1:])
	if len(cols) < 20 {
		return 0
	}
	tick, _ := strconv.ParseUint(cols[19], 10, 64)
	return tick
}

// Group reads a delegated attempt only. A pool without the io controller
// may have PSI but lack io.stat. Then match active PIDs across two reads.
// No controller or policy change is needed. Cap scanning for large groups.
func Group(dir string, identity uint64) Task {
	task := Task{Identity: identity}
	if dir == "" || identity == 0 {
		return task
	}
	b, err := os.ReadFile(filepath.Join(dir, "io.pressure"))
	if err != nil {
		return task
	}
	task.WaitUS = total(b, "some")
	if task.WaitUS == nil {
		return task
	}
	if b, err = os.ReadFile(filepath.Join(dir, "io.stat")); err == nil {
		task.Bytes = groupIO(b)
		if task.Bytes != nil {
			return task
		}
	}
	b, err = os.ReadFile(filepath.Join(dir, "cgroup.procs"))
	if err != nil {
		return task
	}
	names := strings.Fields(string(b))
	if len(names) == 0 || len(names) > 512 {
		return task
	}
	task.Members = make(map[int]Member)
	for _, name := range names {
		pid, e := strconv.Atoi(name)
		if e != nil || pid <= 1 {
			continue
		}
		proc := "/proc/" + strconv.Itoa(pid)
		start := birth(proc)
		if start == 0 {
			continue
		}
		d, e := os.ReadFile(proc + "/io")
		if e != nil {
			continue
		}
		x, ok := physical(d)
		if !ok || birth(proc) != start {
			continue
		}
		task.Members[pid] = Member{Start: start, Bytes: x}
	}
	return task
}
