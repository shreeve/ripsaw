package storage

import (
	"math"
	"testing"
	"time"
)

func number64(x uint64) *uint64 { return &x }
func single(n uint64) Snapshot {
	return Snapshot{
		At:      time.Unix(100, 0).Add(time.Duration(n) * 500 * time.Millisecond),
		Devices: []Device{{ID: 1, Write: Counter{100 + 100*n, 1<<20 + n*(8<<20), 2_000_000 + 1_100_000_000*n}}},
		Tasks: map[int]Task{
			1: {Identity: 7, Members: map[int]Member{84: {Start: 55, Bytes: Amount{Write: 9 + n*(6<<20)}}, 91: {Start: 4, Bytes: Amount{Write: 12 + n*(1<<20)}}}},
			2: {Identity: 8, Members: map[int]Member{94: {Start: 65, Bytes: Amount{Read: n * (2 << 20)}}}},
		},
	}
}
func TestSlowDeviceNeedsDirectionAndLiveContributor(t *testing.T) {
	a, b := single(0), single(1)
	w := Compare(a, b)
	if w == nil || !w.SlowWrite || w.SlowRead || w.WriteOps != 100 || w.AvgWriteMS != 11 || w.Matched[1].Write != 7<<20 {
		t.Fatalf("write evidence %#v", w)
	}
	b.Devices[0].Write = Counter{10100, 1<<20 + 400<<20, 49_000_000}
	b.Tasks[1] = Task{Identity: 7, Members: map[int]Member{84: {Start: 55, Bytes: Amount{Write: 400 << 20}}}}
	w = Compare(a, b)
	if w == nil || w.SlowWrite {
		t.Fatalf("fast sustained transfer triggered %#v", w)
	}
	b = single(1)
	b.Devices[0].Write = Counter{101, 1<<20 + 8<<20, 222_000_000}
	if w := Compare(a, b); w == nil || w.SlowWrite {
		t.Fatal("one long operation showed no sustained overlap")
	}
	b = single(1)
	b.Devices[0].Read, b.Devices[0].Write = Counter{40, 3 << 20, 2_000_000_000}, a.Devices[0].Write
	if w := Compare(a, b); w == nil || w.SlowWrite || !w.SlowRead || w.Matched[2].Read != 2<<20 {
		t.Fatalf("mixed up read and write %#v", w)
	}
	b = single(1)
	b.Tasks[1] = Task{Identity: 9, Members: b.Tasks[1].Members}
	if w := Compare(a, b); w == nil || w.Matched[1].Write != 0 {
		t.Fatal("reused job key")
	}
	b = single(1)
	b.Tasks[1].Members[84] = Member{Start: 77, Bytes: Amount{Write: 10 << 20}}
	if w := Compare(a, b); w == nil || w.Matched[1].Write != 1<<20 {
		t.Fatal("recycled pid counted")
	}
	b = single(1)
	b.Tasks[1].Members[84] = Member{Start: 55}
	if w := Compare(a, b); w == nil || w.Matched[1].Write != 1<<20 {
		t.Fatal("decreasing writer bytes")
	}
	b = single(1)
	delete(b.Tasks, 1)
	if w := Compare(a, b); w == nil || w.Matched[1].Write != 0 {
		t.Fatal("charged an exited family")
	}
}
func TestGapsResetsAndAmbiguousDevice(t *testing.T) {
	a := single(0)
	for name, edit := range map[string]func(*Snapshot){
		"stale":          func(b *Snapshot) { b.At = b.At.Add(5 * time.Second) },
		"out of order":   func(b *Snapshot) { b.At = a.At.Add(-time.Millisecond) },
		"slow scan":      func(b *Snapshot) { b.Duration = 250 * time.Millisecond },
		"device changed": func(b *Snapshot) { b.Devices[0].ID = 7 },
		"reset":          func(b *Snapshot) { b.Devices[0].Write.Bytes = 0 },
		"missing":        func(b *Snapshot) { b.Devices = nil },
		"inconsistent":   func(b *Snapshot) { b.Devices[0].Write.Operations = a.Devices[0].Write.Operations },
	} {
		b := single(1)
		edit(&b)
		if Compare(a, b) != nil {
			t.Error(name)
		}
	}
	a.Devices = append(a.Devices, Device{ID: 2})
	b := single(1)
	b.Devices = append(b.Devices, Device{ID: 2})
	if w := Compare(a, b); w == nil || !w.SlowWrite || w.Matched[1].Write != 7<<20 {
		t.Error("idle extra device")
	}
	b.Devices[1].Read = Counter{1, 1, 1}
	if Compare(a, b) != nil {
		t.Error("two devices active")
	}
	b.Devices[1].ID = 1
	if Compare(a, b) != nil {
		t.Error("duplicate device")
	}
	_, ok := diff(Task{Identity: 7, Bytes: &Amount{Write: 1}}, Task{Identity: 7, Bytes: &Amount{Write: math.MaxUint64}})
	if ok {
		t.Error("group reset")
	}
}
