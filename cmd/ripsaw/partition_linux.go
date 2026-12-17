package main

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strconv"
	"strings"
	"syscall"

	"github.com/shreeve/ripsaw/internal/cpuset"
	"github.com/shreeve/ripsaw/internal/pool"
)

// ownCPUs is the pool's own affinity, or nil if unreadable.
func ownCPUs() cpuset.Set {
	var mask cpuMask
	if threadAffinity(syscall.SYS_SCHED_GETAFFINITY, os.Getpid(), &mask) != nil {
		return nil
	}
	return setOf(mask)
}

// families lists the processes of each task, read fresh. A delegated attempt
// owns its whole cgroup subtree. A session task is every process in the
// session it started, found in one scan of /proc for all of them.
func (s *server) families(tasks []*pool.Task) map[*pool.Task][]int {
	out := make(map[*pool.Task][]int, len(tasks))
	sessions := make(map[int]*pool.Task)
	for _, t := range tasks {
		r := s.procs[t]
		if r == nil {
			continue
		}
		if r.group != nil {
			out[t] = r.group.PIDs()
		} else {
			sessions[r.pid] = t
			out[t] = []int{r.pid}
		}
	}
	if len(sessions) == 0 {
		return out
	}
	entries, _ := os.ReadDir("/proc")
	for _, e := range entries {
		pid, err := strconv.Atoi(e.Name())
		if err != nil {
			continue
		}
		data, err := os.ReadFile("/proc/" + e.Name() + "/stat")
		if err != nil {
			continue
		}
		if t := sessions[sessionOf(string(data))]; t != nil && pid != s.procs[t].pid {
			out[t] = append(out[t], pid)
		}
	}
	return out
}

// sessionOf reads the session ID from /proc/PID/stat. The command name may
// contain spaces or parentheses, so count fields after the last ')'.
func sessionOf(stat string) int {
	i := strings.LastIndexByte(stat, ')')
	if i < 0 {
		return 0
	}
	f := strings.Fields(stat[i+1:])
	if len(f) < 4 {
		return 0
	}
	sid, _ := strconv.Atoi(f[3]) // state, ppid, pgrp, session
	return sid
}

func threads(pid int) ([]int, error) {
	entries, err := os.ReadDir("/proc/" + strconv.Itoa(pid) + "/task")
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	var tids []int
	for _, e := range entries {
		if tid, err := strconv.Atoi(e.Name()); err == nil {
			tids = append(tids, tid)
		}
	}
	return tids, err
}

// moveOff removes the reserved CPUs from every thread's mask and records what
// it removed. It returns how many threads it changed. A thread allowed only
// reserved CPUs, or one the kernel refuses to change, is an error: its task
// must drain instead. A thread that exits meanwhile is skipped.
func moveOff(pids []int, reserved cpuset.Set, moved map[int]cpuset.Set) (int, error) {
	r := maskOf(reserved)
	changed := 0
	for _, pid := range pids {
		tids, err := threads(pid)
		if err != nil {
			return changed, err
		}
		for _, tid := range tids {
			var m cpuMask
			if err := threadAffinity(syscall.SYS_SCHED_GETAFFINITY, tid, &m); err != nil {
				if errors.Is(err, syscall.ESRCH) {
					continue
				}
				return changed, fmt.Errorf("read thread %d: %w", tid, err)
			}
			var next, took cpuMask
			hit, rest := false, false
			for i := range m {
				next[i], took[i] = m[i]&^r[i], m[i]&r[i]
				hit = hit || took[i] != 0
				rest = rest || next[i] != 0
			}
			if !hit {
				continue
			}
			if !rest {
				return changed, fmt.Errorf("thread %d may run only on reserved CPUs", tid)
			}
			if err := threadAffinity(syscall.SYS_SCHED_SETAFFINITY, tid, &next); err != nil {
				if errors.Is(err, syscall.ESRCH) {
					continue
				}
				return changed, fmt.Errorf("move thread %d: %w", tid, err)
			}
			if prev, ok := moved[tid]; ok {
				took = maskOf(prev)
				for i := range m {
					took[i] |= m[i] & r[i]
				}
			}
			moved[tid] = setOf(took)
			changed++
		}
	}
	return changed, nil
}

// moveBack restores what moveOff and the launch wrapper removed. A thread
// born during the reservation has no record. If its mask is exactly the
// pool's CPUs less the reserved ones, it inherited the narrowing and gets
// the reserved CPUs back. Any other mask was the program's own choice.
// Errors are ignored: the task keeps running either way.
func moveBack(pids []int, reserved, base cpuset.Set, moved map[int]cpuset.Set) {
	narrowed := maskOf(base.Minus(reserved))
	back := maskOf(base)
	for i := range back {
		back[i] &^= narrowed[i]
	}
	for _, pid := range pids {
		tids, _ := threads(pid)
		for _, tid := range tids {
			var m cpuMask
			if threadAffinity(syscall.SYS_SCHED_GETAFFINITY, tid, &m) != nil {
				continue
			}
			add := back
			if took, ok := moved[tid]; ok {
				add = maskOf(took)
			} else if m != narrowed {
				continue
			}
			for i := range m {
				m[i] |= add[i]
			}
			threadAffinity(syscall.SYS_SCHED_SETAFFINITY, tid, &m)
		}
	}
}
