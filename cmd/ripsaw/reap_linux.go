package main

import (
	"syscall"
	"unsafe"
)

// awaitExit blocks until the child can be waited for, without reaping it.
// The loop collects the status, so a handover cannot lose it in transit.
// The os package uses the same call for Process.Wait.
func awaitExit(pid int) {
	const pPID = 1
	var info [128]byte // siginfo_t
	for {
		_, _, errno := syscall.Syscall6(syscall.SYS_WAITID, pPID, uintptr(pid), uintptr(unsafe.Pointer(&info[0])),
			syscall.WEXITED|syscall.WNOWAIT, 0, 0)
		if errno != syscall.EINTR {
			return
		}
	}
}

// maxRSS is a reaped child's largest resident set, which Linux gives in KiB.
func maxRSS(ru *syscall.Rusage) uint64 { return uint64(max(0, ru.Maxrss)) << 10 }
