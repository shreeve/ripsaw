package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/shreeve/ripsaw/internal/meter"
	"github.com/shreeve/ripsaw/internal/pool"
)

// Status and the watch feed name the command and the latest failures.
func TestStatusCommandAndFailures(t *testing.T) {
	s, j := storyPool(4)
	b := s.jobs[j]
	b.client.Args = []string{"/bin/sh", "-c", "exit 3"}
	for i := 1; i <= 7; i++ {
		b.fail(i, 100+i, "")
	}
	kept := b.failures
	b.fail(8, 137, "host out of memory")
	v := s.status().Jobs[0]
	if strings.Join(v.Command, " ") != "/bin/sh -c exit 3" || v.CommandMore != 0 || v.Retries != 0 {
		t.Fatal(v.Command, v.CommandMore)
	}
	if len(v.Failures) != keptFailures || v.Failures[0] != (failure{4, 104, ""}) || v.Failures[4] != (failure{8, 137, "host out of memory"}) ||
		kept[0] != (failure{3, 103, ""}) || kept[4] != (failure{7, 107, ""}) {
		t.Fatal("latest failures, oldest first, without changing a published list", v.Failures, kept)
	}
	if v.FailedMore != 0 {
		t.Fatal("failed_more", v.FailedMore)
	}
	w := s.overview(time.Now()).Groups[0].Progress
	if strings.Join(w.Command, " ") != "/bin/sh -c exit 3" || len(w.Failures) != keptFailures {
		t.Fatal("watch detail", w.jobDetail)
	}
	long := append([]string{"tool"}, strings.Split(strings.Repeat("argument ", 2000), " ")...)
	shown, more := shownCommand(long, commandBytes)
	if len(strings.Join(shown, " ")) > commandBytes || len(shown)+more != len(long) || more == 0 {
		t.Fatal(len(shown), more)
	}
	j2 := s.pool.Add(pool.Spec{Label: "x:retry", Count: 2, Retries: 2})
	s.jobs[j2] = &batch{client: &client{}}
	if r := s.status().Jobs[1]; r.Retries != 2 {
		t.Fatal("retries", r.Retries)
	}
}

func storyPool(n int) (*server, *pool.Job) {
	s := observationPool(n)
	j := s.pool.Add(pool.Spec{Project: "emdb", Label: "emdb:model", Count: 1000, Max: 30})
	s.jobs[j] = &batch{client: &client{request: request{Timeout: time.Minute}}}
	return s, j
}

// The panel's example: 30 at a time, 12.7 s each, 0.33 CPU each.
func TestStoryETA(t *testing.T) {
	s, j := storyPool(96)
	now := time.Now()
	b := s.jobs[j]
	v := s.story(j, "", s.storyBook(now))
	if v.ETAReason != "too_few" || v.ETALoMS != nil || v.Max != 30 || v.TimeoutMS != 60000 {
		t.Fatal(v)
	}
	var tasks []*pool.Task
	for range 30 {
		tasks = append(tasks, s.pool.Next(now))
		s.pool.Finish(tasks[len(tasks)-1], 0, time.Millisecond) // counts only
	}
	for range 30 {
		x := s.pool.Next(now.Add(-6350 * time.Millisecond)) // half way through
		if x == nil {
			t.Fatal("blocked", s.pool.JobBlocked(j), s.pool.Blocked())
		}
		tasks = append(tasks, x)
	}
	for range 300 {
		b.sums.add(12700*time.Millisecond, 4191*time.Millisecond, 0)
	}
	v = s.story(j, "", s.storyBook(now))
	if v.ETAReason != "ok" || v.FinishedN != 300 || v.FinishedWallMS != 3810000 || v.FinishedCPUMS != 1257300 || v.FastExits != 0 {
		t.Fatal(v)
	}
	// 940 waiting at 30 per 12.7 s, plus the 6.35 s the running wave still needs.
	if want := int64(940*12700/30 + 6350); *v.ETALoMS != want || *v.ETAHiMS != want {
		t.Fatal(*v.ETALoMS, *v.ETAHiMS, want)
	}
	// Running below its share: the fair rate gives eta_lo, the observed eta_hi.
	for _, x := range tasks[30:50] {
		s.pool.Finish(x, 0, time.Millisecond)
	}
	v = s.story(j, "", s.storyBook(now))
	if *v.ETALoMS >= *v.ETAHiMS || *v.ETAHiMS != int64(940*12700/10+6350) {
		t.Fatal(*v.ETALoMS, *v.ETAHiMS)
	}
	s.trackShares(now)
	if b.sums.belowSince.IsZero() || s.story(j, "", s.storyBook(now)).ETAReason != "ok" {
		t.Fatal("starved too soon")
	}
	if v := s.story(j, "", s.storyBook(now.Add(starvedAfter+time.Second))); v.ETAReason != "starved" || v.ETALoMS == nil {
		t.Fatal("starved", v)
	}
	for _, x := range tasks[50:] {
		s.pool.Finish(x, 0, time.Millisecond)
	}
	if v := s.story(j, "cpu", s.storyBook(now)); v.ETAReason != "waiting_for_cpu" || v.ETALoMS != nil {
		t.Fatal(v)
	}
}

func TestFinishedSums(t *testing.T) {
	var f finishedSums
	f.add(300*time.Millisecond, 0, 0)
	f.add(300*time.Millisecond, 0, 1)
	f.add(2*time.Second, time.Second, 0)
	if f.n != 3 || f.fast != 1 || f.wall != 2600*time.Millisecond || f.mean() != 2.6/3 {
		t.Fatal(f)
	}
	s, j := storyPool(4)
	j.Retries = 1
	now := time.Now()
	s.finish(s.pool.Next(now), 1, 0, time.Time{}) // requeued, not a failure
	s.finish(s.pool.Next(now), 0, 0, time.Time{})
	if s.done != 1 || s.failed != 0 || j.Retried != 1 {
		t.Fatal(s.done, s.failed, j.Retried)
	}
	j.Retries = 0
	s.finish(s.pool.Next(now), 1, 0, time.Time{})
	if s.done != 1 || s.failed != 1 {
		t.Fatal(s.done, s.failed)
	}
}

// The terms admission used are published, and the text names the one holding.
func TestStatusAvailable(t *testing.T) {
	s, j := storyPool(10)
	other := s.pool.Add(pool.Spec{Project: "rig", Label: "rig:proj", Count: 1})
	s.jobs[other] = &batch{client: &client{}}
	now := time.Now()
	x := s.pool.Next(now)
	s.pool.Sample(now.Add(time.Second), map[*pool.Task]time.Duration{x: time.Second})
	v := s.status()
	if v.HostIdle != nil || v.Available != 9 || v.Charge != 1 || v.CPULimit != "" {
		t.Fatal("budget only", v.cpuView)
	}
	s.pool.SetHostIdle(0.25, true)
	v = s.status()
	if *v.HostIdle != 0.25 || v.Available != 0.25 || v.Charge != 1 || v.CPULimit != "host idle" || v.Jobs[1].Held != "cpu" {
		t.Fatal("host idle", v.cpuView, v.Jobs)
	}
	var out bytes.Buffer
	v.write(&out)
	if !strings.Contains(out.String(), "cpu (host idle)") || !strings.Contains(out.String(), "Available 0.25, limited by host idle") {
		t.Fatal(out.String())
	}
	// Outside programs are named only when the host is busier than Ripsaw's
	// own charge; a full pool of Ripsaw work is not their doing.
	for _, c := range []struct {
		busy float64
		want string
	}{{1.5, "limited by host idle CPUs\n"}, {9.75, "limited by host idle CPUs (programs outside Ripsaw use about 8.75)\n"}} {
		v.Host = &meter.Host{CPUs: 10, Busy: c.busy, Idle: 10 - c.busy}
		out.Reset()
		v.write(&out)
		if !strings.Contains(out.String(), c.want) {
			t.Error(c.busy, out.String())
		}
	}
	data, _ := json.Marshal(v)
	for _, key := range []string{`"balance":9`, `"available":0.25`, `"charge":1`, `"host_idle":0.25`, `"cpu_limit":"host idle"`, `"done_total":0`, `"held":"cpu"`, `"max":30`, `"eta_reason":"too_few"`} {
		if !bytes.Contains(data, []byte(key)) {
			t.Error("missing", key, string(data))
		}
	}
	w := s.overview(now)
	if w.Available != 0.25 || *w.HostIdle != 0.25 || w.Groups[0].Progress.Max != 30 || w.Groups[0].Progress.OldestStartMS != now.UnixMilli() {
		t.Fatal("watch", w.cpuView, w.Groups[0].Progress)
	}
	_ = j
}

func TestSoloNamesOldestTask(t *testing.T) {
	s := observationPool(4)
	now := time.Now()
	a := s.pool.Add(pool.Spec{Label: "emdb:test", Count: 2})
	first := s.pool.Next(now.Add(-time.Hour))
	s.pool.Sample(now, map[*pool.Task]time.Duration{first: 0})
	s.pool.Next(now)
	s.pool.Add(pool.Spec{Label: "rig:timing", Count: 1, Solo: true})
	v := s.soloStatus()
	if v.State != "draining" || v.OldestJob != a.ID || v.OldestStartMS != now.Add(-time.Hour).UnixMilli() {
		t.Fatal(v)
	}
}

// Every finished attempt adds its CPU on macOS and Linux alike.
func TestFinishedCPU(t *testing.T) {
	startPool(t, 2)
	release := filepath.Join(os.Getenv("RIPSAW_HOME"), "release")
	job := command("run", "-n", "2", "--max", "1", "-l", "cpu:sums", "--", "sh", "-c",
		`if [ "$RIPSAW_INDEX" = 1 ]; then i=0; while [ $i -lt 80000 ]; do i=$((i+1)); done; exit 0; fi
		while [ ! -f "$RIPSAW_HOME/release" ]; do [ -d "$RIPSAW_HOME" ] || exit 1; sleep .03; done`)
	if err := job.Start(); err != nil {
		t.Fatal(err)
	}
	v := until(t, func(v snapshot) bool { return len(v.Jobs) == 1 && v.Jobs[0].FinishedN == 1 })
	if j := v.Jobs[0]; j.FinishedCPUMS < 20 || j.FinishedCPUMS > j.FinishedWallMS+50 || j.Max != 1 || j.FirstStartMS == 0 || v.DoneTotal != 1 {
		t.Fatal(j.jobStory, v.DoneTotal)
	}
	if err := os.WriteFile(release, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := job.Wait(); err != nil {
		t.Fatal(err)
	}
}

// A live pool reads host idle on its own timer unless told not to.
func TestHostIdleReported(t *testing.T) {
	startPressurePool(t, config{budget: 1, period: 40 * time.Millisecond, hostIdle: true}, 1)
	until(t, func(v snapshot) bool { return v.HostIdle != nil && v.Available <= v.Balance })
}

func TestHostIdleSurvivesHandoff(t *testing.T) {
	for _, on := range []bool{true, false} {
		cfg := defaults()
		cfg.groups.Mode, cfg.hostIdle = "auto", on
		var asJSON bool
		got, code := settings(flag.NewFlagSet("serve", flag.ContinueOnError), cfg.resumeArgs(), &request{Op: "serve"}, &asJSON)
		if code >= 0 || got.hostIdle != on {
			t.Fatal(on, code, cfg.resumeArgs())
		}
	}
}

func TestDiskReserveSurvivesHandoff(t *testing.T) {
	cfg := defaults()
	cfg.groups.Mode, cfg.diskReserve = "auto", 15<<30
	var asJSON bool
	got, code := settings(flag.NewFlagSet("serve", flag.ContinueOnError), cfg.resumeArgs(), &request{Op: "serve"}, &asJSON)
	if code >= 0 || got.diskReserve != 15<<30 {
		t.Fatal(code, got.diskReserve, cfg.resumeArgs())
	}
	// No reserve travels too, so the next image does not read a saved one.
	cfg.diskReserve = 0
	if !slices.Contains(cfg.resumeArgs(), "--disk-reserve") {
		t.Fatal(cfg.resumeArgs())
	}
}

// emdb has used more CPU than rig at equal weight, so rig starts next:
// emdb waits its fair-share turn, and only rig waits plainly for CPU.
func TestFairShareHold(t *testing.T) {
	s := observationPool(10)
	now := time.Now()
	emdb := s.pool.Add(pool.Spec{Project: "emdb", Label: "emdb:inject", Count: 100})
	s.jobs[emdb] = &batch{client: &client{}}
	live := map[*pool.Task]time.Duration{}
	for i := 0; i < 3; i++ {
		live[s.pool.Next(now)] = 3 * time.Second
	}
	s.pool.Sample(now.Add(time.Second), live)
	rig := s.pool.Add(pool.Spec{Project: "rig", Label: "rig:build", Count: 10})
	s.jobs[rig] = &batch{client: &client{}}
	s.pool.SetHostIdle(0.25, true)
	v := s.status()
	e, r := v.Jobs[0], v.Jobs[1]
	if e.Held != "fair share" || e.Share == nil || e.Share.ShareProject != "rig" || e.Share.Project != "emdb" ||
		e.Share.Weight != 1 || e.Share.ShareWeight != 1 || e.Share.CPUs <= e.Share.ShareCPUs {
		t.Fatal("emdb", e.Held, e.Share)
	}
	if r.Held != "cpu" || r.Share != nil {
		t.Fatal("rig", r.Held, r.Share)
	}
	var out bytes.Buffer
	v.write(&out)
	if !strings.Contains(out.String(), "fair share (rig's turn)") {
		t.Fatal(out.String())
	}
	w := s.overview(now)
	for _, g := range w.Groups {
		if g.Label == "emdb:inject" && (g.Holds["fair share"] != e.Waiting || g.Progress.Share == nil || g.Progress.Share.ShareProject != "rig") {
			t.Fatal("watch", g.Holds, g.Progress.Share)
		}
		if g.Label == "rig:build" && g.Holds["cpu"] != 10 {
			t.Fatal("watch rig", g.Holds)
		}
	}
	// History counts it under the same name, from the submission on.
	s.jobs[emdb].submittedMS, s.jobs[rig].submittedMS = now.Add(-time.Minute).UnixMilli(), now.Add(500*time.Millisecond).UnixMilli()
	s.trackWaits(now)
	s.trackWaits(now.Add(time.Second))
	if e, r := s.jobs[emdb].waits, s.jobs[rig].waits; len(e) != 1 || e["fair share"] != time.Second ||
		len(r) != 1 || r["cpu"].Round(10*time.Millisecond) != 500*time.Millisecond {
		t.Fatal("waits", e, r)
	}
	// With CPU free, nobody waits a turn.
	s.pool.SetHostIdle(8, true) // idle is the lower of the last two readings
	s.pool.SetHostIdle(8, true)
	if v = s.status(); v.Jobs[0].Held == "fair share" {
		t.Fatal("free CPU", v.Jobs[0].Held)
	}
}
