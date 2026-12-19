package main

import (
	"syscall"
	"time"
)

// awaitExit blocks until the child can be waited for, without reaping it.
// The loop collects the status, so a handover cannot lose it in transit.
// waitid on Darwin also returns for a stopped child, so use kqueue.
func awaitExit(pid int) {
	kq, err := syscall.Kqueue()
	if err != nil {
		// The loop finds the child still running and watches again.
		time.Sleep(100 * time.Millisecond)
		return
	}
	defer syscall.Close(kq)
	change := make([]syscall.Kevent_t, 1)
	syscall.SetKevent(&change[0], pid, syscall.EVFILT_PROC, syscall.EV_ADD|syscall.EV_ONESHOT)
	change[0].Fflags = syscall.NOTE_EXIT
	events := make([]syscall.Kevent_t, 1)
	// ESRCH means it already exited and waits as a zombie. The timeout is
	// a backstop: the loop checks the child and watches again if needed.
	limit := syscall.NsecToTimespec(int64(30 * time.Second))
	for {
		n, err := syscall.Kevent(kq, change, events, &limit)
		if err != syscall.EINTR || n > 0 {
			return
		}
	}
}

// maxRSS is a reaped child's largest resident set, in bytes on macOS.
func maxRSS(ru *syscall.Rusage) uint64 { return uint64(max(0, ru.Maxrss)) }
