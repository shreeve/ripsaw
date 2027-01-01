package main

import (
	"math"
	"sync/atomic"
	"time"

	"github.com/shreeve/ripsaw/internal/meter"
)

// Host counters are for observers only. Neither the OS reads nor a slow
// device driver can hold the dispatch loop. Snapshots are immutable once sent.
// Each OS reads its own counters (counters_linux.go, counters_darwin.go);
// the rates and averages here are the same for all. A field an OS cannot
// measure stays absent.
type watchRates struct {
	at    time.Time
	Read  *uint64 `json:"disk_read_bps,omitempty"`
	Write *uint64 `json:"disk_write_bps,omitempty"`
	RX    *uint64 `json:"net_rx_bps,omitempty"`
	TX    *uint64 `json:"net_tx_bps,omitempty"`
	// The kernel's load average over 1, 5 and 15 minutes, as in uptime.
	CPULoad *[3]float64 `json:"cpu_load,omitempty"`
	// Disk load is the average number of requests in flight over the last
	// 10 seconds, 1 minute and 5 minutes, like the CPU load average.
	Load *[3]float64 `json:"disk_load,omitempty"`
	// The kernel's io "full" pressure: percent of time every non-idle task
	// waited on storage, averaged over 10 seconds, 1 minute and 5 minutes.
	Stall   *[3]float64 `json:"disk_stall_pct,omitempty"`
	Writes  *uint64     `json:"disk_write_iops,omitempty"`
	Flushes *uint64     `json:"disk_flush_iops,omitempty"`
	queue   *float64
}

type rateFeed struct {
	stop   chan struct{}
	latest atomic.Pointer[watchRates]
	memory atomic.Pointer[hostMemory]
	// hasMemory says this host's memory read worked at start, so hello
	// may offer host_memory: a host that cannot read it never promises it.
	hasMemory bool
}

// The host's memory, read on the rates sampler's tick (capability
// host_memory, v0.5.2): physical total and the host's available memory.
// The overview adds Ripsaw's share and what running tasks may grow into.
type hostMemory struct {
	at        time.Time
	Total     uint64 `json:"total_bytes"`
	Available uint64 `json:"available_bytes"`
	Jobs      uint64 `json:"jobs_bytes"`
	Reserved  uint64 `json:"reserved_bytes"`
}

func readHostMemory() *hostMemory {
	total, available, ok := meter.HostMemory()
	if !ok {
		return nil
	}
	return &hostMemory{at: time.Now(), Total: total, Available: available}
}

// currentMemory is the latest host memory reading, or nil if it is old.
func (f *rateFeed) offersMemory() bool { return f != nil && f.hasMemory }

func (f *rateFeed) currentMemory(now time.Time) *hostMemory {
	if f == nil {
		return nil
	}
	m := f.memory.Load()
	if m == nil || now.Sub(m.at) > 2*watchSlow {
		return nil
	}
	return m
}

func (f *rateFeed) current(now time.Time) *watchRates {
	if f == nil {
		return nil
	}
	r := f.latest.Load()
	if r == nil || now.Sub(r.at) > 2*watchSlow {
		return nil
	}
	return r
}

func startRates() *rateFeed {
	f := &rateFeed{stop: make(chan struct{})}
	first := readHostMemory()
	f.memory.Store(first)
	f.hasMemory = first != nil
	go func() {
		before := readHostCounters()
		var load loadAverage
		t := time.NewTicker(watchSlow)
		defer t.Stop()
		for {
			select {
			case <-f.stop:
				return
			case <-t.C:
				after := readHostCounters()
				r := after.since(before)
				if r != nil {
					r.Load = load.add(r.queue, after.at.Sub(before.at))
					r.Stall = hostStall()
					r.CPULoad = meter.LoadAverage()
				} else {
					load = loadAverage{}
				}
				f.latest.Store(r)
				f.memory.Store(readHostMemory())
				before = after
			}
		}
	}()
	return f
}

type deviceCounters map[string][2]uint64

// One reading of the host's disks and network adapters, by device. Block
// counters count diskUnit bytes each: 512-byte sectors on Linux, bytes on
// macOS.
type hostCounters struct {
	at         time.Time
	block, net deviceCounters
	activity   map[string]diskActivity
	diskUnit   float64
}

// Completed writes, completed flushes and the weighted milliseconds requests
// spent queued or in service. That last total grows by the number in flight
// each millisecond, so its rate is the disk's average queue length. macOS
// counts the time each request spent in service, which by the same sum is
// the average number in flight, and no flushes.
type diskActivity struct {
	writes, queueMS, flushes uint64
	flushed                  bool
}

// Reset one source on a partial scan, a device change or counter regression.
// Subtract before converting to float so large lifetime totals stay precise.
func (d deviceCounters) rates(old deviceCounters, scale float64) (*uint64, *uint64) {
	if len(d) == 0 || len(d) != len(old) {
		return nil, nil
	}
	var a, b float64
	for name, v := range d {
		prev, ok := old[name]
		if !ok || v[0] < prev[0] || v[1] < prev[1] {
			return nil, nil
		}
		a += float64(v[0] - prev[0])
		b += float64(v[1] - prev[1])
	}
	a, b = math.Round(a*scale), math.Round(b*scale)
	if a >= 1<<64 || b >= 1<<64 {
		return nil, nil
	}
	x, y := uint64(a), uint64(b)
	return &x, &y
}

func (c hostCounters) since(old hostCounters) *watchRates {
	dt := c.at.Sub(old.at)
	if dt < watchSlow/2 || dt > 2*watchSlow {
		return nil
	}
	r := &watchRates{at: c.at}
	r.Read, r.Write = c.block.rates(old.block, c.diskUnit/dt.Seconds())
	r.RX, r.TX = c.net.rates(old.net, 1/dt.Seconds())
	if r.Read == nil && r.RX == nil {
		return nil
	}
	if r.Read != nil {
		r.queue, r.Writes, r.Flushes = c.activitySince(old, dt)
	}
	return r
}

func (c hostCounters) activitySince(old hostCounters, dt time.Duration) (*float64, *uint64, *uint64) {
	if len(c.activity) == 0 || len(c.activity) != len(old.activity) {
		return nil, nil, nil
	}
	var writes, queue, flushes uint64
	flushed := true
	for name, a := range c.activity {
		b, ok := old.activity[name]
		if !ok || a.writes < b.writes || a.queueMS < b.queueMS || a.flushes < b.flushes {
			return nil, nil, nil
		}
		writes += a.writes - b.writes
		queue += a.queueMS - b.queueMS
		flushes += a.flushes - b.flushes
		flushed = flushed && a.flushed && b.flushed
	}
	ms := float64(dt.Milliseconds())
	q := float64(queue) / ms
	w := uint64(math.Round(float64(writes) * 1000 / ms))
	if !flushed {
		return &q, &w, nil
	}
	f := uint64(math.Round(float64(flushes) * 1000 / ms))
	return &q, &w, &f
}

// Exponentially damped averages over 10 s, 1 min and 5 min, as the kernel
// computes the CPU load average. The first sample seeds all three.
type loadAverage struct {
	values [3]float64
	seeded bool
}

var loadSpans = [3]time.Duration{10 * time.Second, time.Minute, 5 * time.Minute}

func (l *loadAverage) add(queue *float64, dt time.Duration) *[3]float64 {
	if queue == nil {
		*l = loadAverage{}
		return nil
	}
	for i, span := range loadSpans {
		if !l.seeded {
			l.values[i] = *queue
			continue
		}
		keep := math.Exp(-dt.Seconds() / span.Seconds())
		l.values[i] = l.values[i]*keep + *queue*(1-keep)
	}
	l.seeded = true
	out := l.values
	for i := range out {
		out[i] = math.Round(out[i]*100) / 100
	}
	return &out
}
