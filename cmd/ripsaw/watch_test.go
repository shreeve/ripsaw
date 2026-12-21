package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/shreeve/ripsaw/internal/pool"
)

func observationPool(n int) *server {
	return &server{pool: pool.New(n, 0, time.Second), cfg: config{disk: "observe"}, jobs: make(map[*pool.Job]*batch)}
}

func TestWatchOverview(t *testing.T) {
	s := observationPool(2)
	now := time.Now()
	j := s.pool.Add(pool.Spec{Label: "a:first", Count: 20000, Max: 1})
	task := s.pool.Next(now)
	w := newWatcher(watchFast)
	s.subscribe(w)
	defer s.watch.leave(w)
	v := (<-w.initial).watchOverview
	g := v.Groups[0]
	if v.Counts != (watchCounts{1, 1, 19999}) || g.CPUs != nil || g.Held != "job limit" || g.Holds[g.Held] != 19999 {
		t.Fatal(v, g)
	}
	s.pool.Sample(now.Add(time.Second), map[*pool.Task]time.Duration{task: 3 * time.Second})
	v = s.overview(now.Add(time.Second))
	if v.Balance != -1 || *v.Groups[0].CPUs != 3 || g.CPUs != nil {
		t.Fatal("debt or immutable CPU snapshot", v)
	}
	s.pool.Sample(now.Add(2*time.Second), nil)
	if s.overview(now).Groups[0].CPUs != nil {
		t.Fatal("incomplete scan displayed zero")
	}
	s.pool.Sample(now.Add(3*time.Second), map[*pool.Task]time.Duration{task: 3 * time.Second})
	if got := s.overview(now).Groups[0].CPUs; got == nil || *got != 0 {
		t.Fatal("missing measured zero")
	}
	s.pool.Add(pool.Spec{Label: j.Label, Count: 2})
	v = s.overview(now)
	g = v.Groups[0]
	if g.Jobs != 2 || g.Held != "" || g.Holds["job limit"] != 19999 || g.Waiting != 20001 {
		t.Fatal("mixed holds", g)
	}
}

// Compare the outcome counts and identity. Stories have their own tests.
func sameProgress(a, b watchProgress) bool {
	return a.watchTimes == b.watchTimes && a.Total == b.Total && a.Done == b.Done &&
		a.Failed == b.Failed && a.Withdrawn == b.Withdrawn && a.JobID == b.JobID
}

func TestWatchProgress(t *testing.T) {
	s := observationPool(2)
	now := time.Now()
	p := s.pool
	j := p.Add(pool.Spec{Label: "demo:batch", Count: 4, Retries: 1})
	w := newWatcher(watchFast)
	s.subscribe(w)
	defer s.watch.stop()
	original := (<-w.initial).Groups[0].Progress
	check := func(expected watchProgress) {
		t.Helper()
		g := s.overview(now).Groups[0]
		if g.Progress == nil || !sameProgress(*g.Progress, expected) ||
			g.Running+g.Waiting+expected.Done+expected.Failed+expected.Withdrawn != expected.Total {
			t.Fatalf("group %+v, progress %+v, want %+v", g, g.Progress, expected)
		}
	}
	p.Finish(p.Next(now), 1, time.Millisecond) // queued retry
	check(watchProgress{Total: 4, JobID: j.ID})
	p.Finish(p.Next(now), 0, time.Millisecond)
	live := p.Next(now)
	check(watchProgress{Total: 4, Done: 1, JobID: j.ID})
	p.Cancel(j) // withdraw a fresh input and one retry
	check(watchProgress{Total: 4, Done: 1, Withdrawn: 2, JobID: j.ID})
	k := p.Add(pool.Spec{Label: j.Label, Count: 3})
	p.Finish(p.Next(now), 1, time.Millisecond)
	check(watchProgress{Total: 7, Done: 1, Failed: 1, Withdrawn: 2})
	mixed := s.overview(now).Groups[0]
	if b, err := json.Marshal(mixed.Progress); err != nil || bytes.Count(b, []byte(`"job_id"`)) != 2 ||
		len(mixed.Progress.Jobs) != 2 || mixed.Progress.Jobs[0].JobID != j.ID || mixed.Progress.Jobs[1].Running != 0 {
		t.Fatal("multiple submissions must carry one identity per job, none for the label", string(b), err)
	}
	if mixed.Progress.Retried != 1 || mixed.Progress.Jobs[0].Retried != 1 || mixed.Progress.Jobs[0].Withdrawn != 2 {
		t.Fatal("label sums", mixed.Progress)
	}
	p.Finish(live, 130, time.Millisecond)
	check(watchProgress{Total: 3, Failed: 1, JobID: k.ID})
	if original == nil || !sameProgress(*original, watchProgress{Total: 4, JobID: j.ID}) {
		t.Fatal("mutated previous overview", original)
	}
}

func TestWatchProgressTimes(t *testing.T) {
	s := observationPool(1)
	now := time.Now()
	j := s.pool.Add(pool.Spec{Label: "demo:queue", Count: 2})
	s.jobs[j] = &batch{submittedMS: 10}
	w := newWatcher(watchFast)
	s.subscribe(w)
	defer s.watch.stop()
	before := (<-w.initial).Groups[0].Progress
	if before.SubmittedMS != 10 || before.FirstStartMS != 0 {
		t.Fatal("queued job", before)
	}
	t1 := s.pool.Next(now)
	s.jobs[j].firstStartMS = 25
	started := s.overview(now).Groups[0].Progress
	s.pool.Finish(t1, 0, time.Millisecond)
	k := s.pool.Add(j.Spec)
	s.jobs[k] = &batch{submittedMS: 40}
	mixed := s.overview(now).Groups[0].Progress
	if mixed.JobID != 0 || mixed.watchTimes != (watchTimes{}) {
		t.Fatal("mixed submission times", mixed)
	}
	s.pool.Cancel(k)
	after := s.overview(now).Groups[0].Progress
	if after.JobID != j.ID || after.watchTimes != (watchTimes{SubmittedMS: 10, FirstStartMS: 25}) ||
		started.watchTimes != after.watchTimes || before.FirstStartMS != 0 {
		t.Fatal(before, started, after)
	}
}

func TestWatchProgressOverflow(t *testing.T) {
	g := watchGroup{}
	for _, n := range []int{math.MaxInt, 1, 1} {
		g.add(&pool.Job{Spec: pool.Spec{Count: n}, Cancelled: true})
	}
	if g.Progress != nil {
		t.Fatal("partial total after overflow", g.Progress)
	}
}

func TestWatchBoundedAndPrivate(t *testing.T) {
	s := observationPool(2)
	now := time.Now()
	for i := 0; i < 10000; i++ {
		j := s.pool.Add(pool.Spec{Label: fmt.Sprintf("%05d:%s", i, strings.Repeat("&", 250)), Count: 2})
		if i == 0 {
			s.jobs[j] = &batch{client: &client{outputDir: "DO-NOT-PUBLISH", request: request{
				Env: []string{"DO-NOT-PUBLISH"}, Args: []string{"/bin/true"}, Dir: "/work/dir",
			}}}
		}
	}
	if s.pool.Next(now) == nil {
		t.Fatal("no live task")
	}
	owner := s.pool.Add(pool.Spec{Label: "z:measure", Count: 1, Solo: true})
	s.jobs[owner] = &batch{client: &client{}}
	w := newWatcher(watchFast)
	s.subscribe(w)
	defer s.watch.leave(w)
	e := <-w.initial
	if len(e.Groups) != watchGroupLimit || e.Groups[0].Label != owner.Label ||
		e.Counts != (watchCounts{10001, 1, 20000}) || e.Omitted.Groups != 9985 ||
		e.Omitted.Jobs != 9985 || e.Omitted.Waiting != 19970 || e.Omitted.Running != 0 {
		t.Fatal(e.Counts, e.Omitted, e.Groups[0])
	}
	data, err := json.Marshal(watchFrame{V: 1, Pool: "abc", Seq: 1, watchEvent: e})
	if err != nil || len(data) >= watchMaxLine || bytes.Contains(data, []byte("DO-NOT-PUBLISH")) ||
		bytes.Contains(data, []byte(`"tasks":`)) || !bytes.Contains(data, []byte(`"dir":"/work/dir"`)) {
		t.Fatal(err, len(data))
	}
}

func TestWatchBacklog(t *testing.T) {
	w := newWatcher(watchFast)
	event := func(kind string, n int64) { w.offer(watchEvent{Type: kind, Time: n}) }
	event("overview", 1)
	event("overview", 2)
	event("solo", 3)
	event("overview", 4)
	event("overview", 5)
	batch := <-w.queue
	if len(batch) != 3 || batch[0].Time != 2 || batch[1].Time != 3 || batch[2].Time != 5 {
		t.Fatal(batch)
	}
	for i := 0; i < watchBacklog+50; i++ {
		event("job_finished", int64(i))
	}
	if !w.lost || len(w.queue) != 0 {
		t.Fatal("overflow did not invalidate history")
	}
	event("solo", 201)
	event("overview", 202)
	event("solo", 203)
	batch = <-w.queue
	if len(batch) != 3 || batch[0].Type != "gap" || batch[1].Time != 202 || batch[2].Time != 203 || w.lost {
		t.Fatal(batch)
	}
}

func TestWatchHub(t *testing.T) {
	s := observationPool(1)
	var all []*watcher
	for i := 0; i < watchClients; i++ {
		interval := watchFast
		if i == 1 {
			interval = watchSlow
		}
		w := newWatcher(interval)
		s.subscribe(w)
		if initial := <-w.initial; initial.Type != "overview" {
			t.Fatal(initial)
		}
		all = append(all, w)
	}
	id := s.watch.id
	if id == "" {
		t.Fatal("missing generation")
	}
	denied := newWatcher(watchFast)
	s.subscribe(denied)
	if _, ok := <-denied.initial; ok {
		t.Fatal("accepted extra observer")
	}
	for i := 0; i < 4; i++ {
		s.publish()
		if i < 3 && len(all[1].queue) > 0 {
			t.Fatal("unexpected slow update")
		}
	}
	slow := (<-all[1].queue)[0]
	fast := (<-all[0].queue)[0]
	if slow.watchOverview != fast.watchOverview {
		t.Fatal("redundant per-client overview")
	}
	for _, w := range all {
		s.watch.leave(w)
	}
	if s.watch.tick != nil || s.watch.ticker != nil {
		t.Fatal("clock survived last disconnect")
	}
	s.subscribe(all[0])
	s.watch.leave(all[0])
	if s.watch.id != id {
		t.Fatal("observer reset pool generation")
	}
}

func BenchmarkWatchOverview(b *testing.B) {
	for _, labels := range []int{1, 6, 10000} {
		b.Run(fmt.Sprint(labels), func(b *testing.B) {
			s := observationPool(10)
			for i := 0; i < 10000; i++ {
				s.pool.Add(pool.Spec{Label: fmt.Sprintf("project:job-%d", i%labels), Count: 1})
			}
			now := time.Now()
			s.pool.Next(now)
			w := newWatcher(watchFast)
			s.subscribe(w)
			defer s.watch.leave(w)
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				s.watchSnapshot(now)
			}
		})
	}
}

// A connection gets each command once, never past the frame budget, and the
// shared event never changes.
func TestWatchDetailOncePerConnection(t *testing.T) {
	s := observationPool(4)
	now := time.Now()
	add := func(label string, args ...string) *pool.Job {
		j := s.pool.Add(pool.Spec{Label: label, Count: 9})
		s.jobs[j] = &batch{client: &client{request: request{Args: args}}}
		return j
	}
	a := add("a:one", "/bin/echo", "a")
	add("b:two", "/bin/echo", "b")
	add("b:two", "/bin/echo", "c")
	s.jobs[a].fail(3, 2, "")
	e := watchEvent{Type: "overview", watchOverview: s.overview(now)}
	sent := map[int]bool{}
	first, carried := trimDetail(e, sent, watchDetailBudget)
	data, _ := json.Marshal(first)
	if len(carried) != 3 || !bytes.Contains(data, []byte(`"command":["/bin/echo","c"]`)) || !bytes.Contains(data, []byte(`"failures":[{"index":3,"code":2}]`)) {
		t.Fatal(carried, string(data))
	}
	for _, id := range carried {
		sent[id] = true
	}
	second, carried := trimDetail(e, sent, watchDetailBudget)
	data, _ = json.Marshal(second)
	if len(carried) != 0 || bytes.Contains(data, []byte(`"command"`)) || !bytes.Contains(data, []byte(`"failures"`)) {
		t.Fatal("command sent twice or failures lost", string(data))
	}
	if original, _ := json.Marshal(e); !bytes.Contains(original, []byte(`"command":["/bin/echo","a"]`)) {
		t.Fatal("trimming changed the shared event")
	}
	none, carried := trimDetail(e, map[int]bool{}, -1)
	if data, _ = json.Marshal(none); len(carried) != 0 || bytes.Contains(data, []byte(`"command"`)) || bytes.Contains(data, []byte(`"failures"`)) {
		t.Fatal("no detail when over the line", string(data))
	}
	tight, carried := trimDetail(e, map[int]bool{}, 30)
	if data, _ = json.Marshal(tight); len(carried) != 1 {
		t.Fatal("budget", carried, string(data))
	}
}

// A label limit travels with its label, so a viewer can say "label limit 1 (1 running)".
func TestWatchLabelLimit(t *testing.T) {
	s := observationPool(4)
	s.pool.Add(pool.Spec{Label: "emdb:disk", Count: 3, MaxLabel: 1})
	s.pool.Add(pool.Spec{Label: "emdb:disk", Count: 3, MaxLabel: 1})
	s.pool.Next(time.Now())
	g := s.overview(time.Now()).Groups[0]
	if g.MaxLabel != 1 || g.Running != 1 || g.Holds["label limit"] == 0 {
		t.Fatal(g.MaxLabel, g.Running, g.Holds)
	}
}

// A new task nulls the label's CPUs; the measured ones still give a lower bound.
func TestWatchMeasuredCPUs(t *testing.T) {
	s := observationPool(4)
	now := time.Now()
	s.pool.Add(pool.Spec{Label: "emdb:inject", Count: 9})
	a := s.pool.Next(now)
	s.pool.Sample(now.Add(time.Second), map[*pool.Task]time.Duration{a: 800 * time.Millisecond})
	if g := s.overview(now).Groups[0]; g.CPUs == nil || g.Measured != nil {
		t.Fatal("all measured", g.CPUs, g.Measured)
	}
	s.pool.Next(now.Add(time.Second))
	g := s.overview(now).Groups[0]
	if g.CPUs != nil || g.Measured == nil || *g.Measured <= 0 {
		t.Fatal("one pending", g.CPUs, g.Measured)
	}
}

// Tasks of jobs past the sixteen listed still count. On dude a "More jobs"
// row of 59 running tasks read ~0.0 CPUs and its work showed as Other.
func TestWatchOverflowCPU(t *testing.T) {
	s := observationPool(40)
	now := time.Now()
	for i := range 20 {
		s.pool.Add(pool.Spec{Label: fmt.Sprintf("rig:unit/%02d", i), Count: 1})
	}
	var rest []*pool.Task
	for task := s.pool.Next(now); task != nil; task = s.pool.Next(now) {
		task.Pending, task.Rate = false, 0.5
		if task.Job.Label >= "rig:unit/16" {
			rest = append(rest, task)
		}
	}
	v := s.overview(now)
	if len(v.Groups) != watchGroupLimit || v.Omitted.Running != 4 || len(rest) != 4 ||
		v.Omitted.CPUs == nil || *v.Omitted.CPUs != 2 || v.Omitted.Measured != nil {
		t.Fatal(v.Omitted, len(rest))
	}
	rest[0].Pending = true
	v = s.overview(now)
	if v.Omitted.CPUs != nil || v.Omitted.Measured == nil || *v.Omitted.Measured != 1.5 {
		t.Fatal(v.Omitted)
	}
	data, err := json.Marshal(v.Omitted)
	if err != nil || !bytes.Contains(data, []byte(`"cpus_measured":1.5`)) || bytes.Contains(data, []byte(`"cpus":`)) {
		t.Fatal(string(data), err)
	}
}
