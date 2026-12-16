package main

import (
	"fmt"
	"runtime/debug"
	"sync"
)

// Set only by the release build. The Git revision is still the identity
// used to compare a client with an already running pool.
var releaseTag string

// Read the build embedded in this process. The file it started from might
// already have been replaced, and the client and pool can be different builds.
var buildVersion = sync.OnceValue(func() string {
	info, ok := debug.ReadBuildInfo()
	if !ok {
		return "unknown"
	}
	var rev, suffix string
	for _, s := range info.Settings {
		switch s.Key {
		case "vcs.revision":
			rev = s.Value
		case "vcs.modified":
			if s.Value == "true" {
				suffix = "+modified"
			}
		}
	}
	if rev == "" {
		rev = info.Main.Version
	}
	if rev == "" || rev == "(devel)" {
		return "unknown"
	}
	return rev + suffix
})

func (v *snapshot) versionLine() string {
	pool := v.PoolVersion
	if pool == "" {
		pool = "unreported"
	}
	line := fmt.Sprintf("Pool   %s (PID %d)", pool, v.PID)
	if v.Draining {
		line += " · draining for " + v.PendingRelease + " (new submissions waiting)"
	} else if v.PendingRelease != "" {
		line += " · switching to " + v.PendingRelease + " when idle"
	}
	return line
}
