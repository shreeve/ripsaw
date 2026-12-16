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
		sys := os.DirFS("/sys")
		before := readCounters(sys)
		t := time.NewTicker(watchSlow)
		defer t.Stop()
		for {
			select {
			case <-f.stop:
				return
			case <-t.C:
				after := readCounters(sys)
				f.latest.Store(after.since(before))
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
}

func readCounters(sys fs.FS) hostCounters {
	return hostCounters{time.Now(), devices(sys, "block"), devices(sys, "class/net")}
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
	return r
}
