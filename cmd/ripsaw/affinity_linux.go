package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"unsafe"
)

// The client resolves names once, then submits an ordinary foreground
// command. Even an older pool runs the placement step inside the attempt.
func place(r *request, target string) error {
	cpus := target
	if target[0] < '0' || target[0] > '9' {
		base, err := os.UserConfigDir()
		if err != nil {
			return err
		}
		path := filepath.Join(base, "ripsaw", "cpus.json")
		data, err := os.ReadFile(path)
		if err != nil {
			return fmt.Errorf("resolve --on %q: %w", target, err)
		}
		var groups map[string]string
		if err := json.Unmarshal(data, &groups); err != nil {
			return fmt.Errorf("%s: %w", path, err)
		}
		cpus = groups[target]
		if cpus == "" {
			return fmt.Errorf("unknown CPU group %q in %s", target, path)
		}
	}
	if _, err := parseMask(cpus); err != nil {
		return err
	}
	self, err := os.Executable()
	if err != nil {
		return err
	}
	r.Args = append([]string{"ripsaw", "_exec-on", cpus, r.Path}, r.Args...)
	r.Path = self
	r.Affinity = cpus
	return nil
}

// The mask passed to sched_setaffinity is an array of native unsigned longs.
type cpuMask [8192 / strconv.IntSize]uintptr

func parseMask(list string) (cpuMask, error) {
	var mask cpuMask
	prev := -1
	for _, part := range strings.Split(list, ",") {
		first, last, pair := strings.Cut(part, "-")
		if !pair {
			last = first
		}
		lo, e1 := strconv.ParseUint(first, 10, 13)
		hi, e2 := strconv.ParseUint(last, 10, 13)
		if e1 != nil || e2 != nil || int(lo) <= prev || hi < lo {
			return cpuMask{}, fmt.Errorf("invalid CPU list %q, use increasing disjoint ranges such as 0-2,6", list)
		}
		for i := lo; i <= hi; i++ {
			mask[i/strconv.IntSize] |= 1 << (i % strconv.IntSize)
		}
		prev = int(hi)
	}
	return mask, nil
}

func affinity(op uintptr, mask *cpuMask) error {
	_, _, err := syscall.RawSyscall(op, 0, unsafe.Sizeof(*mask), uintptr(unsafe.Pointer(mask)))
	if err != 0 {
		return err
	}
	return nil
}

// Only the new process changes affinity. Pin the goroutine to its thread
// through exec. Check both the inherited set and what the kernel granted:
// Linux may silently narrow a mask to a subset of available CPUs.
func execOn(cpus, path string, args []string) error {
	want, err := parseMask(cpus)
	if err != nil {
		return err
	}
	runtime.LockOSThread()
	var allowed, got cpuMask
	if err := affinity(syscall.SYS_SCHED_GETAFFINITY, &allowed); err != nil {
		return err
	}
	for i := range want {
		if want[i]&^allowed[i] != 0 {
			return fmt.Errorf("CPU list %s exceeds the worker's allowed CPUs", cpus)
		}
	}
	if err := affinity(syscall.SYS_SCHED_SETAFFINITY, &want); err != nil {
		return err
	}
	if err := affinity(syscall.SYS_SCHED_GETAFFINITY, &got); err != nil {
		return err
	}
	if got != want {
		return errors.New("kernel could not apply the full CPU list")
	}
	if err := os.Setenv("RIPSAW_CPUS", cpus); err != nil {
		return err
	}
	return syscall.Exec(path, args, os.Environ())
}
