package main

import (
	"bytes"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/shreeve/ripsaw/internal/pool"
)

// Long status lines list five entries and count the rest; the memory turn
// names the run in front and what is set aside, with the learned p90
// beside a pinned need; a learned CPU charge and a low disk show.
func TestStatusTextHolds(t *testing.T) {
	var jobs []jobView
	for i := range 7 {
		jobs = append(jobs, jobView{ID: i + 1, Label: "emdb:case" + string(rune('a'+i)), MemoryNeed: 256 << 20, MemoryNeedSource: "declared", Waiting: 1})
	}
	jobs = append(jobs,
		jobView{ID: 8, Label: "emdb:soak", Running: 3, MemoryNeed: 3 << 30, MemoryNeedSource: "pinned", MemoryP90: 900 << 20, MemorySamples: 40, MemorySetAside: 6 << 30, Held: pool.MemoryTurn},
		jobView{ID: 9, Label: "rig:build", Running: 1, CPULearned: 13.8},
		jobView{ID: 10, Label: "rig:unit", Running: 2, MemoryNeed: 256 << 20, MemoryNeedSource: "learned", MemoryP90: 200 << 20, MemorySamples: 140, MemorySetAside: 100 << 20},
		jobView{ID: 11, Label: "zig:all", Running: 1, CPULearned: 40},
		jobView{ID: 12, Label: "rig:full", Running: 1, MemoryNeed: 1 << 30, MemoryNeedSource: "learned"})
	jobs[7].Name = "soak big"
	free := uint64(6 << 30)
	v := &snapshot{Budget: 18, Limit: 90, MemoryFree: &free, Jobs: jobs,
		MemoryTurn: &memoryTurnView{Run: 8, Label: "emdb:soak", Name: "soak big", Need: 3 << 30, Source: "pinned", Fits: 1 << 30, Held: pool.DiskSpace},
		DiskLow:    []diskLow{{Mount: "/System/Volumes/Data", Free: 3 << 30, Threshold: 15 << 30}},
		Tasks:      []taskView{{Job: 9, Index: 1, Try: 1, PID: 7, CPU: 13.8, Pending: true}},
	}
	var out bytes.Buffer
	v.write(&out)
	text := out.String()
	for _, want := range []string{
		"emdb:casee 256 MiB (declared)   •   +5 more\n",
		`Memory turn  run 8 emdb:soak "soak big" needs 3.0 GiB (pinned), itself held by disk space   •   1.0 GiB fits now`,
		"Set aside  emdb:soak 6.0 GiB of 3 × 3.0 GiB (pinned, learned p90 900 MiB of 40 tasks)   •   rig:unit 100 MiB of 2 × 256 MiB (learned)\n",
		"Learned CPU  rig:build 13.8   •   zig:all 40 (charged 18)\n",
		"Low disk  /System/Volumes/Data has 3.0 GiB free, below 15.0 GiB\n",
		"starting (13.8)",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("no %q in\n%s", want, text)
		}
	}
	if needs, _, _ := strings.Cut(text[strings.Index(text, "Memory needs"):], "\n"); strings.Contains(needs, "emdb:casef") {
		t.Error("more than five needs listed:", needs)
	}
}

// The warning names each filesystem below the level once, by its mount.
func TestLowSpace(t *testing.T) {
	dir := t.TempDir()
	if low := lowSpace([]string{dir, os.TempDir(), "/nonexistent/ripsaw"}, 0); len(low) != 0 {
		t.Fatal(low)
	}
	low := lowSpace([]string{dir, dir + "/.", os.TempDir()}, 1<<62)
	if len(low) == 0 || !strings.HasPrefix(low[0].Mount, "/") || low[0].Threshold != 1<<62 {
		t.Fatal(low)
	}
	if len(low) > 2 {
		t.Fatal("one filesystem named twice:", low)
	}
	if low := lowSpace([]string{".", "rel"}, 1<<62); len(low) != 0 {
		t.Fatal("a relative path was read against the pool's directory:", low)
	}
	s := observationPool(2)
	// A task with TMPDIR=. names its own directory, not ".".
	s.procs = make(map[*pool.Task]*process)
	j := s.pool.Add(pool.Spec{Label: "a:b", Count: 1})
	c := &client{}
	c.Dir, c.Env = dir, []string{"TMPDIR=."}
	s.jobs[j] = &batch{client: c}
	s.procs[s.pool.Next(time.Now())] = &process{}
	probe := make(chan lowRequest, 1)
	s.checkDisk(time.Now(), probe)
	if r := <-probe; !slices.Contains(r.paths, dir) || slices.Contains(r.paths, ".") {
		t.Fatal(r.paths)
	}
	s.lowDisk.at = time.Time{}
	if s.diskThreshold() != diskLowDefault {
		t.Fatal(s.diskThreshold())
	}
	s.cfg.diskReserve = 15 << 30
	requests := make(chan lowRequest, 1)
	s.checkDisk(time.Now(), requests)
	r := <-requests
	if r.threshold != 15<<30 || len(r.paths) == 0 {
		t.Fatal(r)
	}
	s.checkDisk(time.Now(), requests)
	if len(requests) != 0 {
		t.Fatal("read again within", diskLowEvery)
	}
	go s.lowDisk.sample(requests)
	requests <- lowRequest{[]string{dir}, 1 << 62}
	close(requests)
	deadline := time.Now().Add(5 * time.Second)
	for len(s.lowDisk.current()) == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if low := s.lowDisk.current(); len(low) != 1 {
		t.Fatal(low)
	}
}

// The watch overview names the run at the front of the memory queue.
func TestOverviewMemoryTurn(t *testing.T) {
	s := observationPool(8)
	now := time.Now()
	s.pool.Add(pool.Spec{Project: "a", Label: "a:other", Count: 1, MemoryNeed: 2 << 30})
	s.pool.SetMemory(5<<30, true, nil)
	if s.pool.Next(now) == nil {
		t.Fatal("no start")
	}
	if s.overview(now).MemoryTurn != nil {
		t.Fatal("a turn with nothing held for memory")
	}
	soak := s.pool.Add(pool.Spec{Project: "emdb", Label: "emdb:soak", Count: 2, MemoryNeed: 3 << 30, MemoryPinned: true})
	unit := s.pool.Add(pool.Spec{Project: "rig", Label: "rig:unit", Count: 2, MemoryNeed: 1 << 30})
	s.pool.SetMemory(5<<30, true, nil)
	if s.pool.Next(now) != nil || s.pool.JobBlocked(unit) != pool.MemoryTurn {
		t.Fatal(s.pool.JobBlocked(unit))
	}
	turn := s.overview(now).MemoryTurn
	if turn == nil || turn.Run != soak.ID || turn.Source != "pinned" || turn.Need != 3<<30 || turn.Fits != 2<<30 {
		t.Fatalf("%+v", turn)
	}
}
