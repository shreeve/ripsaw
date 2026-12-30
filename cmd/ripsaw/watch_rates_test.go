package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"reflect"
	"runtime"
	"slices"
	"testing"
	"testing/fstest"
	"time"

	"github.com/shreeve/ripsaw/internal/meter"
	"github.com/shreeve/ripsaw/internal/pool"
)

func TestWatchRateSources(t *testing.T) {
	sys := fstest.MapFS{
		"block/nvme0n1/device/id":            {},
		"block/nvme0n1/stat":                 {Data: []byte("9 2 101 4 7 8 201 0\n")},
		"block/nvme0n1/nvme0n1p1/stat":       {Data: []byte("1 1 301 1 1 1 401")},
		"block/vda/device/id":                {},
		"block/vda/stat":                     {Data: []byte("0 0 0 0 0 0 0")},
		"block/loop0/stat":                   {Data: []byte("0 0 0 0 0 0 0")},
		"class/net/lo/statistics/rx_bytes":   {Data: []byte("42")},
		"class/net/ens3/device/id":           {},
		"class/net/ens3/statistics/rx_bytes": {Data: []byte("9007199254740992\n")},
		"class/net/ens3/statistics/tx_bytes": {Data: []byte("80\n")},
	}
	before := readCounters(sys)
	if len(before.block) != 2 || len(before.net) != 1 {
		t.Fatal(before)
	}
	sys["block/nvme0n1/stat"].Data = []byte("9 2 103 4 7 8 201 0\n")
	sys["block/vda/stat"].Data = []byte("0 0 1 0 0 0 0")
	sys["class/net/ens3/statistics/rx_bytes"].Data = []byte("9007199254740995\n")
	sys["class/net/ens3/statistics/tx_bytes"].Data = []byte("95\n")
	after := readCounters(sys)
	after.at = before.at.Add(1500 * time.Millisecond)
	f := &rateFeed{}
	f.latest.Store(after.since(before))
	s := observationPool(2)
	s.watch.rates = f
	r := s.overview(after.at).Rates
	b, err := json.Marshal(r)
	if err != nil || string(b) != `{"disk_read_bps":1024,"disk_write_bps":0,"net_rx_bps":2,"net_tx_bps":10}` {
		t.Fatalf("%s %v", b, err)
	}
	if f.current(after.at.Add(3*time.Second)) != nil {
		t.Fatal("stale sample")
	}

	sys["block/vda/stat"].Data = []byte("bad")
	broken := readCounters(sys)
	broken.at = after.at.Add(time.Second)
	r = broken.since(after)
	if r == nil || r.Read != nil || r.Write != nil || r.TX == nil || *r.TX != 0 {
		t.Fatal("partial read affected network", r)
	}
	delete(sys, "class/net/ens3/statistics/rx_bytes")
	if readCounters(sys).net != nil {
		t.Fatal("incomplete network reading")
	}
}

func TestWatchRateReset(t *testing.T) {
	a := hostCounters{at: time.Now(), block: deviceCounters{"a": {9, 10}}}
	for _, changed := range []deviceCounters{nil, {"b": {100, 100}}, {"a": {8, 100}}, {"a": {12, 5}}, {"a": {10, 11}, "b": {1, 1}}} {
		b := hostCounters{at: a.at.Add(time.Second), block: changed}
		if b.since(a) != nil {
			t.Fatalf("invalid baseline %v", changed)
		}
	}
	b := a
	if b.since(a) != nil {
		t.Fatal("duplicate sample")
	}
	b.at = a.at.Add(3 * time.Second)
	if b.since(a) != nil {
		t.Fatal("stalled source")
	}
	b.at = a.at.Add(time.Second)
	if b.since(a) == nil {
		t.Fatal("no recovery")
	}
}

func TestWatchRateLifetime(t *testing.T) {
	s := observationPool(2)
	w1, w2 := newWatcher(watchFast), newWatcher(watchSlow)
	s.subscribe(w1)
	defer s.watch.stop()
	f := s.watch.rates
	if (f != nil) != hostRates {
		t.Fatal("wrong platform")
	}
	s.subscribe(w2)
	s.watch.leave(w1)
	if s.watch.rates != f {
		t.Fatal("feed not shared")
	}
	s.watch.leave(w2)
	if s.watch.rates != nil {
		t.Fatal("feed still active")
	}
	if f != nil {
		select {
		case <-f.stop:
		default:
			t.Fatal("sampler not stopped")
		}
	}
}

func TestWatchDiskLoad(t *testing.T) {
	stat := func(writes, queue, flushes int) []byte {
		return []byte(fmt.Sprintf("1 0 8 1 %d 0 16 9 0 5 %d 0 0 0 0 %d 4\n", writes, queue, flushes))
	}
	sys := fstest.MapFS{
		"block/nvme0n1/device/id": {},
		"block/nvme0n1/stat":      {Data: stat(100, 5000, 10)},
		"block/sda/device/id":     {},
		"block/sda/stat":          {Data: stat(0, 0, 0)},
	}
	before := readCounters(sys)
	sys["block/nvme0n1/stat"].Data = stat(950, 7000, 70)
	sys["block/sda/stat"].Data = stat(50, 600, 0)
	after := readCounters(sys)
	after.at = before.at.Add(time.Second)
	r := after.since(before)
	if r == nil || r.queue == nil || *r.queue != 2.6 || *r.Writes != 900 || *r.Flushes != 60 {
		t.Fatalf("%+v", r)
	}

	// Kernels before 5.5 report no flushes: keep the load, drop the flush rate.
	sys["block/sda/stat"].Data = []byte("1 0 8 1 60 0 16 9 0 5 700\n")
	older := readCounters(sys)
	older.at = after.at.Add(time.Second)
	if r := older.since(after); r == nil || r.queue == nil || r.Flushes != nil {
		t.Fatalf("%+v", r)
	}

	var l loadAverage
	q := 4.0
	if v := l.add(&q, time.Second); *v != [3]float64{4, 4, 4} {
		t.Fatal(v)
	}
	q = 0
	v := l.add(&q, time.Second)
	if !(v[0] < v[1] && v[1] < v[2] && v[2] < 4) || v[0] != 3.62 {
		t.Fatal(v)
	}
	if l.add(nil, time.Second) != nil || l.seeded {
		t.Fatal("a missing sample must reset the averages")
	}
}

func TestWatchDiskStall(t *testing.T) {
	proc := fstest.MapFS{"pressure/io": {Data: []byte(
		"some avg10=80.10 avg60=70.00 avg300=50.25 total=123\nfull avg10=46.00 avg60=38.50 avg300=30.00 total=99\n")}}
	if v := ioStall(proc); v == nil || *v != [3]float64{46, 38.5, 30} {
		t.Fatal(v)
	}
	proc["pressure/io"].Data = []byte("some avg10=1.00 avg60=1.00 avg300=1.00 total=1\n")
	if ioStall(proc) != nil {
		t.Fatal("no full line")
	}
	if ioStall(fstest.MapFS{}) != nil {
		t.Fatal("no pressure file")
	}
}

// The host's own counter reader, on Linux and macOS alike: two readings a
// second apart give rates, none negative (they are unsigned), and a disk
// or network rate where the host has one.
func TestHostCounters(t *testing.T) {
	if !hostRates {
		t.Skip("no host counters on " + runtime.GOOS)
	}
	before := readHostCounters()
	if before.block == nil && before.net == nil {
		t.Fatal("no disk or network counters")
	}
	time.Sleep(time.Second)
	r := readHostCounters().since(before)
	if r == nil || (r.Read == nil) != (before.block == nil) || (r.RX == nil) != (before.net == nil) {
		t.Fatalf("rates %+v from %+v", r, before)
	}
	if r.queue != nil && *r.queue < 0 {
		t.Fatal("negative disk load", *r.queue)
	}
	if runtime.GOOS == "darwin" && (r.Flushes != nil || hostStall() != nil) {
		t.Fatal("macOS measures no flushes or io stall")
	}
}

// Overviews carry the host's per-CPU ticks, behind the cpu_ticks
// capability: the Mac app's heatmap for any host, local or remote, Linux
// or macOS, comes from the feed alone. A sampler off the dispatch loop
// reads them, so only the first overviews may go without.
func TestWatchCPUTicks(t *testing.T) {
	startPool(t, 1)
	w := command("watch", "--jsonl")
	out, err := w.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := w.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { w.Process.Kill(); w.Wait() }()
	lines := bufio.NewScanner(out)
	lines.Buffer(nil, 1<<20)
	var ticks []*cpuTicks
	var capabilities []string
	overviews := 0
	for len(ticks) < 3 && lines.Scan() {
		var f struct {
			Type         string            `json:"type"`
			Capabilities []string          `json:"capabilities"`
			Ticks        *cpuTicks         `json:"cpu_ticks"`
			CoreClasses  []meter.CoreClass `json:"core_classes"`
		}
		if err := json.Unmarshal(lines.Bytes(), &f); err != nil {
			t.Fatal(err)
		}
		switch f.Type {
		case "hello":
			capabilities = f.Capabilities
			if want := meter.CoreClasses(); len(want) > 1 && !reflect.DeepEqual(f.CoreClasses, want) || len(want) < 2 && f.CoreClasses != nil {
				t.Errorf("hello has core classes %+v, host has %+v", f.CoreClasses, want)
			}
		case "overview":
			overviews++
			if f.Ticks == nil && (overviews > 4 || len(ticks) > 0) {
				t.Fatalf("overview %d without cpu_ticks: %s", overviews, lines.Text())
			}
			if f.Ticks != nil {
				ticks = append(ticks, f.Ticks)
			}
		}
	}
	if !slices.Contains(capabilities, "cpu_ticks") || slices.Contains(capabilities, "rates") != hostRates || len(ticks) < 2 ||
		!slices.Contains(capabilities, "memory_turn") || !slices.Contains(capabilities, "disk_low") {
		t.Fatalf("capabilities %v, %d overviews", capabilities, len(ticks))
	}
	a, b := ticks[0], ticks[len(ticks)-1]
	if len(a.Busy) == 0 || len(a.Busy) != len(a.Idle) || len(a.Busy) != len(b.Busy) || len(a.Busy) < runtime.NumCPU() || b.Stamp < a.Stamp {
		t.Fatalf("ticks %+v then %+v", a, b)
	}
	for i := range a.Busy {
		if b.Busy[i] < a.Busy[i] || b.Idle[i] < a.Idle[i] {
			t.Fatalf("CPU %d went back", i)
		}
	}
}

// The overview carries the host's memory behind the host_memory
// capability, read on the rates sampler's tick: the Mac app's memory
// bar and sparkline for any host, with Ripsaw's tasks' share added.
func TestWatchHostMemory(t *testing.T) {
	if !hostRates {
		t.Skip("no host counters on this OS")
	}
	startPool(t, 1)
	w := command("watch", "--jsonl")
	out, err := w.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := w.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { w.Process.Kill(); w.Wait() }()
	lines := bufio.NewScanner(out)
	lines.Buffer(nil, 1<<20)
	var capabilities []string
	var memory *hostMemory
	for overviews := 0; memory == nil && lines.Scan(); {
		var f struct {
			Type         string      `json:"type"`
			Capabilities []string    `json:"capabilities"`
			Memory       *hostMemory `json:"host_memory"`
		}
		if err := json.Unmarshal(lines.Bytes(), &f); err != nil {
			t.Fatal(err)
		}
		switch f.Type {
		case "hello":
			capabilities = f.Capabilities
		case "overview":
			if overviews++; f.Memory == nil && overviews > 4 {
				t.Fatalf("overview %d without host_memory: %s", overviews, lines.Text())
			}
			memory = f.Memory
		}
	}
	if !slices.Contains(capabilities, "host_memory") || memory == nil {
		t.Fatalf("capabilities %v, memory %+v", capabilities, memory)
	}
	total, _, _ := meter.HostMemory()
	if memory.Total != total || memory.Available == 0 || memory.Available > memory.Total || memory.Jobs != 0 {
		t.Fatalf("memory %+v, host total %d", memory, total)
	}
}

// Ripsaw's share is the live tasks' memory, never more than the host has.
func TestOverviewHostMemoryShare(t *testing.T) {
	s := observationPool(4)
	s.watch.rates = &rateFeed{}
	now := time.Now()
	s.watch.rates.memory.Store(&hostMemory{at: now, Total: 16 << 30, Available: 6 << 30})
	for _, label := range []string{"a:x", "b:y", "c:z"} {
		s.pool.Add(pool.Spec{Label: label, Count: 1})
	}
	for task := s.pool.Next(now); task != nil; task = s.pool.Next(now) {
		task.Memory = 7 << 30
	}
	if len(s.pool.Live) != 3 {
		t.Fatal(len(s.pool.Live))
	}
	// 21 GB of tasks on a 16 GB host (shared pages counted twice) is capped.
	m := s.overview(now).HostMemory
	if m == nil || m.Total != 16<<30 || m.Available != 6<<30 || m.Jobs != 16<<30 {
		t.Fatal(m)
	}
	if again := s.overview(now).HostMemory; again.Jobs != 16<<30 {
		t.Fatal("shared reading changed", again)
	}
	for task := range s.pool.Live {
		task.Memory = 2 << 30
	}
	if m := s.overview(now).HostMemory; m.Jobs != 6<<30 {
		t.Fatal(m)
	}
	if s.overview(now.Add(3*watchSlow)).HostMemory != nil {
		t.Fatal("stale memory reading sent")
	}
}
