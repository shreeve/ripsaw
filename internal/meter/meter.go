// Package meter reads cumulative CPU time for dedicated task sessions.
// Each command starts a fresh session whose ID is its root process ID.
// On macOS a task also includes its root's descendants in other sessions
// (see lineage).
package meter

import (
	"math"
	"time"

	"github.com/shreeve/ripsaw/internal/storage"
)

// Reading omits a session on a failed read, rather than manufacturing idle time.
type Reading struct {
	CPU      map[int]time.Duration
	sessions map[int]family
	// macOS: members outside the session whose CPU can no longer be read.
	// The session meter treats them as departed.
	unreadable map[int]bool
	live       map[int]map[int]activity
	IO         map[int]storage.Task
	Members    map[int][]int     // session membership for optional Linux diagnostics
	Memory     map[int]Footprint // each task session's memory: physical footprint on macOS, resident set on Linux
}

// Footprint is a task session's memory and the processes that hold it, so
// the macOS watchdog can stop every one of them.
type Footprint struct {
	Bytes uint64
	PIDs  []int
}

func targets(roots []int) map[int]bool {
	ids := make(map[int]bool, len(roots))
	for _, pid := range roots {
		ids[pid] = true
	}
	return ids
}

// Host is an independent cross-check. It includes unrelated work and never
// grants or takes tokens. Values are logical CPU equivalents.
type Host struct {
	CPUs int     `json:"cpus"`
	Busy float64 `json:"busy"`
	Idle float64 `json:"idle"`
	// Threads running or ready to run, averaged over about 5 seconds. Above
	// CPUs, the rest are waiting for a turn. It never changes admission.
	Runnable *float64 `json:"runnable_threads,omitempty"`
}

type Counters struct {
	busy, idle uint64
	cpus       int
	at         time.Time
	runnable   float64 // below 0 if unknown
	averaged   bool    // by the kernel, as on macOS
}

const runnableSpan = 5 * time.Second

// Since also folds the earlier average into c, so the caller must keep c as
// the next call's old.
func (c *Counters) Since(old Counters) *Host {
	if c.cpus == 0 || c.cpus != old.cpus || c.busy < old.busy || c.idle < old.idle {
		return nil
	}
	work, idle := c.busy-old.busy, c.idle-old.idle
	if work+idle == 0 {
		return nil
	}
	active := float64(c.cpus) * float64(work) / float64(work+idle)
	host := &Host{CPUs: c.cpus, Busy: active, Idle: float64(c.cpus) - active}
	if c.runnable >= 0 {
		if gap := c.at.Sub(old.at); !c.averaged && old.runnable >= 0 && gap >= 0 {
			keep := math.Exp(-gap.Seconds() / runnableSpan.Seconds())
			c.runnable = keep*old.runnable + (1-keep)*c.runnable
		}
		runnable := c.runnable
		host.Runnable = &runnable
	}
	return host
}
