package cgroup

import (
	"math"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func TestSessionFallbackAndRequiredLimits(t *testing.T) {
	tree := Tree{}
	for _, o := range []Options{{}, {Mode: "auto"}, {Mode: "off"}} {
		m, err := tree.Open(o)
		if err != nil || m.Enabled() || m.reason == "" {
			t.Fatal(o, m, err)
		}
		if mode, _ := m.Accounting(); mode != "session" {
			t.Fatal(mode)
		}
		if err = m.Close(); err != nil {
			t.Fatal(err)
		}
	}
	for _, o := range []Options{{Mode: "required"}, {CPUMax: 1.5}, {MemoryHigh: 65536}} {
		if _, err := tree.Open(o); err == nil {
			t.Fatalf("silently lost constraint %+v", o)
		}
	}
	for _, o := range []Options{{Mode: "other"}, {Mode: "off", CPUMax: 1}, {CPUMax: -1}, {CPUMax: math.NaN()}, {CPUMax: math.Inf(1)}, {CPUMax: .009}, {MemoryHigh: -1}} {
		if err := o.Validate(); err == nil {
			t.Fatalf("accepted %+v", o)
		}
	}
}

func TestNoWritesInUnrelatedScope(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "shell")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	m, err := (Tree{root, dir}).Open(Options{})
	if err != nil || m.Enabled() {
		t.Fatal(m, err)
	}
	if entries, err := os.ReadDir(root); err != nil || len(entries) != 1 {
		t.Fatal(entries, err)
	}
}

func TestGroupCounters(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "work")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	put := func(name, data string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	m := &Manager{Tree: Tree{root, dir}, projects: make(map[string]*project)}
	a := &Attempt{dir: dir}
	if _, ok := a.CPU(); ok || a.Stats() != nil {
		t.Fatal("invented data for a missing group")
	}
	put("cpu.stat", "usage_usec 87500\nnr_periods 65\nnr_throttled 9\nthrottled_usec 49000\n")
	put("cpu.pressure", "some avg10=0.23 avg60=0.01 avg300=0.00 total=1578\nfull avg10=0.20 total=1500\n")
	put("memory.pressure", "some avg10=NaN total=0")
	put("memory.current", "0\n")
	put("memory.high", "max\n")
	put("memory.events", "low 0\nhigh 3\noom 1\noom_kill 1\n")
	put("cpu.max", "150000 100000")
	put("cgroup.procs", "10\n")
	put("cgroup.stat", "nr_descendants 1\n")
	if err := os.Mkdir(filepath.Join(dir, "child"), 0700); err != nil {
		t.Fatal(err)
	}
	put("child/cgroup.procs", "11\n12\n")
	if got := a.PIDs(); !slices.Equal(got, []int{10, 11, 12}) {
		t.Fatal(got)
	}
	put("../cpu.max", "50000 100000")
	put("../cpu.stat", "nr_periods 30\nnr_throttled 4\nthrottled_usec 15")
	if got, ok := a.CPU(); !ok || got != 87500*time.Microsecond {
		t.Fatal(got, ok)
	}
	s, limits := m.Diagnostics()
	if s.UsageUS == nil || *s.UsageUS != 87500 || s.Quota != 1.5 || s.Throttle == nil || *s.Throttle != (Throttle{65, 9, 49000}) {
		t.Fatal(s)
	}
	if len(limits) != 1 || limits[0].Quota != .5 || limits[0].Levels != 1 || limits[0].Throttle.Throttled != 4 {
		t.Fatal(limits)
	}
	if s.Memory != nil || s.IO != nil || s.CPU == nil || *s.CPU != (Pressure{.23, 1578}) {
		t.Fatal(s)
	}
	if s.MemoryBytes == nil || *s.MemoryBytes != 0 || s.MemoryHigh != nil || s.MemoryEvents["high"] != 3 || s.MemoryEvents["oom_kill"] != 1 {
		t.Fatal(s)
	}
	for _, bad := range []string{"missing 0", "usage_usec -1", "usage_usec 18446744073709551615"} {
		put("cpu.stat", bad)
		if _, ok := a.CPU(); ok {
			t.Fatalf("invalid counter %q", bad)
		}
	}
}

// Memory use leaves out reclaimable file cache, and headroom is what the
// pool's own cgroup may still use under its memory.max.
func TestMemoryHeadroom(t *testing.T) {
	pool := t.TempDir()
	dir := filepath.Join(pool, "ripsaw-manager")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	put := func(name, data string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(pool, name), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	m := &Manager{Tree: Tree{filepath.Dir(pool), dir}, projects: make(map[string]*project)}
	if _, ok := m.Headroom(); ok {
		t.Fatal("headroom without a limit")
	}
	put("memory.max", "max\n")
	put("memory.current", "9000\n")
	put("memory.stat", "anon 6000\nfile 2500\nshmem 500\n")
	if _, ok := m.Headroom(); ok {
		t.Fatal("headroom under memory.max \"max\"")
	}
	if use, ok := (&Attempt{dir: pool}).Memory(); !ok || use != 7000 {
		t.Fatal(use, ok)
	}
	put("memory.max", "10000\n")
	if room, ok := m.Headroom(); !ok || room != 3000 {
		t.Fatal(room, ok)
	}
	put("memory.max", "5000\n")
	if room, ok := m.Headroom(); !ok || room != 0 {
		t.Fatal(room, ok)
	}
	// A tighter limit above the pool applies too.
	put("memory.max", "10000\n")
	put("../memory.max", "20000\n")
	put("../memory.current", "19000\n")
	put("../memory.stat", "file 0\n")
	if room, ok := m.Headroom(); !ok || room != 1000 {
		t.Fatal(room, ok)
	}
	// So does memory.high, set on the workers by serve --memory-high.
	for name, data := range map[string]string{"memory.high": "8000\n", "memory.current": "7600\n", "memory.stat": "file 0\n"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if room, ok := m.Headroom(); !ok || room != 400 {
		t.Fatal(room, ok)
	}
}
