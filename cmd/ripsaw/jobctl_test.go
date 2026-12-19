package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/shreeve/ripsaw/internal/pool"
)

// Each task waits for its own release file.
const gated = `while [ ! -f "$RIPSAW_HOME/go.$RIPSAW_INDEX" ]; do [ -d "$RIPSAW_HOME" ] || exit 1; sleep .02; done`

func releaseTask(t *testing.T, index int) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(os.Getenv("RIPSAW_HOME"), "go."+strconv.Itoa(index)), nil, 0600); err != nil {
		t.Fatal(err)
	}
}

func readResult(t *testing.T, dir string) map[string]any {
	t.Helper()
	for stop := time.Now().Add(5 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		data, err := os.ReadFile(filepath.Join(dir, "result.json"))
		if err == nil {
			var v map[string]any
			if err := json.Unmarshal(data, &v); err != nil {
				t.Fatal(err)
			}
			return v
		}
		if time.Now().After(stop) {
			t.Fatal("no result.json")
		}
	}
}

func TestSetJobMax(t *testing.T) {
	startPool(t, 4)
	var stderr bytes.Buffer
	c := background(t, new(bytes.Buffer), &stderr, "run", "-l", "app:x", "-n", "6", "--max", "1", "--", "sh", "-c", gated)
	until(t, func(v snapshot) bool { return len(v.Tasks) == 1 && v.Jobs[0].Waiting == 5 })

	check(t, 0, "set", "--job", "1", "--max", "3")
	v := until(t, func(v snapshot) bool { return len(v.Tasks) == 3 })
	if v.Jobs[0].Max != 3 {
		t.Fatal("status should show the new max", v.Jobs[0].Max)
	}
	// Lowering never stops a task. A freed place stays empty while the
	// live count is at or above the new limit.
	check(t, 0, "set", "--job", "1", "--max", "1")
	releaseTask(t, 1)
	v = until(t, func(v snapshot) bool { return v.Jobs[0].Done == 1 })
	time.Sleep(200 * time.Millisecond)
	v = until(t, func(v snapshot) bool { return true })
	if len(v.Tasks) != 2 || v.Jobs[0].Held != "job limit" || v.Jobs[0].Max != 1 {
		t.Fatalf("lowered max: %d live, held %q", len(v.Tasks), v.Jobs[0].Held)
	}
	check(t, 0, "set", "--job", "1", "--max", "none")
	until(t, func(v snapshot) bool { return len(v.Tasks) == 5 && v.Jobs[0].Max == 0 })

	check(t, 0, "set", "--label", "app:x", "--max-label", "2")
	if v := until(t, func(v snapshot) bool { return true }); v.Jobs[0].MaxLabel != 2 {
		t.Fatal("label limit", v.Jobs[0].MaxLabel)
	}
	if out := check(t, 1, "set", "--job", "99", "--max", "1"); !strings.Contains(out, "unknown or finished job 99") {
		t.Fatal(out)
	}
	for _, bad := range [][]string{{"--job", "1"}, {"--job", "1", "--max", "2", "--cpus", "2"}, {"--max", "none"}, {"--max-label", "2"}, {"--job", "1", "--max", "-1"}} {
		check(t, 2, append([]string{"set"}, bad...)...)
	}
	for i := 2; i <= 6; i++ {
		releaseTask(t, i)
	}
	if err := c.Wait(); err != nil {
		t.Fatal(err, stderr.String())
	}
	for _, n := range []string{"3", "1", "none"} {
		if !strings.Contains(stderr.String(), "job 1 --max is now "+n) {
			t.Fatal(stderr.String())
		}
	}
	if out := check(t, 1, "set", "--job", "1", "--max", "2"); !strings.Contains(out, "unknown or finished job 1") {
		t.Fatal(out)
	}

	// result.json carries the final value.
	for i := 1; i <= 6; i++ {
		os.Remove(filepath.Join(os.Getenv("RIPSAW_HOME"), "go."+strconv.Itoa(i)))
	}
	var out bytes.Buffer
	d := command("run", "--detach", "-l", "app:late", "-n", "3", "--max", "1", "--", "sh", "-c", gated)
	d.Stdout = &out
	if err := d.Run(); err != nil {
		t.Fatal(err)
	}
	v = until(t, func(v snapshot) bool { return len(v.Jobs) == 1 && len(v.Tasks) == 1 })
	check(t, 0, "set", "--job", strconv.Itoa(v.Jobs[0].ID), "--max", "2")
	for i := 1; i <= 3; i++ {
		releaseTask(t, i)
	}
	if r := readResult(t, strings.TrimSpace(out.String())); r["max"] != 2.0 || r["code"] != 0.0 {
		t.Fatal(r)
	}
}

// set --job --memory-need corrects a job's need in place. Agents once gave
// --memory-max 8G to tasks that used 0.5G: the cap counted as the need,
// hundreds of waiting tasks held memory they never used, and CPUs sat idle
// until the jobs were cancelled and resubmitted.
func TestSetJobMemoryNeed(t *testing.T) {
	startPool(t, 4)
	var stderr bytes.Buffer
	c := background(t, new(bytes.Buffer), &stderr, "run", "-l", "app:big", "-n", "3", "--memory-need", "4T", "--", "sh", "-c", gated)
	v := until(t, func(v snapshot) bool {
		return len(v.Tasks) == 1 && len(v.Jobs) == 1 && v.Jobs[0].Held == pool.MemoryNeed
	})
	id := strconv.Itoa(v.Jobs[0].ID)
	// Both changes in one call. The lowered need starts held work at once.
	check(t, 0, "set", "--job", id, "--memory-need", "64M", "--max", "2")
	until(t, func(v snapshot) bool {
		return len(v.Tasks) == 2 && v.Jobs[0].MemoryNeed == 64<<20 && v.Jobs[0].Max == 2
	})
	check(t, 0, "set", "--job", id, "--memory-need", "none")
	until(t, func(v snapshot) bool { return v.Jobs[0].MemoryNeed == 0 })

	if out := check(t, 1, "set", "--job", "99", "--memory-need", "1G"); !strings.Contains(out, "unknown or finished job 99") {
		t.Fatal(out)
	}
	for _, bad := range [][]string{{"--memory-need", "1G"}, {"--job", id, "--memory-need", "1025T"}, {"--job", id, "--memory-need", "-1"},
		{"--job", id, "--memory-need", "1G", "--cpus", "2"}, {"--label", "app:big", "--memory-need", "1G"}} {
		check(t, 2, append([]string{"set"}, bad...)...)
	}
	for i := 1; i <= 3; i++ {
		releaseTask(t, i)
	}
	if err := c.Wait(); err != nil {
		t.Fatal(err, stderr.String())
	}
	for _, notice := range []string{"job 1 --memory-need is now 64 MiB", "job 1 --max is now 2", "job 1 --memory-need is now none"} {
		if !strings.Contains(stderr.String(), notice) {
			t.Fatal(stderr.String())
		}
	}

	// result.json carries the final need.
	os.Remove(filepath.Join(os.Getenv("RIPSAW_HOME"), "go.1"))
	var out bytes.Buffer
	d := command("run", "--detach", "-l", "app:late", "--memory-need", "4T", "--", "sh", "-c", gated)
	d.Stdout = &out
	if err := d.Run(); err != nil {
		t.Fatal(err)
	}
	v = until(t, func(v snapshot) bool { return len(v.Jobs) == 1 && len(v.Tasks) == 1 })
	check(t, 0, "set", "--job", strconv.Itoa(v.Jobs[0].ID), "--memory-need", "32M")
	releaseTask(t, 1)
	if r := readResult(t, strings.TrimSpace(out.String())); r["memory_need_bytes"] != float64(32<<20) || r["code"] != 0.0 {
		t.Fatal(r)
	}
}

// A need above the job's --memory-max could never be used, so it is
// refused and the job keeps its need.
func TestSetJobMemoryNeedAboveCap(t *testing.T) {
	s := &server{pool: pool.New(4, 0, 100*time.Millisecond)}
	j := s.pool.Add(pool.Spec{Project: "app", Label: "app:x", Count: 2, MemoryCap: 1 << 30})
	set := func(need uint64) reply {
		c := &client{request: request{Op: "set-need", ID: j.ID, Changes: changes{JobNeed: &need}}, out: make(chan reply, 1)}
		s.setJob(c)
		return <-c.out
	}
	if r := set(2 << 30); r.Code != 2 || r.Error != "--memory-need cannot exceed job 1's --memory-max of 1.0 GiB" || j.Need() != 1<<30 {
		t.Fatal(r.Error, j.Need())
	}
}

// A set --label limit stays after the jobs it was set on finish, applies
// to later batches, can be set before any job exists, and ends with none.
// A cancelled job once took its limit along and the next batch of 56
// memory-heavy tasks started at once.
func TestSetLabelLimitPersists(t *testing.T) {
	startPool(t, 4)
	home := os.Getenv("RIPSAW_HOME")
	const label = "app:heavy"
	out := check(t, 0, "set", "--label", label, "--max-label", "1")
	if !strings.Contains(out, "--max-label for app:heavy is now 1; no outstanding job has this label, so it applies to later submissions") ||
		!strings.Contains(out, "Label limits  app:heavy 1") {
		t.Fatal(out)
	}
	if v := until(t, func(v snapshot) bool { return true }); v.LabelLimits[label] != 1 {
		t.Fatal(v.LabelLimits)
	}
	// Each batch: two tasks that wait for their own release files, with
	// no --max-label of their own. Detached, so result.json is written.
	batch := func(live int) map[string]any {
		t.Helper()
		for i := 1; i <= 2; i++ {
			os.Remove(filepath.Join(home, "go."+strconv.Itoa(i)))
		}
		var receipt bytes.Buffer
		d := command("run", "--detach", "-l", label, "-n", "2", "--", "sh", "-c", gated)
		d.Stdout = &receipt
		if err := d.Run(); err != nil {
			t.Fatal(err)
		}
		until(t, func(v snapshot) bool { return len(v.Jobs) == 1 && len(v.Tasks) == live })
		time.Sleep(200 * time.Millisecond)
		if v := until(t, func(v snapshot) bool { return true }); len(v.Tasks) != live || live == 1 && v.Jobs[0].Held != "label limit" {
			t.Fatalf("%d live, want %d: %+v", len(v.Tasks), live, v.Jobs)
		}
		releaseTask(t, 1)
		releaseTask(t, 2)
		return readResult(t, strings.TrimSpace(receipt.String()))
	}
	for range 2 {
		if r := batch(1); r["max_label"] != 1.0 {
			t.Fatal(r)
		}
		until(t, func(v snapshot) bool { return len(v.Jobs) == 0 && v.LabelLimits[label] == 1 })
	}
	// none ends it for later batches.
	check(t, 0, "set", "--label", label, "--max-label", "none")
	if out := check(t, 0, "status"); strings.Contains(out, "Label limits") {
		t.Fatal(out)
	}
	if r := batch(2); r["max_label"] != nil {
		t.Fatal(r)
	}
}

// Limits change while short tasks start and exit continuously. Every input
// still runs exactly once, and a change after the end is refused cleanly.
func TestSetJobMaxRace(t *testing.T) {
	startPool(t, 4)
	var stderr bytes.Buffer
	c := background(t, new(bytes.Buffer), &stderr, "run", "-l", "race:max", "-n", "150", "--max", "2", "--", "sh", "-c", `echo "$RIPSAW_INDEX" >> "$RIPSAW_HOME/ran"`)
	until(t, func(v snapshot) bool { return len(v.Jobs) == 1 })
	finished := false
	for i := 0; i < 30 && !finished; i++ {
		cmd := command("set", "--job", "1", "--max", []string{"1", "4", "none", "2"}[i%4])
		out, _ := cmd.CombinedOutput()
		switch code := cmd.ProcessState.ExitCode(); {
		case code == 1 && strings.Contains(string(out), "unknown or finished job 1"):
			finished = true
		case code != 0:
			t.Fatal(code, string(out))
		}
	}
	if err := c.Wait(); err != nil {
		t.Fatal(err, stderr.String())
	}
	data, _ := os.ReadFile(filepath.Join(os.Getenv("RIPSAW_HOME"), "ran"))
	seen := make(map[string]bool)
	for _, line := range strings.Fields(string(data)) {
		if seen[line] {
			t.Fatal("ran twice:", line)
		}
		seen[line] = true
	}
	if len(seen) != 150 {
		t.Fatal("ran", len(seen))
	}
}

func TestCancelWaiting(t *testing.T) {
	startPool(t, 4)
	var stderr bytes.Buffer
	c := background(t, new(bytes.Buffer), &stderr, "run", "--progress", "-l", "app:x", "-n", "8", "--max", "2", "--", "sh", "-c", gated)
	until(t, func(v snapshot) bool { return len(v.Tasks) == 2 })
	if out := check(t, 1, "cancel", "--waiting", "1", "app:other"); !strings.Contains(out, "job 1 is app:x, not app:other") {
		t.Fatal(out)
	}
	out := check(t, 0, "cancel", "--waiting", "1", "app:x")
	if !strings.Contains(out, "ripsaw: 6 waiting tasks of job 1 cancelled; 2 running continue") {
		t.Fatal(out)
	}
	v := until(t, func(v snapshot) bool { return true })
	if j := v.Jobs[0]; j.Waiting != 0 || j.Running != 2 || j.Cancelled != 6 || len(v.Tasks) != 2 {
		t.Fatalf("%+v", j)
	}
	if out := check(t, 0, "cancel", "--waiting", "1"); !strings.Contains(out, "0 waiting tasks of job 1 cancelled; 2 running continue") {
		t.Fatal(out)
	}
	releaseTask(t, 1)
	releaseTask(t, 2)
	if err := c.Wait(); c.ProcessState.ExitCode() != 130 {
		t.Fatal(err, stderr.String())
	}
	for _, want := range []string{"6 waiting tasks of job 1 cancelled; 2 running continue", "2/8 finished", "6 cancelled", "ripsaw: cancelled: 2 done, 0 failed, 6 cancelled"} {
		if !strings.Contains(stderr.String(), want) {
			t.Fatalf("missing %q in %q", want, stderr.String())
		}
	}
	for _, args := range [][]string{{"cancel", "--waiting", "1"}, {"cancel", "--waiting", "77"}} {
		if out := check(t, 1, args...); !strings.Contains(out, "unknown or finished job") {
			t.Fatal(out)
		}
	}
	check(t, 2, "cancel", "--waiting")
	check(t, 2, "cancel", "--waiting", "1", "a:b", "extra")

	// Detached, with a running failure: exit 1, counts in result.json.
	for i := 1; i <= 2; i++ {
		os.Remove(filepath.Join(os.Getenv("RIPSAW_HOME"), "go."+strconv.Itoa(i)))
	}
	var dirOut bytes.Buffer
	d := command("run", "--detach", "-l", "app:d", "-n", "5", "--max", "1", "--", "sh", "-c", gated+`; exit 3`)
	d.Stdout = &dirOut
	if err := d.Run(); err != nil {
		t.Fatal(err)
	}
	v = until(t, func(v snapshot) bool { return len(v.Tasks) == 1 })
	id := strconv.Itoa(v.Jobs[0].ID)
	check(t, 0, "cancel", "--waiting", id)
	releaseTask(t, 1)
	r := readResult(t, strings.TrimSpace(dirOut.String()))
	if r["code"] != 1.0 || r["cancelled"] != 4.0 || r["error"] != "cancelled: 0 done, 1 failed, 4 cancelled" {
		t.Fatal(r)
	}

	// A job with nothing running ends at once.
	var queued bytes.Buffer
	block := background(t, new(bytes.Buffer), new(bytes.Buffer), "run", "--solo", "-l", "hold:solo", "--", "sh", "-c", `while [ ! -f "$RIPSAW_HOME/end" ]; do [ -d "$RIPSAW_HOME" ] || exit 1; sleep .02; done`)
	until(t, func(v snapshot) bool { return len(v.Tasks) == 1 })
	q := background(t, new(bytes.Buffer), &queued, "run", "-l", "app:q", "-n", "3", "--", "true")
	v = until(t, func(v snapshot) bool { return len(v.Jobs) == 2 })
	check(t, 0, "cancel", "--waiting", strconv.Itoa(v.Jobs[1].ID))
	if err := q.Wait(); q.ProcessState.ExitCode() != 130 || !strings.Contains(queued.String(), "cancelled: 0 done, 0 failed, 3 cancelled") {
		t.Fatal(err, queued.String())
	}
	os.WriteFile(filepath.Join(os.Getenv("RIPSAW_HOME"), "end"), nil, 0600)
	block.Wait()
}

// Withdraw while short tasks start and exit continuously. No input starts
// after the reply, and every input is counted exactly once.
func TestCancelWaitingRace(t *testing.T) {
	startPool(t, 4)
	home := os.Getenv("RIPSAW_HOME")
	var stderr bytes.Buffer
	c := background(t, new(bytes.Buffer), &stderr, "run", "-l", "race:cancel", "-n", "400", "--", "sh", "-c", `echo "$RIPSAW_INDEX" >> "$RIPSAW_HOME/ran"`)
	until(t, func(v snapshot) bool { return len(v.Jobs) == 1 && v.Jobs[0].Done > 20 })
	cmd := command("cancel", "--waiting", "1")
	out, _ := cmd.CombinedOutput()
	c.Wait()
	data, _ := os.ReadFile(filepath.Join(home, "ran"))
	ran := len(strings.Fields(string(data)))
	t.Logf("cancel exit %d after %d of 400 ran", cmd.ProcessState.ExitCode(), ran)
	switch cmd.ProcessState.ExitCode() {
	case 0:
		var dropped, running int
		if _, err := fmt.Sscanf(string(out), "ripsaw: %d waiting tasks of job 1 cancelled; %d running continue", &dropped, &running); err != nil {
			t.Fatal(err, string(out))
		}
		if dropped+ran != 400 || c.ProcessState.ExitCode() != 130 ||
			!strings.Contains(stderr.String(), fmt.Sprintf("cancelled: %d done, 0 failed, %d cancelled", ran, dropped)) {
			t.Fatalf("dropped %d, ran %d, exit %d: %s", dropped, ran, c.ProcessState.ExitCode(), stderr.String())
		}
	case 1:
		if ran != 400 || c.ProcessState.ExitCode() != 0 {
			t.Fatal("finished before the cancel, yet", ran)
		}
	default:
		t.Fatal(string(out))
	}
}

// The watch feed counts dropped inputs as withdrawn while the job runs and
// as cancelled when it ends, and shows the job's current --max.
func TestWatchJobControl(t *testing.T) {
	startPool(t, 2)
	_, next := watchTestConn(t)
	next("hello")
	c := background(t, new(bytes.Buffer), new(bytes.Buffer), "run", "-l", "app:w", "-n", "4", "--max", "1", "--", "sh", "-c", gated)
	until(t, func(v snapshot) bool { return len(v.Tasks) == 1 })
	check(t, 0, "set", "--job", "1", "--max", "2")
	until(t, func(v snapshot) bool { return len(v.Tasks) == 2 })
	check(t, 0, "cancel", "--waiting", "1")
	for {
		o := next("overview")
		if len(o.Groups) == 1 && o.Groups[0].Progress != nil && o.Groups[0].Progress.Withdrawn == 2 {
			if o.Groups[0].Progress.Max != 2 {
				t.Fatal("watch max", o.Groups[0].Progress.Max)
			}
			break
		}
	}
	releaseTask(t, 1)
	releaseTask(t, 2)
	if j := next("job_finished").Job; j.Result != "cancelled" || j.Code != 130 || j.Done != 2 || j.Cancelled != 2 {
		t.Fatalf("%+v", j)
	}
	c.Wait()
}

// An idle pool with a standing label limit keeps running: exiting would
// drop the limit. Removing it lets the pool exit again.
func TestStandingLimitKeepsIdlePool(t *testing.T) {
	p := startPool(t, 1, "--idle=300ms")
	check(t, 0, "set", "--label", "app:heavy", "--max-label", "1")
	exited := make(chan error, 1)
	go func() { exited <- p.Wait() }()
	select {
	case err := <-exited:
		t.Fatal("idle pool exited with a standing limit:", err)
	case <-time.After(time.Second):
	}
	check(t, 0, "set", "--label", "app:heavy", "--max-label", "none")
	select {
	case err := <-exited:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("idle pool kept running after the limit was removed")
	}
}

// A job's own lower --max-label holds the whole label below the standing
// limit. Status names the limit in force: once it showed only the
// standing 2 while jobs waited hours behind a --max-label 1.
func TestLabelLimitLoweredByJob(t *testing.T) {
	startPool(t, 4)
	check(t, 0, "set", "--label", "app:disk", "--max-label", "2")
	c := background(t, new(bytes.Buffer), new(bytes.Buffer), "run", "-l", "app:disk", "--max-label", "1", "--", "sh", "-c", gated)
	v := until(t, func(v snapshot) bool { return len(v.Tasks) == 1 })
	if v.LabelLimits["app:disk"] != 2 || v.LabelLowered["app:disk"] != 1 {
		t.Fatal(v.LabelLimits, v.LabelLowered)
	}
	if out := check(t, 0, "status"); !strings.Contains(out, "Label limits  app:disk 1 (set 2, a job's --max-label is 1)") {
		t.Fatal(out)
	}
	releaseTask(t, 1)
	c.Wait()
	if out := check(t, 0, "status"); !strings.Contains(out, "Label limits  app:disk 2\n") {
		t.Fatal(out)
	}
}
