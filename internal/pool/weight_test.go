package pool

import (
	"encoding/json"
	"math"
	"testing"
	"time"
)

// starts runs n one-at-a-time starts on a one-CPU pool and counts them by
// project.
func starts(t *testing.T, p *Pool, n int) map[string]int {
	t.Helper()
	got := map[string]int{}
	for range n {
		x := launch(t, p, start)
		got[x.Job.Project]++
		p.Finish(x, 0, 10*time.Millisecond)
	}
	return got
}

// set --project changes the weight of a project with jobs outstanding. Its
// service is rescaled as for a new batch, so it neither jumps the queue nor
// stalls, and later starts follow the new weight.
func TestProjectWeightLiveChange(t *testing.T) {
	p := New(1, 4, tick)
	a := p.Add(Spec{Project: "a", Count: 400})
	b := p.Add(Spec{Project: "b", Count: 400})
	if got := starts(t, p, 40); got["a"] != 20 || got["b"] != 20 {
		t.Fatal(got)
	}
	ratio := b.project.service / float64(b.project.weight)
	if n := p.SetProjectWeight("b", 3); n != 1 || b.ProjectWeight() != 3 || b.Weight != 3 {
		t.Fatal(n, b.ProjectWeight(), b.Weight)
	}
	if after := b.project.service / 3; after != ratio {
		t.Fatal("the change moved b's place in line:", ratio, after)
	}
	if got := starts(t, p, 8); got["b"] < 5 || got["a"] < 1 {
		t.Fatal("the next starts did not follow the new weight:", got)
	}
	if got := starts(t, p, 80); got["b"] < 58 || got["b"] > 62 {
		t.Fatal(got)
	}
	p.SetProjectWeight("b", 0) // none: back to its submission's weight
	if b.ProjectWeight() != 1 || a.ProjectWeight() != 1 {
		t.Fatal(b.ProjectWeight())
	}
}

// A submitted --weight is clamped to --max-weight, 4 unless the host owner
// raises it. Each job keeps the weight it asked for.
func TestSubmittedWeightClamped(t *testing.T) {
	p := New(1, 4, tick)
	emdb := p.Add(Spec{Project: "emdb", Count: 400, Weight: 60})
	p.Add(Spec{Project: "rig", Count: 400})
	if emdb.ProjectWeight() != DefaultMaxWeight || emdb.Weight != 4 || emdb.Asked != 60 {
		t.Fatal(emdb.ProjectWeight(), emdb.Weight, emdb.Asked)
	}
	if got := starts(t, p, 100); got["emdb"] != 80 {
		t.Fatal(got)
	}
	p.SetMaxWeight(100)
	if emdb.ProjectWeight() != 60 {
		t.Fatal("raising the limit did not restore the request:", emdb.ProjectWeight())
	}
	p.SetMaxWeight(2)
	if emdb.ProjectWeight() != 2 {
		t.Fatal("lowering the limit did not clamp the project:", emdb.ProjectWeight())
	}
}

// A standing project weight beats any run --weight, also for later jobs
// and for a project with nothing outstanding yet.
func TestStandingWeightBeatsSubmitted(t *testing.T) {
	p := New(1, 4, tick)
	if n := p.SetProjectWeight("emdb", 1); n != 0 {
		t.Fatal(n)
	}
	emdb := p.Add(Spec{Project: "emdb", Count: 10, Weight: 60})
	if emdb.ProjectWeight() != 1 {
		t.Fatal(emdb.ProjectWeight())
	}
	p.SetProjectWeight("rig", 8) // above --max-weight: the host owner's choice
	rig := p.Add(Spec{Project: "rig", Count: 10})
	if rig.ProjectWeight() != 8 || p.ProjectWeights()["rig"] != 8 {
		t.Fatal(rig.ProjectWeight())
	}
	p.SetProjectWeight("emdb", 0)
	if emdb.ProjectWeight() != 4 {
		t.Fatal(emdb.ProjectWeight())
	}
}

// Standing weights and the limit survive a restart and a handover, and so
// does what each job asked for.
func TestWeightsPersist(t *testing.T) {
	p := New(1, 4, tick)
	p.SetMaxWeight(10)
	p.SetProjectWeight("rig", 7)
	emdb := p.Add(Spec{Project: "emdb", Count: 10, Weight: 60})
	data, err := json.Marshal(p.Standing())
	if err != nil {
		t.Fatal(err)
	}
	var st Standing
	if err := json.Unmarshal(data, &st); err != nil {
		t.Fatal(err)
	}
	q := New(1, 4, tick)
	if err := q.SetStanding(st); err != nil {
		t.Fatal(err)
	}
	if q.MaxWeight() != 10 || q.Add(Spec{Project: "rig", Count: 1}).ProjectWeight() != 7 {
		t.Fatal("restart lost the weights:", q.MaxWeight(), q.ProjectWeights())
	}
	restored, jobs, _ := roundTrip(t, p, nil)
	if restored.MaxWeight() != 10 || restored.ProjectWeights()["rig"] != 7 || jobs[emdb.ID].Asked != 60 || jobs[emdb.ID].ProjectWeight() != 10 {
		t.Fatal("handover lost the weights")
	}
	restored.SetMaxWeight(20)
	if jobs[emdb.ID].ProjectWeight() != 20 {
		t.Fatal(jobs[emdb.ID].ProjectWeight())
	}
}

// The first job held for memory follows the new weight too.
func TestMemoryTurnFollowsWeight(t *testing.T) {
	p := New(4, 0, tick)
	p.Add(Spec{Project: "a", Count: 1, MemoryNeed: 2 * gib})
	p.Add(Spec{Project: "b", Count: 1, MemoryNeed: 2 * gib})
	x, y := launch(t, p, start), launch(t, p, start) // 4G set aside
	needA := p.Add(Spec{Project: "a", Count: 1, MemoryNeed: 6 * gib})
	needB := p.Add(Spec{Project: "b", Count: 1, MemoryNeed: 6 * gib})
	at := start
	busy := func(n int) {
		for range n {
			at = at.Add(tick)
			p.Sample(at, map[*Task]time.Duration{x: x.CPU + tick, y: y.CPU + tick + tick/10})
			p.SetMemory(8*gib, true, nil)
		}
	}
	busy(3)
	if p.JobBlocked(needA) != MemoryNeed || p.JobBlocked(needB) != MemoryTurn {
		t.Fatal(p.JobBlocked(needA), p.JobBlocked(needB))
	}
	p.SetProjectWeight("b", 4)
	busy(3)
	if p.JobBlocked(needB) != MemoryNeed || p.JobBlocked(needA) != MemoryTurn {
		t.Fatal(p.JobBlocked(needA), p.JobBlocked(needB))
	}
}

// v0.5.0 review: after a handover from v0.4.11, a project kept its old
// weight until it had nothing outstanding. Emdb, submitting at 60 without
// a pause, would have kept 60 against Rig's 1. Restore applies the limit to
// busy projects at once, keeping each one's place in line.
func TestRestoreAppliesMaxWeight(t *testing.T) {
	old := New(4, 0, tick)
	old.SetMaxWeight(WeightLimit) // a v0.4.11 pool clamped nothing
	emdb := old.Add(Spec{Project: "emdb", Label: "emdb:x", Count: 100, Weight: 60})
	old.Add(Spec{Project: "rig", Label: "rig:x", Count: 100, Weight: 1})
	x := launch(t, old, start)
	saved := old.Save([]*Task{x})
	saved.Standing = nil // as v0.4.11 saves it
	for i := range saved.Projects {
		saved.Projects[i].Asked = 0
	}
	for i := range saved.Jobs {
		saved.Jobs[i].Asked = 0
	}
	service := map[string]float64{}
	for _, v := range saved.Projects {
		service[v.Name] = v.Service
	}
	p := New(4, 0, tick)
	jobs, _, err := p.Restore(saved)
	if err != nil {
		t.Fatal(err)
	}
	j := jobs[emdb.ID]
	if j.Weight != DefaultMaxWeight || j.ProjectWeight() != DefaultMaxWeight || j.Asked != 60 {
		t.Fatal("a busy project kept its old weight:", j.Weight, j.ProjectWeight(), j.Asked)
	}
	if got, want := p.projects["emdb"].service, service["emdb"]*DefaultMaxWeight/60; math.Abs(got-want) > 1e-9 {
		t.Fatal("service not rescaled:", got, want)
	}
}
