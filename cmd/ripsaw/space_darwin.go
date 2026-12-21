package main

import "syscall"

// spaceUnit is the size of the units statfs counts free blocks in.
func spaceUnit(fs *syscall.Statfs_t) uint64 { return uint64(fs.Bsize) }

// mountPoint is where the filesystem statfs read is mounted. Walking up
// the path would stop at a firmlink: /Users is on /System/Volumes/Data.
func mountPoint(_ string, fs *syscall.Statfs_t) string {
	b := make([]byte, 0, len(fs.Mntonname))
	for _, c := range fs.Mntonname {
		if c == 0 {
			break
		}
		b = append(b, byte(c))
	}
	return string(b)
}
