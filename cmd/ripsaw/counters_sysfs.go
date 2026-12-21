package main

import (
	"errors"
	"io/fs"
	"strconv"
	"strings"
	"time"
)

// Linux's host counters, from /sys and /proc. They are plain file reads,
// built on every OS so tests can feed them a fake file system; only
// counters_linux.go reads the real ones.

// readCounters reads Linux's sysfs. Block stat counts sectors of 512 bytes,
// even on 4K drives.
func readCounters(sys fs.FS) hostCounters {
	c := hostCounters{at: time.Now(), net: devices(sys, "class/net"), diskUnit: 512}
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
