package main

import (
	"time"

	"github.com/shreeve/ripsaw/internal/meter"
)

// cpuTicks is each logical CPU's cumulative busy and idle ticks, in CPU
// order, read when the overview was built (stamp, Unix milliseconds). It
// rides on every overview, capability cpu_ticks, so a viewer draws a
// per-CPU heatmap of any host from the feed alone. Linux reads /proc/stat
// (idle is idle plus iowait, busy the rest of the first eight fields);
// macOS reads host_processor_info (busy is user, nice and system).
type cpuTicks struct {
	Stamp int64    `json:"stamp"`
	Busy  []uint64 `json:"busy"`
	Idle  []uint64 `json:"idle"`
}

// cpuTicksMost bounds the field so a feed line stays well under 64 KiB.
const cpuTicksMost = 512

func readCPUTicks(now time.Time) *cpuTicks {
	busy, idle, err := meter.CPUTicks()
	if err != nil || len(busy) > cpuTicksMost {
		return nil
	}
	return &cpuTicks{Stamp: now.UnixMilli(), Busy: busy, Idle: idle}
}
