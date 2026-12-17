package pool

import (
	"encoding/json"
	"slices"
	"testing"
	"time"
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
	saved := old.Save(oldLive)
	data, err := json.Marshal(saved)
	if err != nil {
		t.Fatal(err)
	}
	var back Saved
	if err := json.Unmarshal(data, &back); err != nil {
		t.Fatal(err)
	}
	restored := New(4, 0, tick)
	jobs, live, err := restored.Restore(back)
	if err != nil {
		t.Fatal(err)
	}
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
	// Drive both through the same events and compare every start.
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
