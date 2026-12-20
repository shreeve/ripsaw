package main

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

func background(t *testing.T, stdout, stderr *bytes.Buffer, args ...string) *exec.Cmd {
	t.Helper()
	c := command(args...)
	c.Stdout, c.Stderr = stdout, stderr
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if c.ProcessState == nil {
			c.Process.Kill()
			c.Wait()
		}
	})
	return c
}

// A job submitted --after another is accepted at once, held in status, and
// released when every attempt of its prerequisite exits, even a failure.
// Connected, detached and batch submissions all wait.
func TestAfterCLI(t *testing.T) {
	startPool(t, 2)
	home := os.Getenv("RIPSAW_HOME")
	gate := `while [ ! -f "$RIPSAW_HOME/go" ]; do [ -d "$RIPSAW_HOME" ] || exit 1; sleep .02; done; `
	var buildErr, testOut, testErr bytes.Buffer
	build := background(t, new(bytes.Buffer), &buildErr, "run", "-l", "app:build", "-n", "2", "--", "sh", "-c", gate+`exit $((RIPSAW_INDEX - 1))`)
	until(t, func(v snapshot) bool { return len(v.Tasks) == 2 })
	test := background(t, &testOut, &testErr, "run", "-l", "app:test", "-n", "2", "--after", "1", "--", "sh", "-c", `test -f "$RIPSAW_HOME/go" && echo ran`)
	v := until(t, func(v snapshot) bool { return len(v.Jobs) == 2 && v.Jobs[1].Held == "after job 1" })
	if !slices.Equal(v.Jobs[1].After, []int{1}) || v.Jobs[1].Waiting != 2 {
		t.Fatalf("%+v", v.Jobs[1])
	}
	if out := check(t, 0, "status"); !strings.Contains(out, "after run 1") {
		t.Fatal(out)
	}

	var dirOut, detachErr bytes.Buffer
	detach := command("run", "--detach", "--after", "1", "--after", "2", "-l", "app:report", "--", "sh", "-c", `test -f "$RIPSAW_HOME/go" && echo late`)
	detach.Stdout, detach.Stderr = &dirOut, &detachErr
	if err := detach.Run(); err != nil {
		t.Fatal(err, detachErr.String())
	}
	if !strings.Contains(detachErr.String(), "run 3 held after runs 1, 2") {
		t.Fatal(detachErr.String())
	}
	if out := check(t, 2, "run", "--after", "99", "--", "true"); !strings.Contains(out, "unknown run 99") {
		t.Fatal(out)
	}
	if out := check(t, 2, "run", "--after", "0", "--", "true"); !strings.Contains(out, "positive run ID") {
		t.Fatal(out)
	}

	if err := os.WriteFile(filepath.Join(home, "go"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := build.Wait(); build.ProcessState.ExitCode() != 1 {
		t.Fatal(err, buildErr.String())
	}
	if err := test.Wait(); err != nil || testOut.String() != "ran\nran\n" {
		t.Fatal(err, testOut.String(), testErr.String())
	}
	if !strings.Contains(testErr.String(), "run 2 held after run 1 (app:build)") ||
		!strings.Contains(testErr.String(), "run 1 (app:build) failed (exit 1); run 2 released anyway") {
		t.Fatal(testErr.String())
	}

	result := filepath.Join(strings.TrimSpace(dirOut.String()), "result.json")
	var got struct {
		Code  int
		After []afterResult
	}
	for stop := time.Now().Add(5 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		data, err := os.ReadFile(result)
		if err == nil {
			if err := json.Unmarshal(data, &got); err != nil {
				t.Fatal(err)
			}
			break
		}
		if time.Now().After(stop) {
			t.Fatal("no detached result")
		}
	}
	want := []afterResult{{ID: 1, Label: "app:build", Outcome: "failed", Code: 1}, {ID: 2, Label: "app:test", Outcome: "succeeded"}}
	if got.Code != 0 || !slices.Equal(got.After, want) {
		t.Fatalf("%+v", got)
	}
	if out := check(t, 0, "run", "--after", "1", "--", "echo", "now"); !strings.Contains(out, "run 1 already failed; not waiting for it") || !strings.Contains(out, "now\n") {
		t.Fatal(out)
	}

	// A cancelled prerequisite releases its dependant too.
	var holdErr, nextOut, nextErr bytes.Buffer
	hold := background(t, new(bytes.Buffer), &holdErr, "run", "-l", "app:hold", "--", "sleep", "30")
	v = until(t, func(v snapshot) bool { return len(v.Tasks) == 1 })
	id := v.Tasks[0].Job
	next := background(t, &nextOut, &nextErr, "run", "--after", strconv.Itoa(id), "--", "echo", "next")
	until(t, func(v snapshot) bool { return len(v.Jobs) == 2 })
	check(t, 0, "cancel", strconv.Itoa(id))
	hold.Wait()
	if err := next.Wait(); err != nil || nextOut.String() != "next\n" || !strings.Contains(nextErr.String(), "cancelled; run") {
		t.Fatal(err, nextOut.String(), nextErr.String())
	}
	t.Setenv("RIPSAW_ACTIVE", "1")
	if out := check(t, 2, "run", "--after", "1", "--", "true"); !strings.Contains(out, "outermost") {
		t.Fatal(out)
	}
}

// A solo submitted behind running work says at once what it waits for and
// for how long at most. Status carries the same line.
func TestSoloSubmitWarning(t *testing.T) {
	startPool(t, 2)
	home := os.Getenv("RIPSAW_HOME")
	gate := `while [ ! -f "$RIPSAW_HOME/go" ]; do [ -d "$RIPSAW_HOME" ] || exit 1; sleep .02; done`
	limited := background(t, new(bytes.Buffer), new(bytes.Buffer), "run", "-l", "emdb:test", "-t", "10m", "--", "sh", "-c", gate)
	until(t, func(v snapshot) bool { return len(v.Tasks) == 1 })
	var soloErr bytes.Buffer
	solo := background(t, new(bytes.Buffer), &soloErr, "run", "--solo", "-l", "bench:timing", "--", "true")
	v := until(t, func(v snapshot) bool { return v.Solo != nil && v.Solo.State == "draining" })
	s := v.Solo
	if s.OldestLabel != "emdb:test" || s.OldestJob != 1 || s.OldestTimeoutMS != 600_000 || s.WaitUpToMS == nil ||
		*s.WaitUpToMS > 600_000 || *s.WaitUpToMS < 590_000 || s.NoLimit != 0 ||
		!strings.HasPrefix(s.Wait, "solo waits for 1 running task; oldest is emdb:test run 1, running ") ||
		!strings.HasSuffix(s.Wait, ", limit 10m (may wait up to 10m)") {
		t.Fatalf("%+v", s)
	}
	if err := os.WriteFile(filepath.Join(home, "go"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	for _, c := range []*exec.Cmd{limited, solo} {
		if err := c.Wait(); err != nil {
			t.Fatal(err)
		}
	}
	// Read the client's stderr only after it exits.
	lines := strings.Split(soloErr.String(), "\n")
	if !strings.HasPrefix(lines[0], "ripsaw: note: solo waits for 1 running task; oldest is emdb:test run 1") ||
		!strings.Contains(lines[1], "draining") || strings.Count(soloErr.String(), "solo waits for") != 1 {
		t.Fatal(soloErr.String())
	}

	// One running task without a limit leaves no bound.
	os.Remove(filepath.Join(home, "go"))
	background(t, new(bytes.Buffer), new(bytes.Buffer), "run", "-l", "a:limit", "-t", "1h", "--", "sh", "-c", gate)
	until(t, func(v snapshot) bool { return len(v.Tasks) == 1 })
	background(t, new(bytes.Buffer), new(bytes.Buffer), "run", "-l", "b:open", "--", "sh", "-c", gate)
	until(t, func(v snapshot) bool { return len(v.Tasks) == 2 })
	var dirOut, detachErr bytes.Buffer
	detach := command("run", "--detach", "--solo", "-l", "bench:late", "--", "true")
	detach.Stdout, detach.Stderr = &dirOut, &detachErr
	if err := detach.Run(); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(detachErr.String(), "solo waits for 2 running tasks; oldest is a:limit run 3, running ") ||
		!strings.Contains(detachErr.String(), ", limit 60m (no bound: b:open run 4 has no time limit)") {
		t.Fatal(detachErr.String())
	}
	v = until(t, func(v snapshot) bool { return v.Solo != nil && v.Solo.State == "draining" })
	if v.Solo.WaitUpToMS != nil || v.Solo.NoLimit != 1 || v.Solo.NoLimitJob != 4 {
		t.Fatalf("%+v", v.Solo)
	}
	if err := os.WriteFile(filepath.Join(home, "go"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	until(t, func(v snapshot) bool { return len(v.Jobs) == 0 })
}

func TestDrainText(t *testing.T) {
	for d, want := range map[time.Duration]string{0: "0s", 59 * time.Second: "59s", 116 * time.Minute: "1h56m",
		2 * time.Hour: "2h", 90*time.Second + 1: "2m", 61 * time.Second: "2m"} {
		if got := upTo(d); got != want {
			t.Errorf("upTo(%v) = %s, want %s", d, got, want)
		}
	}
	if minutes(150*time.Minute) != "150m" || minutes(34*time.Minute+50*time.Second) != "34m" || minutes(5*time.Second) != "5s" {
		t.Fatal("minutes")
	}
}
