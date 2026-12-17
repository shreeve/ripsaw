package main

import (
	"errors"
	"io/fs"
	"math"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

// Linux host counters are for observers only. Neither sysfs reads nor a slow
// device driver can hold the dispatch loop. Snapshots are immutable once sent.
type watchRates struct {
	at    time.Time
	Read  *uint64 `json:"disk_read_bps,omitempty"`
	Write *uint64 `json:"disk_write_bps,omitempty"`
	RX    *uint64 `json:"net_rx_bps,omitempty"`
	TX    *uint64 `json:"net_tx_bps,omitempty"`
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
	go func() {
		sys, proc := os.DirFS("/sys"), os.DirFS("/proc")
		before := readCounters(sys)
		var load loadAverage
		t := time.NewTicker(watchSlow)
		defer t.Stop()
		for {
			select {
			case <-f.stop:
				return
			case <-t.C:
				after := readCounters(sys)
				r := after.since(before)
				if r != nil {
					r.Load = load.add(r.queue, after.at.Sub(before.at))
					r.Stall = ioStall(proc)
				} else {
					load = loadAverage{}
				}
				f.latest.Store(r)
				before = after
			}
		}
	}()
	return f
}

type deviceCounters map[string][2]uint64

type hostCounters struct {
	at         time.Time
	block, net deviceCounters
	activity   map[string]diskActivity
}

// Completed writes, completed flushes and the weighted milliseconds requests
// spent queued or in service. That last total grows by the number in flight
// each millisecond, so its rate is the disk's average queue length.
type diskActivity struct {
	writes, queueMS, flushes uint64
	flushed                  bool
}

func readCounters(sys fs.FS) hostCounters {
	c := hostCounters{at: time.Now(), net: devices(sys, "class/net")}
	c.block, c.activity = blockDevices(sys)
	return c
}

func blockDevices(sys fs.FS) (deviceCounters, map[string]diskActivity) {
	block := devices(sys, "block")
	if block == nil {
		return nil, nil
	}
	activity := make(map[string]diskActivity, len(block))
	for name := range block {
		data, err := fs.ReadFile(sys, "block/"+name+"/stat")
		fields := strings.Fields(string(data))
		if err != nil || len(fields) < 11 {
			return block, nil
		}
		var a diskActivity
		var ew, eq error
		a.writes, ew = strconv.ParseUint(fields[4], 10, 64)
		a.queueMS, eq = strconv.ParseUint(fields[10], 10, 64)
		if ew != nil || eq != nil {
			return block, nil
		}
		// Flush counts arrived in Linux 5.5.
		if len(fields) >= 17 {
			n, err := strconv.ParseUint(fields[15], 10, 64)
			a.flushes, a.flushed = n, err == nil
		}
		activity[name] = a
	}
	return block, activity
}

// Whole device-backed disks and adapters only. Skip partitions, loopback,
// bridges and stacked virtual devices to avoid counting the same work twice.
func devices(sys fs.FS, dir string) deviceCounters {
	entries, err := fs.ReadDir(sys, dir)
	if err != nil {
		return nil
	}
	values := make(deviceCounters)
	for _, e := range entries {
		path := dir + "/" + e.Name()
		if _, err := fs.Stat(sys, path+"/device"); errors.Is(err, fs.ErrNotExist) {
			continue
		} else if err != nil {
			return nil
		}
		var a, b string
		if dir == "block" {
			data, err := fs.ReadFile(sys, path+"/stat")
			fields := strings.Fields(string(data))
			if err != nil || len(fields) < 7 {
				return nil
			}
			a, b = fields[2], fields[6]
		} else {
			r, er := fs.ReadFile(sys, path+"/statistics/rx_bytes")
			w, ew := fs.ReadFile(sys, path+"/statistics/tx_bytes")
			if er != nil || ew != nil {
				return nil
			}
			a, b = strings.TrimSpace(string(r)), strings.TrimSpace(string(w))
		}
		x, ex := strconv.ParseUint(a, 10, 64)
		y, ey := strconv.ParseUint(b, 10, 64)
		if ex != nil || ey != nil {
			return nil
		}
		values[e.Name()] = [2]uint64{x, y}
	}
	return values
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
	// Linux block stat reports sectors of 512 bytes, even on 4K drives.
	r.Read, r.Write = c.block.rates(old.block, 512/dt.Seconds())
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

// The "full" line of /proc/pressure/io: avg10, avg60 and avg300 in percent.
func ioStall(proc fs.FS) *[3]float64 {
	data, err := fs.ReadFile(proc, "pressure/io")
	if err != nil {
		return nil
	}
	for _, line := range strings.Split(string(data), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 4 || fields[0] != "full" {
			continue
		}
		var out [3]float64
		for i, key := range []string{"avg10", "avg60", "avg300"} {
			k, v, ok := strings.Cut(fields[i+1], "=")
			n, err := strconv.ParseFloat(v, 64)
			if !ok || k != key || err != nil || n < 0 || n > 100 {
				return nil
			}
			out[i] = n
		}
		return &out
	}
	return nil
}
