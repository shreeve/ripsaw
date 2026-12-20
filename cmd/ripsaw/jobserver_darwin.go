package main

import (
	"syscall"
	"time"
)

// waitReadable waits up to d for fd to have something to read.
func waitReadable(fd int, d time.Duration) bool {
	var set syscall.FdSet
	if fd >= len(set.Bits)*32 {
		time.Sleep(d)
		return false
	}
	set.Bits[fd/32] |= 1 << (uint(fd) % 32)
	tv := syscall.NsecToTimeval(d.Nanoseconds())
	return syscall.Select(fd+1, &set, nil, nil, &tv) == nil && set.Bits[fd/32]&(1<<(uint(fd)%32)) != 0
}
