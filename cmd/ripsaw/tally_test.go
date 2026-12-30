package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"math"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestTallyKeepsFinishedRunsUntilTheJobIsOver(t *testing.T) {
	var ts tallies
	at := time.Unix(1000, 0)
	count := func() (int, int) {
		v := ts.view("a:b", &watchProgress{})
		if v == nil {
			return 0, 0
		}
		return v.Done + v.Failed + v.Withdrawn, v.Total
	}
	want := func(ended, total int) {
		t.Helper()
		if e, n := count(); e != ended || n != total {
			t.Fatalf("ended %d of %d, want %d of %d", e, n, ended, total)
		}
	}
	ts.submitted("a:b", 0, at)
	want(0, 0) // one plain run says nothing its own progress does not
	ts.started("a:b", at)
	ts.started("a:b", at.Add(time.Second))
	if s := ts.jobs["a:b"].StartMS; s != at.UnixMilli() {
		t.Fatalf("start %d", s)
	}
	ts.submitted("a:b", 0, at)
	ts.ended("a:b", 1, 0, 0, false, at)
	want(1, 0)
	if v := ts.view("a:b", &watchProgress{Done: 2, Failed: 1, Withdrawn: 1}); v.Done != 3 || v.Failed != 1 || v.Withdrawn != 1 {
		t.Fatalf("active runs not added: %+v", v)
	}
	ts.ended("a:b", 0, 1, 0, false, at)
	want(2, 0)

	// A short pause keeps the count of a job whose size is not known.
	ts.submitted("a:b", 0, at.Add(tallyShort-time.Second))
	want(2, 0)
	ts.ended("a:b", 1, 0, 0, false, at.Add(tallyShort))
	ts.submitted("a:b", 0, at.Add(2*tallyShort))
	want(0, 0)
	ts.ended("a:b", 0, 0, 0, false, at.Add(2*tallyShort))

	// A job of known size that is going well may pause for longer. After a
	// failure, a pause means someone is fixing it and will start over.
	at = at.Add(tallyIdle)
	ts.submitted("a:b", 9, at)
	ts.ended("a:b", 1, 0, 0, false, at)
	ts.submitted("a:b", 9, at.Add(tallyIdle-time.Second))
	want(1, 9)
	ts.ended("a:b", 0, 1, 0, false, at)
	ts.submitted("a:b", 9, at.Add(tallyShort-time.Second))
	want(2, 9)
	ts.ended("a:b", 1, 0, 0, false, at)
	ts.submitted("a:b", 9, at.Add(tallyShort))
	want(0, 9)

	// Stopping a job ends it at once: the next run is a new attempt.
	ts.submitted("a:b", 9, at)
	ts.ended("a:b", 1, 0, 0, false, at)
	ts.ended("a:b", 0, 1, 0, true, at)
	ts.submitted("a:b", 9, at)
	want(0, 9)
	// One cancelled run among others does not.
	ts.submitted("a:b", 9, at)
	ts.ended("a:b", 0, 0, 1, true, at)
	ts.ended("a:b", 1, 0, 0, false, at)
	ts.submitted("a:b", 9, at)
	want(2, 9)
	ts.ended("a:b", 1, 0, 0, false, at)

	// A job that reached its total starts over at once, as a gate run twice.
	at = at.Add(4 * tallyIdle)
	for range 2 {
		for i := range 3 {
			ts.submitted("a:b", 3, at)
			want(i, 3)
			ts.ended("a:b", 1, 0, 0, false, at)
		}
	}
	// So does one submitted with another total. While runs are outstanding a
	// changed total corrects the job instead.
	ts.submitted("a:b", 3, at)
	ts.ended("a:b", 1, 0, 0, false, at)
	ts.submitted("a:b", 9, at)
	want(0, 9)
	ts.submitted("a:b", 8, at)
	want(0, 8)

	// Names used once do not pile up.
	for i := range 100 {
		name := "once:" + strconv.Itoa(i)
		ts.submitted(name, 0, at)
		ts.ended(name, 1, 0, 0, false, at)
	}
	ts.submitted("a:c", 0, at.Add(tallyIdle))
	if len(ts.jobs) != 2 {
		t.Fatalf("%d jobs kept, want a:b and a:c", len(ts.jobs))
	}
	var big tally
	big.add(math.MaxInt, 1, 0)
	big.add(1, math.MaxInt, 1)
	if big.Done != math.MaxInt || big.Failed != math.MaxInt || big.ended() != math.MaxInt {
		t.Fatalf("wrapped: %+v", big)
	}
}

// One run after another under one job name, as a gate submits its slices.
// The feed counts the finished ones against --job-total, across an update.
func TestJobTotal(t *testing.T) {
	t.Setenv("RIPSAW_TEST_HANDOFF", "1")
	startPool(t, 4)
	run := []string{"run", "-j", "gate:oracle", "--job-total", "5", "--", "sh", "-c"}
	check(t, 0, append(run, "true")...)
	check(t, 3, append(run, "exit 3")...)
	const gate = `while [ ! -f "$RIPSAW_HOME/open" ]; do [ -d "$RIPSAW_HOME" ] || exit 1; sleep .02; done`
	one := background(t, new(bytes.Buffer), new(bytes.Buffer), append(run, gate)...)
	two := background(t, new(bytes.Buffer), new(bytes.Buffer), append(run, gate)...)
	plain := background(t, new(bytes.Buffer), new(bytes.Buffer), "run", "-j", "gate:plain", "--", "sh", "-c", gate)
	until(t, func(v snapshot) bool { return len(v.Tasks) == 3 })

	// feed is the first overview's tally for a job, and whether hello offers it.
	feed := func(job string) (*tally, bool) {
		t.Helper()
		w := command("watch", "--jsonl")
		out, err := w.StdoutPipe()
		if err != nil {
			t.Fatal(err)
		}
		if err := w.Start(); err != nil {
			t.Fatal(err)
		}
		defer func() { w.Process.Kill(); w.Wait() }()
		lines := bufio.NewScanner(out)
		lines.Buffer(nil, 1<<20)
		offered := false
		for i := 0; i < 20 && lines.Scan(); i++ {
			offered = offered || strings.Contains(lines.Text(), `"job_tally"`)
			var e struct {
				Type   string `json:"type"`
				Groups []struct {
					Label string `json:"label"`
					Tally *tally `json:"tally"`
				} `json:"groups"`
			}
			if json.Unmarshal(lines.Bytes(), &e) != nil || e.Type != "overview" {
				continue
			}
			for _, g := range e.Groups {
				if g.Label == job {
					return g.Tally, offered
				}
			}
			t.Fatalf("no group %s in %s", job, lines.Text())
		}
		t.Fatal("no overview")
		return nil, false
	}
	expect := func() {
		t.Helper()
		v, offered := feed("gate:oracle")
		if v == nil || !offered || v.Total != 5 || v.Done != 1 || v.Failed != 1 || v.Withdrawn != 0 || v.StartMS == 0 {
			t.Fatalf("tally %+v, offered %v", v, offered)
		}
		if v, _ := feed("gate:plain"); v != nil {
			t.Fatalf("a lone run has a tally: %+v", v)
		}
	}
	expect()
	if !requestUpgrade(t).Reload {
		t.Fatal("no handover")
	}
	until(t, func(v snapshot) bool { return v.PoolRelease == "v0.0.1" })
	expect()

	if err := os.WriteFile(os.Getenv("RIPSAW_HOME")+"/open", nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if one.Wait() != nil || two.Wait() != nil || plain.Wait() != nil {
		t.Fatal("a run failed after the update")
	}
	for _, bad := range [][]string{{"--job-total", "-1"}, {"--job-total", "2", "-n", "3"}} {
		if out := check(t, 2, append(append([]string{"run"}, bad...), "--", "true")...); !strings.Contains(out, "--job-total must be at least -n") {
			t.Fatal(out)
		}
	}
	if out := check(t, 2, "run", "--host", "auto", "--job-total", "4", "--", "true"); !strings.Contains(out, "--job-total") {
		t.Fatal(out)
	}
}
