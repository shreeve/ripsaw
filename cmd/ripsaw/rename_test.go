package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"maps"
	"strings"
	"testing"
	"time"

	"github.com/shreeve/ripsaw/internal/pool"
)

// v0.5 renamed label to job and job to run. The old flags stay as hidden
// aliases; set --job decides between a run ID and a job name by shape.
func TestSetJobShape(t *testing.T) {
	parse := func(args ...string) (request, int) {
		r := request{Op: "set"}
		var asJSON bool
		f := flag.NewFlagSet("set", flag.ContinueOnError)
		f.SetOutput(new(bytes.Buffer))
		_, code := settings(f, args, &r, &asJSON)
		return r, code
	}
	for _, c := range []struct {
		args  []string
		id    int
		label string
		max   int // the run's --max or the job's --max-job, -1 for none sent
	}{
		{[]string{"--job", "12345", "--max", "2"}, 12345, "", 2}, // v0.4: a run ID
		{[]string{"--run", "7", "--max", "none"}, 7, "", 0},
		{[]string{"--job", "rig:views", "--max-job", "3"}, 0, "rig:views", 3},
		{[]string{"--label", "rig:views", "--max-label", "none"}, 0, "rig:views", 0}, // v0.4
		{[]string{"--job", "rig:views", "--max-label", "2"}, 0, "rig:views", 2},
		{[]string{"--label", "rig:views", "--max-job", "4"}, 0, "rig:views", 4},
		{[]string{"--job=42", "--memory-need", "1G!"}, 42, "", -1},
	} {
		r, code := parse(c.args...)
		if code >= 0 || r.ID != c.id || r.Spec.Label != c.label {
			t.Fatalf("%q: code %d, id %d, label %q", c.args, code, r.ID, r.Spec.Label)
		}
		got := -1
		switch {
		case r.Changes.JobMax != nil:
			got = *r.Changes.JobMax
		case r.Changes.LabelMax != nil:
			got = *r.Changes.LabelMax
		}
		if got != c.max || (c.label != "") != (r.Changes.LabelMax != nil) {
			t.Fatalf("%q: limit %d, changes %+v", c.args, got, r.Changes)
		}
	}
	if r, code := parse("--run", "5", "--job", "5", "--max", "1"); code >= 0 || r.ID != 5 {
		t.Fatal("the same run twice", code, r.ID)
	}
	if r, _ := parse("--job", "42", "--memory-need", "1G!"); r.Changes.JobNeed == nil || *r.Changes.JobNeed != 1<<30 || !r.Changes.JobPinned {
		t.Fatal("pinned need by run ID", r.Changes)
	}
	for _, bad := range [][]string{
		{"--job", "rig:views", "--max", "2"}, // a job's limit is --max-job
		{"--job", "0", "--max", "1"},
		{"--run", "5", "--max-job", "2"},
		{"--run", "x", "--max", "1"},
		{"--max-job", "2"},
		{"--job", "rig:views", "--run", "3", "--max", "1"},
		{"--job", "12", "--max-job", "1"},
		{"--job", "rig:views"},
		// Two targets: before, the last one won silently.
		{"--job", "9", "--run", "11", "--max", "1"},
		{"--job", "z:z", "--label", "z:y", "--max-job", "1"},
		// v0.4.11 read --job 010 as octal, run 8.
		{"--job", "010", "--max", "2"},
		{"--run", "07", "--max", "1"},
		// Names no job can have.
		{"--job", "rig", "--max-job", "1"},
		{"--job", ":x", "--max-job", "1"},
		{"--job", "rig:", "--max-job", "1"},
		{"--label", "123", "--max-label", "1"},
	} {
		if _, code := parse(bad...); code != 2 {
			t.Fatalf("%q: want exit 2, got %d", bad, code)
		}
	}
}

func TestRenamedFlags(t *testing.T) {
	startPool(t, 4)
	c := background(t, new(bytes.Buffer), new(bytes.Buffer), "run", "-j", "app:x", "-n", "6", "--max", "1", "--max-job", "4", "--", "sh", "-c", gated)
	until(t, func(v snapshot) bool {
		return len(v.Tasks) == 1 && v.Jobs[0].Label == "app:x" && v.Jobs[0].MaxLabel == 4
	})

	// Lowering a limit leaves running tasks alone, so let both start first.
	check(t, 0, "set", "--run", "1", "--max", "2")
	until(t, func(v snapshot) bool { return v.Jobs[0].Max == 2 && len(v.Tasks) == 2 })
	check(t, 0, "set", "--job", "1", "--max", "1") // v0.4: a numeric --job is a run
	until(t, func(v snapshot) bool { return v.Jobs[0].Max == 1 })
	out := check(t, 0, "set", "--job", "app:x", "--max-job", "1")
	if !strings.Contains(out, "Job limits  app:x 1") || !strings.Contains(out, "RUN   JOB") {
		t.Fatal(out)
	}
	until(t, func(v snapshot) bool { return v.Jobs[0].MaxLabel == 1 && v.LabelLimits["app:x"] == 1 })
	check(t, 0, "set", "--label", "app:x", "--max-label", "2") // v0.4 names
	v := until(t, func(v snapshot) bool { return v.LabelLimits["app:x"] == 2 && len(v.Tasks) == 2 })
	if v.Tasks[0].Run != v.Tasks[0].Job || v.Tasks[0].Run != 1 {
		t.Fatal("tasks[].run", v.Tasks)
	}
	if out := check(t, 2, "set", "--job", "app:x", "--max", "2"); !strings.Contains(out, "--max-job") {
		t.Fatal(out)
	}
	// Status text says job limit and run limit; JSON keeps the v0.4 values.
	check(t, 0, "set", "--run", "1", "--max", "1")
	v = until(t, func(v snapshot) bool { return v.Jobs[0].Held == "job limit" })
	if out := check(t, 0, "status"); !strings.Contains(out, "run limit") || strings.Contains(out, "job limit") {
		t.Fatal(out)
	}
	for i := 1; i <= 6; i++ {
		releaseTask(t, i)
	}
	if err := c.Wait(); err != nil {
		t.Fatal(err)
	}

	env := `test -n "$RIPSAW_RUN" && test "$RIPSAW_RUN" = "$RIPSAW_JOB"`
	check(t, 0, "run", "--job", "app:y", "--", "sh", "-c", env)
	check(t, 0, "run", "--job=app:y2", "--max-label", "1", "--", "true")
	check(t, 0, "run", "-l", "app:z", "--", "true")
	check(t, 0, "run", "--label", "app:w", "--", "true")
	recorded(t, 5) // the pool writes records after the client has its result
	out = check(t, 0, "history", "--json")
	for _, name := range []string{"app:y", "app:y2", "app:z", "app:w"} {
		if !strings.Contains(out, `"label":"`+name+`"`) {
			t.Fatalf("missing %s in %s", name, out)
		}
	}
	var r jobRecord
	if err := json.Unmarshal([]byte(strings.SplitN(out, "\n", 2)[0]), &r); err != nil || r.Run == 0 || r.Run != r.ID {
		t.Fatal(err, out)
	}
	if out := check(t, 0, "history"); !strings.HasPrefix(out, "RUN") || !strings.Contains(out, "JOB") {
		t.Fatal(out)
	}
}

// -h lists the new names only. The old ones still parse.
func TestHelpHidesAliases(t *testing.T) {
	private(t)
	for _, c := range []struct {
		args       []string
		want, hide []string
	}{
		{[]string{"run", "-h"}, []string{"  -j string", "  -max-job int", "  -max int"}, []string{"  -l string", "  -label string", "  -max-label", "  -job string"}},
		{[]string{"set", "-h"}, []string{"  -run value", "  -job value", "  -max-job value"}, []string{"  -label string", "  -max-label"}},
	} {
		out := check(t, 0, c.args...)
		for _, w := range c.want {
			if !strings.Contains(out, w) {
				t.Fatalf("%q: missing %q in\n%s", c.args, w, out)
			}
		}
		for _, h := range c.hide {
			if strings.Contains(out, h) {
				t.Fatalf("%q: shows %q in\n%s", c.args, h, out)
			}
		}
	}
	if out := check(t, 0, "help"); !strings.Contains(out, "set --run RUN") || !strings.Contains(out, "-j project:name") {
		t.Fatal(out)
	}
}

func TestHeldText(t *testing.T) {
	for wire, text := range map[string]string{
		"label limit": "job limit", "job limit": "run limit", "after job 12": "after run 12",
		"solo job 7": "solo run 7", "waiting for ordinary jobs": "waiting for ordinary runs", "cpu": "cpu", "": "",
	} {
		if got := heldText(wire); got != text {
			t.Fatalf("%q: got %q, want %q", wire, got, text)
		}
	}
}

func TestHomebrewInstall(t *testing.T) {
	for path, want := range map[string]bool{
		"/opt/homebrew/Cellar/ripsaw/0.5.0/bin/ripsaw":              true,
		"/home/linuxbrew/.linuxbrew/Cellar/ripsaw/0.5.0/bin/ripsaw": true,
		"/Users/x/.local/bin/ripsaw":                                false,
		"/usr/local/bin/ripsaw":                                     false,
	} {
		if homebrewInstall(path) != want {
			t.Fatal(path)
		}
	}
}

// The feed carries what a remote host's popover shows: weight and its
// source, memory need and its source, memory in use, standing job limits,
// project weights and each run's working directory.
func TestWatchJobFacts(t *testing.T) {
	s := observationPool(4)
	now := time.Now()
	disk := s.pool.Add(pool.Spec{Project: "emdb", Label: "emdb:disk", Count: 3, Weight: 1})
	s.jobs[disk] = &batch{client: &client{request: request{Args: []string{"make", "check"}, Dir: "/src/emdb"}}}
	task := s.pool.Next(now)
	if task == nil || task.Job != disk {
		t.Fatal("no start", task)
	}
	task.Memory = 100 << 20
	s.pool.SetProjectWeight("emdb", 3)
	s.pool.SetLabelLimit("emdb:disk", 2)
	views := s.pool.Add(pool.Spec{Project: "rig", Label: "rig:views", Count: 2, Weight: 60, MemoryNeed: 1 << 30})

	v := s.overview(now)
	if !maps.Equal(v.LabelLimits, map[string]int{"emdb:disk": 2}) || !maps.Equal(v.ProjectWeights, map[string]int{"emdb": 3}) ||
		v.MaxWeight != pool.DefaultMaxWeight || v.SoloGap == nil || *v.SoloGap != pool.DefaultSoloGap {
		t.Fatalf("pool facts %+v", v)
	}
	g := v.Groups[0]
	if g.Label != "emdb:disk" || g.Weight != 3 || g.WeightSource != "standing" || g.RequestedWeight != 1 ||
		g.MemoryUsed != 100<<20 || g.MemoryTasks != 1 || g.MemoryNeed != 0 || g.MaxLabel != 2 {
		t.Fatalf("emdb:disk %+v", g)
	}
	if g.Progress == nil || g.Progress.Dir != "/src/emdb" || len(g.Progress.Command) != 2 {
		t.Fatalf("run detail %+v", g.Progress)
	}
	g = v.Groups[1]
	if g.Label != views.Label || g.Weight != 4 || g.RequestedWeight != 60 || g.WeightSource != "capped" ||
		g.MemoryNeed != 1<<30 || g.MemoryNeedSource != "declared" || g.MemoryUsed != 0 {
		t.Fatalf("rig:views %+v", g)
	}

	// A connection carries the directory once, with the command.
	sent := map[int]bool{}
	e := watchEvent{Type: "overview", watchOverview: v}
	first, carried := trimDetail(e, sent, watchDetailBudget)
	if first.Groups[0].Progress.Dir != "/src/emdb" || len(carried) != 1 || carried[0] != disk.ID {
		t.Fatal(first.Groups[0].Progress, carried)
	}
	sent[disk.ID] = true
	if later, _ := trimDetail(e, sent, watchDetailBudget); later.Groups[0].Progress.Dir != "" || later.Groups[0].Progress.Command != nil {
		t.Fatal("sent twice", later.Groups[0].Progress)
	}
	data, err := json.Marshal(first.Groups[0])
	for _, field := range []string{`"weight":3`, `"weight_source":"standing"`, `"memory_bytes":104857600`, `"memory_tasks":1`, `"dir":"/src/emdb"`} {
		if err != nil || !bytes.Contains(data, []byte(field)) {
			t.Fatalf("missing %s in %s", field, data)
		}
	}

	// Status carries the directory and weight source too.
	st := s.status()
	if st.Jobs[0].Dir != "/src/emdb" || st.Jobs[0].WeightSource != "standing" || st.Jobs[1].WeightSource != "capped" {
		t.Fatalf("status %+v", st.Jobs)
	}
}

// A job lists up to 40 runs and a frame up to 120, so a viewer can page 20
// runs and "Show N more"; the rest count as omitted.
func TestWatchMemberCaps(t *testing.T) {
	s := observationPool(2)
	now := time.Now()
	for k := range 4 {
		for range 50 {
			s.pool.Add(pool.Spec{Label: fmt.Sprintf("big:%d", k), Count: 1})
		}
	}
	v := s.overview(now)
	listed := 0
	for i, g := range v.Groups {
		p := g.Progress
		if p == nil || len(p.Jobs) > watchMemberLimit || len(p.Jobs)+p.OmittedJobs != 50 {
			t.Fatalf("group %d: %+v", i, p)
		}
		listed += len(p.Jobs)
	}
	if v.Groups[0].Progress.OmittedJobs != 10 || listed != watchMemberTotal {
		t.Fatal(v.Groups[0].Progress.OmittedJobs, listed)
	}
	data, err := json.Marshal(watchFrame{V: 1, Pool: "abc", Seq: 1, watchEvent: watchEvent{Type: "overview", watchOverview: v}})
	if err != nil || len(data) >= watchMaxLine/2 {
		t.Fatal(err, len(data))
	}

	// A frame still too large lists fewer runs rather than closing the stream,
	// and never changes the shared event.
	e := watchEvent{Type: "overview", watchOverview: v}
	copied, _ := trimDetail(e, map[int]bool{}, -1)
	copied = trimMembers(copied, 8)
	for _, g := range copied.Groups {
		if len(g.Progress.Jobs) > 8 || len(g.Progress.Jobs)+g.Progress.OmittedJobs != 50 {
			t.Fatalf("trimmed %+v", g.Progress)
		}
	}
	if len(v.Groups[0].Progress.Jobs) != watchMemberLimit {
		t.Fatal("shared event changed")
	}
}

// A v0.4.11 pool sends no tasks[].run, max_weight, solo_gap_pct or memory
// need source. The new client fills run from job and leaves the rest out,
// rather than print zeros that claim run 0 or interludes off.
func TestStatusFromOlderPool(t *testing.T) {
	var v snapshot
	old := `{"budget":4,"jobs":[{"id":3,"label":"h:a","memory_need_bytes":52428800}],"tasks":[{"job":3,"index":1},{"job":5,"index":2}]}`
	if err := json.Unmarshal([]byte(old), &v); err != nil {
		t.Fatal(err)
	}
	v.fillOlder()
	data, _ := json.Marshal(v)
	var back map[string]any
	json.Unmarshal(data, &back)
	if _, ok := back["max_weight"]; ok {
		t.Error("max_weight:", string(data))
	}
	if _, ok := back["solo_gap_pct"]; ok {
		t.Error("solo_gap_pct:", string(data))
	}
	if v.Tasks[0].Run != 3 || v.Tasks[1].Run != 5 {
		t.Error("tasks[].run", v.Tasks)
	}
	if got := needsText(v.Jobs); got != "h:a 50 MB" {
		t.Errorf("%q", got)
	}
	// A v0.5 pool's gap of 0 (interludes off) still shows.
	gap := 0
	v = snapshot{MaxWeight: 4, SoloGap: &gap}
	if data, _ = json.Marshal(v); !strings.Contains(string(data), `"solo_gap_pct":0`) {
		t.Error(string(data))
	}
}
