package main

import (
	"syscall"
	"time"
)

// waitReadable waits up to d for fd to have something to read.
func waitReadable(fd int, d time.Duration) bool {
	var set syscall.FdSet
	if fd >= len(set.Bits)*64 {
		time.Sleep(d)
		return false
	}
	set.Bits[fd/64] |= 1 << (uint(fd) % 64)
	tv := syscall.NsecToTimeval(d.Nanoseconds())
	n, err := syscall.Select(fd+1, &set, nil, nil, &tv)
	return err == nil && n > 0
}
