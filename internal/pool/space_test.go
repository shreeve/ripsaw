package pool

import "testing"

// Each running task sets aside its whole need until it exits, and a start
// needs its own need and the margin on top.
func TestDiskNeedSetsAsideRunningTasks(t *testing.T) {
	p := New(16, 0, tick)
	j := p.Add(Spec{Project: "rig", Count: 6, DiskNeed: 5 * gib, DiskDevice: 1})
	p.SetSpace(map[uint64]uint64{1: 20 * gib})
	x := startMeasured(t, p, start)
	startMeasured(t, p, start.Add(tick))
	startMeasured(t, p, start.Add(2*tick)) // 10G set aside + 5G + 2G = 17G
	if p.SetAside(1) != 15*gib || p.Next(start) != nil || p.JobBlocked(j) != DiskSpace {
		t.Fatal("started past free space:", p.SetAside(1), p.JobBlocked(j))
	}
	if free, aside, ok := p.FreeSpace(j); !ok || free != 20*gib || aside != 15*gib {
		t.Fatal(free, aside, ok)
	}
	p.Finish(x, 0, 0)
	launch(t, p, start.Add(3*tick))
}

// Jobs without a need and pools without a reading for the filesystem never
// wait for disk space.
func TestDiskNeedOptional(t *testing.T) {
	p := New(16, 0, tick)
	plain := p.Add(Spec{Project: "a", Count: 3})
	p.SetSpace(map[uint64]uint64{0: 0, 1: 0})
	startMeasured(t, p, start)
	if p.JobBlocked(plain) != "" {
		t.Fatal(p.JobBlocked(plain))
	}
	j := p.Add(Spec{Project: "b", Count: 2, DiskNeed: gib, DiskDevice: 1})
	if p.JobBlocked(j) != DiskSpace {
		t.Fatal("a need did not fit and was not held")
	}
	p.SetSpace(map[uint64]uint64{2: 100 * gib})
	if p.JobBlocked(j) != "" {
		t.Fatal("held without a reading for its filesystem")
	}
	p.SetSpace(nil)
	if p.JobBlocked(j) != "" {
		t.Fatal("held without a reading")
	}
}

// An empty pool drops only the margin: a need that does not fit in free
// space waits there too, and one that fits without the margin starts.
func TestDiskNeedEmptyPool(t *testing.T) {
	p := New(16, 0, tick)
	j := p.Add(Spec{Project: "b", Count: 2, DiskNeed: 5 * gib, DiskDevice: 1})
	p.SetSpace(map[uint64]uint64{1: 4 * gib})
	if p.Next(start) != nil || p.JobBlocked(j) != DiskSpace {
		t.Fatal("an empty pool started a need larger than free space")
	}
	p.SetSpace(map[uint64]uint64{1: 6 * gib}) // 5G fits, 5G + 2G margin does not
	if x := startMeasured(t, p, start); x.Job != j || p.JobBlocked(j) != DiskSpace {
		t.Fatal("an empty pool did not start one task, or started a second")
	}
}

// Tasks on one filesystem set aside nothing on another.
func TestDiskNeedTwoFilesystems(t *testing.T) {
	p := New(16, 0, tick)
	big := p.Add(Spec{Project: "a", Count: 2, DiskNeed: 50 * gib, DiskDevice: 1})
	p.SetSpace(map[uint64]uint64{1: 60 * gib, 2: 8 * gib})
	startMeasured(t, p, start)
	other := p.Add(Spec{Project: "b", Count: 1, DiskNeed: 5 * gib, DiskDevice: 2})
	if p.JobBlocked(big) != DiskSpace || p.JobBlocked(other) != "" || p.SetAside(2) != 0 {
		t.Fatal(p.JobBlocked(big), p.JobBlocked(other), p.SetAside(2))
	}
	if x := launch(t, p, start.Add(tick)); x.Job != other {
		t.Fatal("started", x.Job.Project)
	}
}

// While the first job held for disk space does not fit, later jobs with a
// need on its filesystem wait behind it. Jobs without a need, or on
// another filesystem, still start; one that could never fit holds no one.
func TestDiskNeedFirstHeldIsNotStarved(t *testing.T) {
	p := New(16, 0, tick)
	small := p.Add(Spec{Project: "b", Count: 4, DiskNeed: 2 * gib, DiskDevice: 1})
	startMeasured(t, p, start)
	big := p.Add(Spec{Project: "a", Count: 1, DiskNeed: 10 * gib, DiskDevice: 1})
	plain := p.Add(Spec{Project: "c", Count: 1})
	elsewhere := p.Add(Spec{Project: "d", Count: 1, DiskNeed: 2 * gib, DiskDevice: 2})
	free := map[uint64]uint64{1: 12 * gib, 2: 12 * gib} // big: 2G set aside + 10G + 2G > 12G
	p.SetSpace(free)
	if p.JobBlocked(big) != DiskSpace || p.JobBlocked(small) != DiskTurn || p.JobBlocked(plain) != "" || p.JobBlocked(elsewhere) != "" {
		t.Fatal(p.JobBlocked(big), p.JobBlocked(small), p.JobBlocked(plain), p.JobBlocked(elsewhere))
	}
	free[1] = 14 * gib
	p.SetSpace(free)
	if x := launch(t, p, start.Add(2*tick)); x.Job != big {
		t.Fatal("started", x.Job.Project)
	}

	q := New(16, 0, tick)
	small = q.Add(Spec{Project: "b", Count: 4, DiskNeed: 2 * gib, DiskDevice: 1})
	startMeasured(t, q, start)
	huge := q.Add(Spec{Project: "a", Count: 1, DiskNeed: 100 * gib, DiskDevice: 1})
	q.SetSpace(map[uint64]uint64{1: 12 * gib})
	if q.JobBlocked(huge) != DiskSpace || q.JobBlocked(small) != "" {
		t.Fatal(q.JobBlocked(huge), q.JobBlocked(small))
	}
}

// A handover keeps each job's need and filesystem.
func TestDiskNeedSurvivesRestore(t *testing.T) {
	p := New(16, 0, tick)
	j := p.Add(Spec{Project: "rig", Label: "rig:build", Count: 3, DiskNeed: 5 * gib, DiskDevice: 7})
	x := launch(t, p, start)
	restored, jobs, live := roundTrip(t, p, []*Task{x})
	if r := jobs[j.ID]; r.DiskNeed != 5*gib || r.DiskDevice != 7 || len(live) != 1 || restored.SetAside(7) != 5*gib {
		t.Fatalf("%+v", r.Spec)
	}
}

// A job with both needs keeps its turn on both while either holds it. A
// memory-only stream and a disk-only stream on its filesystem that take
// turns cannot starve it (the v0.4.1 review's repro).
func TestMemoryAndDiskTurnDoNotStarve(t *testing.T) {
	p := New(16, 0, tick)
	now := start
	b := p.Add(Spec{Project: "b", Count: 100, MemoryNeed: 4 * gib})
	c := p.Add(Spec{Project: "c", Count: 100, DiskNeed: 10 * gib, DiskDevice: 1})
	p.SetMemory(64*gib, true, nil)
	p.SetSpace(map[uint64]uint64{1: 100 * gib})
	bTask := launch(t, p, now)
	now = now.Add(tick)
	settle(p, now, true)
	cTask := launch(t, p, now)
	now = now.Add(tick)
	settle(p, now, true)
	if bTask.Job != b || cTask.Job != c {
		t.Fatal("setup", bTask.Job.Project, cTask.Job.Project)
	}
	f := p.Add(Spec{Project: "f", Count: 1, MemoryNeed: 4 * gib, DiskNeed: 10 * gib, DiskDevice: 1})
	// Memory is tight and disk loose: f waits for memory, and holds its
	// disk turn, so c cannot take the disk.
	p.SetMemory(2*gib, true, map[*Task]uint64{bTask: 4 * gib})
	p.SetSpace(map[uint64]uint64{1: 30 * gib})
	if p.JobBlocked(f) != MemoryNeed || p.JobBlocked(b) != MemoryTurn || p.JobBlocked(c) != DiskTurn || p.Next(now) != nil {
		t.Fatalf("f=%q b=%q c=%q", p.JobBlocked(f), p.JobBlocked(b), p.JobBlocked(c))
	}
	// b's task exits: memory and disk both fit, and f starts first.
	p.Finish(bTask, 0, 0)
	p.SetMemory(6*gib, true, nil)
	if x := launch(t, p, now); x.Job != f {
		t.Fatal("started", x.Job.Project)
	}

	// While disk holds a job with both needs, it keeps its memory turn too.
	q := New(16, 0, tick)
	c = q.Add(Spec{Project: "c", Count: 100, DiskNeed: 10 * gib, DiskDevice: 1})
	q.SetMemory(64*gib, true, nil)
	q.SetSpace(map[uint64]uint64{1: 30 * gib})
	startMeasured(t, q, start)
	f = q.Add(Spec{Project: "f", Count: 1, MemoryNeed: 4 * gib, DiskNeed: 20 * gib, DiskDevice: 1})
	b = q.Add(Spec{Project: "b", Count: 100, MemoryNeed: 4 * gib})
	q.SetSpace(map[uint64]uint64{1: 25 * gib}) // f: 10G set aside + 20G + 2G > 25G
	if q.JobBlocked(f) != DiskSpace || q.JobBlocked(b) != MemoryTurn || q.JobBlocked(c) != DiskTurn {
		t.Fatalf("f=%q b=%q c=%q", q.JobBlocked(f), q.JobBlocked(b), q.JobBlocked(c))
	}
	// f holds the first turn for memory and for disk.
	if q.spaceFirst[1] != f || q.firstHeld != f {
		t.Fatal("turns", q.spaceFirst[1], q.firstHeld)
	}
}

// A reserve set for the pool replaces the margin, and holds in an empty
// pool too: it keeps room for writers outside the pool.
func TestDiskReserve(t *testing.T) {
	p := New(16, 0, tick)
	p.SetSpaceReserve(15 * gib)
	j := p.Add(Spec{Project: "emdb", Count: 2, DiskNeed: 3 * gib, DiskDevice: 1})
	plain := p.Add(Spec{Project: "rig", Count: 1})
	p.SetSpace(map[uint64]uint64{1: 17 * gib}) // 3G + 15G does not fit
	if p.SpaceReserve() != 15*gib || p.JobBlocked(j) != DiskSpace || p.JobBlocked(plain) != "" {
		t.Fatal("an empty pool dropped the reserve:", p.JobBlocked(j))
	}
	p.SetSpace(map[uint64]uint64{1: 18 * gib})
	if x := startMeasured(t, p, start); x.Job != j {
		t.Fatal("a need that fits beside the reserve did not start:", x.Job.ID)
	}
	if p.JobBlocked(j) != DiskSpace {
		t.Fatal("the second task started past the reserve")
	}
	p.SetSpaceReserve(0)
	if p.SpaceReserve() != SpaceMargin || p.JobBlocked(j) != "" {
		t.Fatal("zero did not restore the default margin:", p.JobBlocked(j))
	}
}
