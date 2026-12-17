package main

import (
	"errors"
	"fmt"
	"os"
	"runtime"
	"strconv"
	"syscall"
	"unsafe"

	"github.com/shreeve/ripsaw/internal/cpuset"
)

// Placement runs inside the attempt, so even an older pool applies it.
func place(r *request, cpus string) error {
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
	set, err := cpuset.Parse(list)
	if err != nil {
		return cpuMask{}, err
	}
	return maskOf(set), nil
}

func maskOf(set cpuset.Set) (mask cpuMask) {
	for _, cpu := range set {
		mask[cpu/strconv.IntSize] |= 1 << (cpu % strconv.IntSize)
	}
	return mask
}

func setOf(mask cpuMask) cpuset.Set {
	var set cpuset.Set
	for i, word := range mask {
		for bit := 0; word != 0; bit++ {
			if word&1 != 0 {
				set = append(set, i*strconv.IntSize+bit)
			}
			word >>= 1
		}
	}
	return set
}

func affinity(op uintptr, mask *cpuMask) error { return threadAffinity(op, 0, mask) }

// threadAffinity reads or sets one thread's mask. Zero means the caller.
func threadAffinity(op uintptr, tid int, mask *cpuMask) error {
	_, _, err := syscall.RawSyscall(op, uintptr(tid), unsafe.Sizeof(*mask), uintptr(unsafe.Pointer(mask)))
	if err != 0 {
		return err
	}
	return nil
}

// Only the new process changes affinity. Pin the goroutine to its thread
// through exec. Check both the inherited set and what the kernel granted:
// Linux may silently narrow a mask to a subset of available CPUs. A task
// the pool keeps off a solo's reserved CPUs is not told about it.
func execOn(cpus, path string, args []string, export bool) error {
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
	if !export {
		return syscall.Exec(path, args, os.Environ())
	}
	if err := os.Setenv("RIPSAW_CPUS", cpus); err != nil {
		return err
	}
	return syscall.Exec(path, args, os.Environ())
}
