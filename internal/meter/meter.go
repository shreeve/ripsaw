// Package meter reads cumulative CPU time for dedicated task sessions.
// Each command starts a fresh session whose ID is its root process ID.
package meter

import "time"

// Reading omits a session on a failed read, rather than manufacturing idle time.
type Reading struct {
	CPU      map[int]time.Duration
	Pressure bool
}

func targets(roots []int) map[int]bool {
	ids := make(map[int]bool, len(roots))
	for _, pid := range roots {
		ids[pid] = true
	}
	return ids
}
