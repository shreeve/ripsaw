package main

import (
	"encoding/json"
	"runtime"
	"testing"
	"testing/fstest"
	"time"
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
	if (f != nil) != (runtime.GOOS == "linux") {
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
