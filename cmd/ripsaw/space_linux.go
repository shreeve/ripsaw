package main

import "syscall"

// spaceUnit is the size of the units statfs counts free blocks in.
func spaceUnit(fs *syscall.Statfs_t) uint64 { return uint64(fs.Frsize) }
