package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"
)

// recorded waits for run id's record in jobs.jsonl, which the pool writes
// on its own goroutine after the client has its result.
func recorded(t *testing.T, id int) jobRecord {
	t.Helper()
	for stop := time.Now().Add(5 * time.Second); time.Now().Before(stop); time.Sleep(20 * time.Millisecond) {
		out, err := command("history", "--json", strconv.Itoa(id)).Output()
		var r jobRecord
		if err == nil && json.Unmarshal(out, &r) == nil {
			return r
		}
	}
	t.Fatalf("run %d never recorded", id)
	return jobRecord{}
}

// run --name names one run, so a runner keeps one job for every test case
// (rig:unit) and the case goes in the name. Rig put each case in the job
// name instead: 6,504 job names on pup, two thirds used once, so learned
// memory, --max-job and the app's job grouping never worked for them.
func TestRunName(t *testing.T) {
	startPool(t, 2)
	var stderr bytes.Buffer
	// --max 1 keeps task 2 waiting: the pool admits by measured CPU, so a
	// budget of 2 does not stop sleeping tasks from all starting.
	c := background(t, new(bytes.Buffer), &stderr, "run", "-j", "app:unit", "--name", "probes 27.057", "-n", "2", "--max", "1", "--", "sh", "-c", gated)
	until(t, func(v snapshot) bool { return len(v.Jobs) == 1 })
	plain := background(t, new(bytes.Buffer), new(bytes.Buffer), "run", "-j", "app:other", "--", "sh", "-c", "sleep 30")
	v := until(t, func(v snapshot) bool { return len(v.Jobs) == 2 && len(v.Tasks) == 2 })
	if v.Jobs[0].Label != "app:unit" || v.Jobs[0].Name != "probes 27.057" || v.Jobs[1].Name != "" {
		t.Fatalf("status JSON: %+v", v.Jobs)
	}
	text := check(t, 0, "status")
	if !strings.Contains(text, "JOB         NAME") || !regexp.MustCompile(`(?m)^1 +app:unit +probes 27\.057 +1 `).MatchString(text) ||
		!regexp.MustCompile(`(?m)^2 +app:other +- +0 `).MatchString(text) {
		t.Fatalf("status text:\n%s", text)
	}

	// The watch feed sends the name once with the run's detail, behind a
	// capability, so an older app ignores it.
	w := command("watch", "--jsonl")
	out, err := w.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := w.Start(); err != nil {
		t.Fatal(err)
	}
	lines := bufio.NewScanner(out)
	lines.Buffer(nil, 1<<20)
	var hello, named bool
	for i := 0; i < 20 && lines.Scan() && !named; i++ {
		hello = hello || strings.Contains(lines.Text(), `"run_name"`)
		named = strings.Contains(lines.Text(), `"name":"probes 27.057"`)
	}
	w.Process.Kill()
	w.Wait()
	if !hello || !named {
		t.Fatalf("watch: capability %v, name %v", hello, named)
	}

	releaseTask(t, 1)
	releaseTask(t, 2)
	if err := c.Wait(); err != nil {
		t.Fatal(err, stderr.String())
	}
	plain.Process.Kill()
	r := recorded(t, v.Jobs[0].ID)
	if r.Name != "probes 27.057" || r.Label != "app:unit" {
		t.Fatalf("history record: %+v", r)
	}
	if out := check(t, 0, "history", strconv.Itoa(r.ID)); !strings.Contains(out, "name       probes 27.057") {
		t.Fatalf("history detail:\n%s", out)
	}
	if out := check(t, 0, "history"); !strings.Contains(out, "NAME") || !strings.Contains(out, "probes 27.057") {
		t.Fatalf("history table:\n%s", out)
	}

	for _, bad := range []string{strings.Repeat("x", 121), "two\nlines", "tab\there", "\xff", "bidi \u202e override"} {
		if out := check(t, 2, "run", "--name", bad, "--", "true"); !strings.Contains(out, "--name is one line of text up to 120 bytes") {
			t.Fatal(out)
		}
	}
	check(t, 0, "run", "--name", strings.Repeat("é", 60), "--", "true")
}

// A solo line names the run last, so a harness matching
// "SOLO job N (JOB) <state>" still matches a named run.
func TestSoloLineName(t *testing.T) {
	v := &soloView{ID: 5, Label: "emdb:bench", Name: "case 9", State: "active"}
	if got := v.message(); got != `SOLO job 5 (emdb:bench) active. Only this job may start tasks. Name: "case 9".` {
		t.Fatal(got)
	}
	v.Name = ""
	if got := v.named(v.title() + " ended."); got != "SOLO job 5 (emdb:bench) ended." {
		t.Fatal(got)
	}
}
