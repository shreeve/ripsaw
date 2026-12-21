package main

import (
	"strconv"
	"time"

	"github.com/shreeve/ripsaw/internal/meter"
	"github.com/shreeve/ripsaw/internal/storage"
)

// hostRates says the watch feed sends this OS's disk and network rates.
const hostRates = true

// readHostCounters reads IOKit's block-storage statistics and each
// adapter's 64-bit byte counts, the counters the Mac app sampled itself
// before v0.5.1. Disks count bytes, and the time requests spent in
// service stands in for Linux's queue time.
func readHostCounters() hostCounters {
	c := hostCounters{at: time.Now(), diskUnit: 1}
	if s := storage.Host(); len(s.Devices) > 0 {
		c.block, c.activity = make(deviceCounters), make(map[string]diskActivity)
		for _, d := range s.Devices {
			name := strconv.FormatUint(d.ID, 10)
			c.block[name] = [2]uint64{d.Read.Bytes, d.Write.Bytes}
			c.activity[name] = diskActivity{writes: d.Write.Operations, queueMS: (d.Read.TimeNS + d.Write.TimeNS) / 1e6}
		}
	}
	if net, ok := meter.NetBytes(); ok {
		c.net = net
	}
	return c
}

// hostStall is unavailable: macOS has no io pressure reading.
func hostStall() *[3]float64 { return nil }
