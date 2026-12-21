package main

import (
	"bytes"
	"encoding/json"
	"strconv"
	"strings"
	"testing"
)

// set --run --last K stops a run from starting tasks above RIPSAW_INDEX K,
// so the rest can go to another host. Emdb did this twice by editing index
// guards into its script.
func TestSetLast(t *testing.T) {
	startPool(t, 4)
	script := `echo "$RIPSAW_INDEX/$RIPSAW_COUNT"; ` + gated
	var stdout, stderr bytes.Buffer
	c := background(t, &stdout, &stderr, "run", "-j", "emdb:case", "-n", "10", "--max", "2", "--", "sh", "-c", script)
	until(t, func(v snapshot) bool { return len(v.Tasks) == 2 && v.Jobs[0].Waiting == 8 })

	out := check(t, 0, "set", "--run", "1", "--last", "5")
	want := "run 1 starts no task above RIPSAW_INDEX 5; left out 5 waiting tasks, 6 to 10\nsubmit the rest elsewhere with: --index-base 5 -n 5 --count-total 10"
	if !strings.Contains(out, want) {
		t.Fatalf("got %q", out)
	}
	v := until(t, func(v snapshot) bool { return true })
	if j := v.Jobs[0]; j.Total != 5 || j.Waiting != 3 || j.HandedOff != 5 || j.Cancelled != 0 {
		t.Fatalf("after --last: %+v", j)
	}
	if text := check(t, 0, "status"); !strings.Contains(text, "5 handed off") {
		t.Fatal(text)
	}
	// Lower than what already started: tasks 1 and 2 carry on, and only
	// the tasks never started go.
	out = check(t, 0, "set", "--run", "1", "--last", "1", "--json")
	var h handoffView
	if err := json.Unmarshal([]byte(out), &h); err != nil {
		t.Fatal(err, out)
	}
	if h.Last != 2 || h.Dropped != 3 || h.From != 3 || h.To != 5 || h.Started != 1 || h.Running != 1 || h.HandedOff != 8 ||
		h.Flags != "--index-base 2 -n 3 --count-total 10" {
		t.Fatalf("--last below the started tasks: %+v", h)
	}
	if out := check(t, 0, "set", "--run", "1", "--last", "7"); !strings.Contains(out, "no waiting task was above it") {
		t.Fatal(out)
	}
	releaseTask(t, 1)
	releaseTask(t, 2)
	if err := c.Wait(); err != nil {
		t.Fatal("a run that handed off its rest succeeds:", err, stderr.String())
	}
	if got := stdout.String(); got != "1/10\n2/10\n" && got != "2/10\n1/10\n" {
		t.Fatalf("RIPSAW_COUNT stays 10 and nothing above 2 started: %q", got)
	}
	if r := recorded(t, 1); r.Outcome != "succeeded" || r.Count != 2 || r.Done != 2 || r.HandedOff != 8 {
		t.Fatalf("history: %+v", r)
	}

	// A slice: K is an absolute index, at least the slice's base.
	stdout.Reset()
	c = background(t, &stdout, &stderr, "run", "-n", "4", "--max", "1", "--index-base", "10", "--count-total", "20", "--", "sh", "-c", script)
	v = until(t, func(v snapshot) bool { return len(v.Jobs) == 1 && len(v.Tasks) == 1 })
	id := strconv.Itoa(v.Jobs[0].ID)
	if out := check(t, 2, "set", "--run", id, "--last", "9"); !strings.Contains(out, "--last must be at least 10") {
		t.Fatal(out)
	}
	if out := check(t, 0, "set", "--run", id, "--last", "12"); !strings.Contains(out, "--index-base 12 -n 2 --count-total 20") {
		t.Fatal(out)
	}
	for i := 11; i <= 14; i++ {
		releaseTask(t, i)
	}
	if err := c.Wait(); err != nil || stdout.String() != "11/20\n12/20\n" {
		t.Fatal(err, stdout.String(), stderr.String())
	}

	if out := check(t, 1, "set", "--run", "99", "--last", "3"); !strings.Contains(out, "unknown or finished run 99") {
		t.Fatal(out)
	}
	for _, bad := range [][]string{{"--last", "3"}, {"--run", "1", "--last", "3", "--max", "2"}, {"--run", "1", "--last", "-1"}, {"--job", "app:x", "--last", "3"}} {
		check(t, 2, append([]string{"set"}, bad...)...)
	}
}
