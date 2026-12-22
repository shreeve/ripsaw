package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// jobsOn waits for n records in the pool's job history, newest first.
// Records are written off the scheduler loop, so they may trail the reply.
func jobsOn(t *testing.T, n int) []jobRecord {
	t.Helper()
	path := filepath.Join(os.Getenv("RIPSAW_HOME"), "jobs.jsonl")
	for stop := time.Now().Add(5 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		records, err := readHistory(path)
		if err != nil {
			t.Fatal(err)
		}
		if len(records) >= n || time.Now().After(stop) {
			if len(records) != n {
				t.Fatalf("want %d job records, got %+v", n, records)
			}
			return records
		}
	}
}

// samePath compares directories through symlinks such as /tmp on macOS.
func samePath(a, b string) bool {
	a, _ = filepath.EvalSymlinks(a)
	b, _ = filepath.EvalSymlinks(b)
	return a != "" && a == b
}

// An agent once cancelled another agent's queued job, and nobody could
// tell who had submitted it: the pool forgot the job as it ended. Every
// ended job now leaves a record, and a cancellation names its canceller.
func TestJobRecord(t *testing.T) {
	startPool(t, 2)
	home := os.Getenv("RIPSAW_HOME")
	work := t.TempDir()

	ok := command("run", "-l", "app:ok", "--", "true")
	ok.Dir = work
	if err := ok.Run(); err != nil {
		t.Fatal(err)
	}
	check(t, 3, "run", "-l", "app:bad", "--", "sh", "-c", "exit 3")

	// A held job, cancelled by another client from another directory.
	var stderr bytes.Buffer
	first := background(t, new(bytes.Buffer), new(bytes.Buffer), "run", "-l", "app:first", "--", "sh", "-c", gated)
	// Job 3 must exist before --after names it, or the pool refuses it.
	until(t, func(v snapshot) bool { return len(v.Jobs) == 1 })
	queued := background(t, new(bytes.Buffer), &stderr, "run", "-l", "app:queued", "--after", "3", "--", "echo", "two words")
	until(t, func(v snapshot) bool { return len(v.Jobs) == 2 })
	cancel := command("cancel", "4")
	cancel.Dir = home
	if out, err := cancel.CombinedOutput(); err != nil {
		t.Fatal(err, string(out))
	}
	if err := queued.Wait(); queued.ProcessState.ExitCode() != 130 {
		t.Fatal(err, stderr.String())
	}
	releaseTask(t, 1)
	if err := first.Wait(); err != nil {
		t.Fatal(err)
	}

	records := jobsOn(t, 4)
	r := records[1] // job 4 ended before job 3
	if r.ID != 4 || r.Label != "app:queued" || r.Outcome != "cancelled" || r.Code != 130 ||
		strings.Join(r.Args, "|") != "echo|two words" || r.Count != 1 || r.Done != 0 {
		t.Fatalf("cancelled record %+v", r)
	}
	if r.PID != queued.Process.Pid || r.Submitted.IsZero() || r.Ended.Before(r.Submitted) || r.Started != nil {
		t.Fatalf("submitter pid %d, want %d; times %v %v", r.PID, queued.Process.Pid, r.Submitted, r.Ended)
	}
	if b := r.CancelledBy; b == nil || b.PID != cancel.Process.Pid || !samePath(b.Dir, home) {
		t.Fatalf("cancelled by %+v, want pid %d in %s", b, cancel.Process.Pid, home)
	}
	if !strings.HasPrefix(r.Reason, "cancelled: ripsaw cancel from pid") {
		t.Fatal(r.Reason)
	}
	if r := records[0]; r.ID != 3 || r.Outcome != "succeeded" || r.CancelledBy != nil ||
		r.Started == nil || r.Started.Before(r.Submitted) || r.Ended.Before(*r.Started) {
		t.Fatalf("released record %+v", r)
	}
	if r := records[2]; r.ID != 2 || r.Outcome != "failed" || r.Code != 3 || r.Failed != 1 {
		t.Fatalf("failed record %+v", r)
	}
	if r := records[3]; r.ID != 1 || r.Outcome != "succeeded" || !samePath(r.Dir, work) || r.Done != 1 {
		t.Fatalf("succeeded record %+v", r)
	}
	if st, err := os.Stat(filepath.Join(home, "jobs.jsonl")); err != nil || st.Mode().Perm() != 0600 {
		t.Fatal("history must be private", err)
	}

	// cancel --waiting also names who dropped the work.
	os.Remove(filepath.Join(home, "go.1"))
	c := background(t, new(bytes.Buffer), new(bytes.Buffer), "run", "-l", "app:many", "-n", "4", "--max", "1", "--", "sh", "-c", gated)
	until(t, func(v snapshot) bool { return len(v.Tasks) == 1 })
	check(t, 0, "cancel", "--waiting", "5")
	releaseTask(t, 1)
	c.Wait()
	if r := jobsOn(t, 5)[0]; r.ID != 5 || r.Outcome != "cancelled" || r.Done != 1 || r.Count != 4 || r.CancelledBy == nil || r.CancelledBy.PID <= 0 {
		t.Fatalf("cancel --waiting record %+v", r)
	}
}

// The file never grows past the limit: the full file becomes jobs.jsonl.1,
// replacing the previous one, and history reads both.
func TestJobRecordRotation(t *testing.T) {
	defer func(n int64) { jobLogLimit = n }(jobLogLimit)
	jobLogLimit = 1000
	path := filepath.Join(t.TempDir(), "jobs.jsonl")
	l := openJobLog(path, false)
	for id := 1; id <= 40; id++ {
		l.add(jobRecord{ID: id, Label: "app:x", Args: []string{"true"}, Outcome: "succeeded"})
	}
	l.close()
	for _, p := range []string{path, path + ".1"} {
		if st, err := os.Stat(p); err != nil || st.Size() > jobLogLimit {
			t.Fatal(p, err)
		}
	}
	records, err := readHistory(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(records) == 0 || len(records) >= 40 || records[0].ID != 40 {
		t.Fatalf("rotated history: %d records, newest %+v", len(records), records[0])
	}
	for i := 1; i < len(records); i++ {
		if records[i].ID != records[i-1].ID-1 {
			t.Fatal("history must be contiguous, newest first", records[i-1].ID, records[i].ID)
		}
	}
	// A write that fails is dropped, and later records still land.
	l = openJobLog(filepath.Join(path, "nowhere", "jobs.jsonl"), false)
	l.add(jobRecord{ID: 1})
	l.close()
}

// A huge argument list cannot make one record huge.
func TestJobRecordClipsArguments(t *testing.T) {
	args := []string{"cc"}
	for range 1000 {
		args = append(args, strings.Repeat("x", 100)+".c")
	}
	got := clipArgs(args)
	if n := len(strings.Join(got, " ")); n > 9<<10 || !strings.HasSuffix(got[len(got)-1], "more arguments") {
		t.Fatal(n, got[len(got)-1])
	}
	if short := []string{"go", "test"}; len(clipArgs(short)) != 2 {
		t.Fatal("short commands stay whole")
	}
}

func writeHistory(t *testing.T, dir string, records ...jobRecord) {
	t.Helper()
	var b bytes.Buffer
	for _, r := range records {
		json.NewEncoder(&b).Encode(r)
	}
	b.WriteString("{\"id\": 9, \"label\"\n") // cut short by a crash
	if err := os.WriteFile(filepath.Join(dir, "jobs.jsonl"), b.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
}

// history reads the file directly: no pool starts, and each RIPSAW_HOME
// has its own record.
func TestHistoryCLI(t *testing.T) {
	home := private(t)
	end := time.Date(2026, 12, 18, 14, 3, 11, 0, time.Local)
	began := end.Add(-40 * time.Second)
	writeHistory(t, home,
		jobRecord{ID: 6, Label: "app:test", Args: []string{"go", "test", "./..."}, Dir: "/src/app", Submitted: end.Add(-time.Minute), Started: &began, Ended: end, Count: 1, Done: 1, Outcome: "succeeded", PID: 41},
		jobRecord{ID: 7, Label: "app:lint", Args: []string{"sh", "-c", "echo it's " + strings.Repeat("long ", 30)}, Dir: "/src/app", Submitted: end, Ended: end.Add(time.Second), Count: 4, Done: 1, Failed: 1, Outcome: "cancelled", Code: 130,
			Reason: "cancelled: ripsaw cancel from pid 99", PID: 42, CancelledBy: &jobActor{PID: 99, Dir: "/src/other"}})

	out := check(t, 0, "history")
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if len(lines) != 3 || !strings.HasPrefix(lines[0], "RUN") || !strings.HasPrefix(lines[1], "7 ") || !strings.HasPrefix(lines[2], "6 ") {
		t.Fatalf("history, newest first:\n%s", out)
	}
	if !strings.Contains(lines[1], "cancelled") || !strings.Contains(lines[1], "2026-12-18 14:03:12") || !strings.Contains(lines[1], "app:lint") ||
		!strings.Contains(lines[1], `sh -c 'echo it'\''s long`) || !strings.HasSuffix(lines[1], "...") || len(lines[1]) > 160 {
		t.Fatalf("history line: %q", lines[1])
	}
	if !strings.Contains(lines[2], "go test ./...") {
		t.Fatal(lines[2])
	}
	if out := check(t, 0, "history", "-n", "1"); strings.Count(out, "\n") != 2 || !strings.Contains(out, "app:lint") {
		t.Fatal(out)
	}

	out = check(t, 0, "history", "7")
	for _, want := range []string{"run 7 (app:lint) cancelled", "pid 42", "4: 1 done, 1 failed", "cancelled: ripsaw cancel from pid 99",
		"cancelled by  pid 99 in /src/other", "/src/app", "echo it"} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q in\n%s", want, out)
		}
	}
	if !strings.Contains(out, "started       never") {
		t.Fatalf("a job cancelled before it started:\n%s", out)
	}
	out = check(t, 0, "history", "6")
	for _, want := range []string{"started    2026-12-18 14:02:31, 20s after submission", "ended      2026-12-18 14:03:11, ran 40s"} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q in\n%s", want, out)
		}
	}
	if out := check(t, 1, "history", "8"); !strings.Contains(out, "run 8 is not in the history") {
		t.Fatal(out)
	}

	out = check(t, 0, "history", "--json", "6")
	var r jobRecord
	// A record from before v0.5 has no "run"; --json fills it in.
	if err := json.Unmarshal([]byte(out), &r); err != nil || r.ID != 6 || r.Run != 6 || r.PID != 41 || !r.Ended.Equal(end) || r.Started == nil || !r.Started.Equal(began) {
		t.Fatal(err, out)
	}
	if out := check(t, 0, "history", "--json"); strings.Count(out, "\n") != 2 {
		t.Fatal(out)
	}
	for _, bad := range [][]string{{"0"}, {"x"}, {"1", "2"}, {"-n", "-1"}} {
		check(t, 2, append([]string{"history"}, bad...)...)
	}
	if _, err := os.Stat(filepath.Join(home, "pool.sock")); err == nil {
		t.Fatal("history must not start a pool")
	}

	private(t) // another pool's home: its own, empty, history
	if out := check(t, 0, "history"); !strings.Contains(out, "no runs recorded") {
		t.Fatal(out)
	}
	t.Setenv("RIPSAW_HOME", filepath.Join(home, "missing"))
	if out := check(t, 0, "history"); !strings.Contains(out, "no runs recorded") {
		t.Fatal(out)
	}
}

// History says afterwards what a run waited for, and whether it ran alone
// and at what weight. Status shows a wait only while it lasts.
func TestHistoryWaits(t *testing.T) {
	startPool(t, 2)
	first := background(t, new(bytes.Buffer), new(bytes.Buffer), "run", "-l", "app:one", "--max-label", "1", "--weight", "3", "--", "sleep", "3")
	until(t, func(v snapshot) bool { return len(v.Jobs) == 1 && v.Jobs[0].Running == 1 })
	check(t, 0, "run", "-l", "app:one", "--", "true")
	first.Wait()
	check(t, 0, "run", "--solo", "-l", "app:alone", "--", "true")
	records := make(map[int]jobRecord)
	for _, r := range jobsOn(t, 3) {
		records[r.ID] = r
	}
	if r := records[1]; r.Weight != 3 || r.Solo || len(r.WaitsMS) != 0 {
		t.Fatalf("%+v", r)
	}
	// Held for about 3 s, read once a second.
	if ms := records[2].WaitsMS["job limit"]; ms < 1000 || ms > 10000 || len(records[2].WaitsMS) != 1 {
		t.Fatal(records[2].WaitsMS)
	}
	if out := check(t, 0, "history", "2"); !strings.Contains(out, "waited for  job limit ") {
		t.Fatal(out)
	}
	if out := check(t, 0, "history", "3"); !records[3].Solo || !strings.Contains(out, "solo") {
		t.Fatal(out)
	}
	if got := waitsText(map[string]int64{"cpu": 4000, "memory turn": 130000}); got != "memory turn 2m10s, cpu 4s" {
		t.Fatal(got)
	}
	if got := waitReason("after job 12"); got != "after another run" {
		t.Fatal(got)
	}
}
