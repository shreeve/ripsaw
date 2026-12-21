package main

import (
	"sync/atomic"
	"time"

	"github.com/shreeve/ripsaw/internal/meter"
)

// cpuTicks is each logical CPU's cumulative busy and idle ticks, in CPU
// order, read at stamp (Unix milliseconds). It rides on every overview,
// capability cpu_ticks, so a viewer draws a per-CPU heatmap of any host
// from the feed alone. Linux reads /proc/stat (idle is idle plus iowait,
// busy the rest of the first eight fields; an offline CPU reads 0 and 0);
// macOS reads host_processor_info (busy is user, nice and system).
type cpuTicks struct {
	Stamp int64    `json:"stamp"`
	Busy  []uint64 `json:"busy"`
	Idle  []uint64 `json:"idle"`
}

// cpuTicksMost bounds the field so a feed line stays well under 64 KiB.
const cpuTicksMost = 512

// tickFeed reads the per-CPU ticks off the dispatch loop, like the rates
// sampler: on a large Linux host one /proc/stat read can take
// milliseconds. The first observer starts it and the last one stops it.
type tickFeed struct {
	stop   chan struct{}
	latest atomic.Pointer[cpuTicks]
}

func startTicks() *tickFeed {
	f := &tickFeed{stop: make(chan struct{})}
	go func() {
		t := time.NewTicker(watchFast)
		defer t.Stop()
		for {
			f.latest.Store(readCPUTicks(time.Now()))
			select {
			case <-f.stop:
				return
			case <-t.C:
			}
		}
	}()
	return f
}

// current is the latest reading, or none once it is older than a second.
func (f *tickFeed) current(now time.Time) *cpuTicks {
	if f == nil {
		return nil
	}
	c := f.latest.Load()
	if c == nil || now.UnixMilli()-c.Stamp > watchSlow.Milliseconds() {
		return nil
	}
	return c
}

func readCPUTicks(now time.Time) *cpuTicks {
	busy, idle, err := meter.CPUTicks()
	if err != nil || len(busy) > cpuTicksMost {
		return nil
	}
	return &cpuTicks{Stamp: now.UnixMilli(), Busy: busy, Idle: idle}
}
