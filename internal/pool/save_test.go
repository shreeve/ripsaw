package pool

import (
	"encoding/json"
	"maps"
	"slices"
	"testing"
	"time"

	"github.com/shreeve/ripsaw/internal/cpuset"
)

// A handover replaces the program while jobs wait and tasks run. The new
// pool must make the same decisions the old one would have made: the same
// next starts, holds, retries, solo turns and fairness order.
func TestSaveRestoreKeepsDecisions(t *testing.T) {
	build := func() (*Pool, []*Task) {
		p := New(4, 0, tick)
		p.Add(Spec{Project: "emdb", Label: "emdb:inject", Count: 20, Retries: 1, Weight: 1})
		p.Add(Spec{Project: "rig", Label: "rig:unit", Count: 6, Max: 2, MaxLabel: 3, Weight: 2})
		p.Add(Spec{Project: "rig", Label: "rig:build", Count: 1, Weight: 2})
		var live []*Task
		for x := p.Next(start); x != nil; x = p.Next(start) {
			live = append(live, x)
		}
		at := start.Add(tick)
		totals := map[*Task]time.Duration{}
		for i, x := range live {
			totals[x] = time.Duration(i+1) * 30 * time.Millisecond
		}
		p.Sample(at, totals)
		// A failure with a retry left, and a success that frees a place.
		p.Finish(live[0], 1, 20*time.Millisecond)
		p.Finish(live[1], 0, 20*time.Millisecond)
		live = live[2:]
		p.Add(Spec{Project: "bench", Label: "bench:solo", Count: 1, Solo: true, Weight: 1})
		return p, live
	}
	old, oldLive := build()
	restored, jobs, live := roundTrip(t, old, oldLive)
	if len(live) != len(oldLive) || len(jobs) != len(old.Jobs) || restored.JobSequence() != old.JobSequence() {
		t.Fatalf("restored %d tasks of %d, %d jobs of %d", len(live), len(oldLive), len(jobs), len(old.Jobs))
	}
	if restored.Free() != old.Free() || restored.Solo().ID != old.Solo().ID {
		t.Fatalf("free %v vs %v", restored.Free(), old.Free())
	}
	for i, j := range old.Jobs {
		r := restored.Jobs[i]
		if r.ID != j.ID || r.Waiting() != j.Waiting() || r.Running != j.Running || r.Done != j.Done || r.Failed != j.Failed ||
			r.service != j.service || r.Blocked() != j.Blocked() || restored.JobBlocked(r) != old.JobBlocked(j) ||
			!slices.Equal(r.retry, j.retry) || restored.LabelLimit(r.Label) != old.LabelLimit(j.Label) {
			t.Fatalf("job %d differs: %+v vs %+v", j.ID, r, j)
		}
	}
	sameDecisions(t, old, restored, oldLive, live)
}

func TestRestoreRejectsInconsistentState(t *testing.T) {
	p := New(2, 0, tick)
	p.Add(Spec{Project: "a", Label: "a:b", Count: 2, Weight: 1})
	x := launch(t, p, start)
	saved := p.Save([]*Task{x})
	saved.Tasks = nil
	if _, _, err := New(2, 0, tick).Restore(saved); err == nil {
		t.Fatal("restored a job whose running task is missing")
	}
	saved = p.Save([]*Task{x})
	saved.Tasks[0].Job = 99
	if _, _, err := New(2, 0, tick).Restore(saved); err == nil {
		t.Fatal("restored a task of an unknown job")
	}
}

// roundTrip saves through JSON into a new pool, as a handover does.
func roundTrip(t *testing.T, old *Pool, live []*Task) (*Pool, map[int]*Job, []*Task) {
	t.Helper()
	data, err := json.Marshal(old.Save(live))
	if err != nil {
		t.Fatal(err)
	}
	var back Saved
	if err := json.Unmarshal(data, &back); err != nil {
		t.Fatal(err)
	}
	restored := New(old.Budget, old.regular, tick)
	jobs, tasks, err := restored.Restore(back)
	if err != nil {
		t.Fatal(err)
	}
	return restored, jobs, tasks
}

// sameDecisions drives both pools through the same events and compares
// every start.
func sameDecisions(t *testing.T, old, restored *Pool, oldLive, live []*Task) {
	t.Helper()
	at := start.Add(2 * tick)
	step := func(p *Pool, tasks []*Task, cpu time.Duration) map[*Task]time.Duration {
		totals := map[*Task]time.Duration{}
		for _, x := range tasks {
			totals[x] = x.CPU + cpu
		}
		return totals
	}
	// The restored tasks take one baseline reading first.
	restored.Sample(at, step(restored, live, 0))
	old.Sample(at, step(old, oldLive, 0))
	for round := 0; round < 40; round++ {
		at = at.Add(tick)
		for i := range live {
			old.Finish(oldLive[i], round%3, 10*time.Millisecond)
			restored.Finish(live[i], round%3, 10*time.Millisecond)
		}
		oldLive, live = nil, nil
		for {
			a, b := old.Next(at), restored.Next(at)
			if (a == nil) != (b == nil) {
				t.Fatalf("round %d: old started %v, restored %v", round, a, b)
			}
			if a == nil {
				break
			}
			if a.Job.ID != b.Job.ID || a.Index != b.Index || a.Try != b.Try {
				t.Fatalf("round %d: old started %d/%d.%d, restored %d/%d.%d", round, a.Job.ID, a.Index, a.Try, b.Job.ID, b.Index, b.Try)
			}
			oldLive, live = append(oldLive, a), append(live, b)
		}
	}
	if len(old.Jobs) != len(restored.Jobs) {
		t.Fatal("different outstanding jobs")
	}
}

// State added with --after, partitioned solo, set --job --max, set --label
// --max-label and cancel --waiting must survive a handover too.
func TestSaveRestoreKeepsLaterControls(t *testing.T) {
	old := New(6, 0, tick)
	first := old.Add(Spec{Project: "emdb", Label: "emdb:inject", Count: 30, Weight: 1})
	trimmed := old.Add(Spec{Project: "emdb", Label: "emdb:scan", Count: 10, Retries: 2, Weight: 1})
	old.Add(Spec{Project: "rig", Label: "rig:unit", Count: 8, MaxLabel: 4, Weight: 1})
	var live []*Task
	for x := old.Next(start); x != nil; x = old.Next(start) {
		live = append(live, x)
	}
	first.SetMax(1)
	if old.SetLabelLimit("rig:unit", 1) != 1 || old.SetLabelLimit("rig:later", 3) != 0 {
		t.Fatal("label count")
	}
	if old.Withdraw(trimmed) == 0 {
		t.Fatal("nothing withdrawn")
	}
	after := old.Add(Spec{Project: "rig", Label: "rig:after", Count: 3, After: []int{first.ID}, Weight: 1})
	solo := old.Add(Spec{Project: "bench", Label: "bench:solo", Count: 2, Solo: true, Weight: 1, Reserve: cpuset.Set{4, 5}})
	pinned := old.Add(Spec{Project: "pin", Label: "pin:job", Count: 4, Weight: 1, Pinned: cpuset.Set{0}})
	live[len(live)-1].Away = true
	restored, jobs, rlive := roundTrip(t, old, live)
	r := jobs[first.ID]
	if r.Max != 1 || restored.LabelLimit("rig:unit") != 1 || !maps.Equal(restored.StandingLimits(), map[string]int{"rig:unit": 1, "rig:later": 3}) || jobs[trimmed.ID].Dropped != trimmed.Dropped || !jobs[trimmed.ID].trimmed ||
		jobs[after.ID].Prerequisite() != r || !slices.Equal(jobs[solo.ID].Reserve, solo.Reserve) ||
		!slices.Equal(jobs[pinned.ID].Pinned, pinned.Pinned) || !rlive[len(rlive)-1].Away ||
		!restored.Reserved().Equal(old.Reserved()) || restored.Solo().ID != solo.ID {
		t.Fatalf("lost a control: %+v", restored.Jobs)
	}
	for i, j := range old.Jobs {
		if k := restored.Jobs[i]; restored.JobBlocked(k) != old.JobBlocked(j) || k.Waiting() != j.Waiting() {
			t.Fatalf("job %d: %q vs %q", j.ID, restored.JobBlocked(k), old.JobBlocked(j))
		}
	}
	sameDecisions(t, old, restored, live, rlive)
}
