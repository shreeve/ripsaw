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

// Jobs without a need, pools without a reading for the filesystem and an
// empty pool never wait for disk space.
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

	empty := New(16, 0, tick)
	k := empty.Add(Spec{Project: "b", Count: 2, DiskNeed: gib, DiskDevice: 1})
	empty.SetSpace(map[uint64]uint64{1: 0})
	if x := startMeasured(t, empty, start); x.Job != k || empty.JobBlocked(k) != DiskSpace {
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
