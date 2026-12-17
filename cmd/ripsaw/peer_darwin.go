package main

import "syscall"

// LOCAL_PEERPID at level SOL_LOCAL, from <sys/un.h>.
func peerPID(fd int) (int, error) { return syscall.GetsockoptInt(fd, 0, 0x002) }
