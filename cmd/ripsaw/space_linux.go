package main

import (
	"path/filepath"
	"syscall"
)

// spaceUnit is the size of the units statfs counts free blocks in.
func spaceUnit(fs *syscall.Statfs_t) uint64 { return uint64(fs.Frsize) }

// mountPoint is where the filesystem that holds dir is mounted: the
// highest directory above dir on the same device. Linux's statfs does
// not name it.
func mountPoint(dir string, _ *syscall.Statfs_t) string {
	var st syscall.Stat_t
	if syscall.Stat(dir, &st) != nil {
		return dir
	}
	// A relative path would never reach "/": filepath.Dir(".") is ".".
	for dir = filepath.Clean(dir); ; {
		parent := filepath.Dir(dir)
		var up syscall.Stat_t
		if parent == dir || syscall.Stat(parent, &up) != nil || up.Dev != st.Dev {
			return dir
		}
		dir = parent
	}
}
