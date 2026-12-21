package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// run --ok-exit counts expected nonzero exits as success: Trig's negative
// cases exit 134 or 2 by design, and 1,175 of them on burst showed as
// failures in status, the app, history and watchers, and never taught
// learned memory. The client still exits with a single task's own code.
func TestOkExit(t *testing.T) {
	startPool(t, 2)
	dir := os.Getenv("RIPSAW_HOME")

	// One task: success to the pool, its own code to the caller.
	check(t, 134, "run", "-j", "trig:neg", "--ok-exit", "2,134", "--", "sh", "-c", "exit 134")
	r := recorded(t, 1)
	if r.Outcome != "succeeded" || r.Code != 134 || r.Done != 1 || r.Failed != 0 || r.OkExits[134] != 1 {
		t.Fatalf("single task: %+v", r)
	}
	if out := check(t, 0, "history", "1"); !strings.Contains(out, "succeeded, exit 134") || !strings.Contains(out, "1 done (1 exited 134), 0 failed") {
		t.Fatal(out)
	}
	// Without the flag the same exit is a failure.
	check(t, 134, "run", "-j", "trig:neg", "--", "sh", "-c", "exit 134")
	if r := recorded(t, 2); r.Outcome != "failed" || r.Failed != 1 {
		t.Fatalf("no flag: %+v", r)
	}

	// A batch: ok codes are success, other codes still fail it.
	check(t, 0, "run", "-n", "3", "--ok-exit", "2", "--", "sh", "-c", `exit $((RIPSAW_INDEX == 3 ? 0 : 2))`)
	if r := recorded(t, 3); r.Outcome != "succeeded" || r.Code != 0 || r.Done != 3 || r.OkExits[2] != 2 {
		t.Fatalf("batch: %+v", r)
	}
	check(t, 1, "run", "-n", "3", "--ok-exit", "2", "--", "sh", "-c", `exit $((RIPSAW_INDEX == 3 ? 5 : 2))`)
	if r := recorded(t, 4); r.Outcome != "failed" || r.Done != 2 || r.Failed != 1 {
		t.Fatalf("batch with a failure: %+v", r)
	}

	// -r does not retry an ok code.
	tries := filepath.Join(dir, "tries")
	check(t, 2, "run", "-r", "3", "--ok-exit", "2", "--", "sh", "-c", `echo x >> "$RIPSAW_HOME/tries"; exit 2`)
	if data, _ := os.ReadFile(tries); string(data) != "x\n" {
		t.Fatalf("retried an ok code: %q", data)
	}

	// The pool's own codes stay failures: a timeout is not made ok.
	check(t, 124, "run", "-t", "200ms", "--ok-exit", "124", "--", "sleep", "10")
	if r := recorded(t, 6); r.Outcome != "failed" || r.Failed != 1 || len(r.OkExits) != 0 {
		t.Fatalf("timeout: %+v", r)
	}

	// Learned memory takes ok exits as clean samples: five teach the job.
	check(t, 0, "run", "-j", "trig:mem", "-n", "5", "--memory-need", "1G", "--ok-exit", "3", "--", "sh", "-c", "exit 3")
	recorded(t, 7)
	c := background(t, new(bytes.Buffer), new(bytes.Buffer), "run", "-j", "trig:mem", "--memory-need", "1G", "--", "sh", "-c", gated)
	v := until(t, func(v snapshot) bool { return len(v.Jobs) == 1 && v.Jobs[0].MemoryNeedSource != "" })
	if v.Jobs[0].MemoryNeedSource != "learned" || v.Jobs[0].MemorySamples != 5 {
		t.Fatalf("learned from ok exits: %+v", v.Jobs[0])
	}
	releaseTask(t, 1)
	c.Wait()

	for _, bad := range []string{"256", "-1", "x", "1,,2"} {
		if out := check(t, 2, "run", "--ok-exit", bad, "--", "true"); !strings.Contains(out, "exit codes from 0 to 255") {
			t.Fatal(out)
		}
	}
	check(t, 0, "run", "--ok-exit", "0", "--", "true")

	// A slice of one task, such as a fan-out chunk, is part of a batch:
	// only ok codes, so it exits 0, as the same slice of two does.
	check(t, 0, "run", "-n", "1", "--index-base", "1", "--count-total", "2", "--ok-exit", "2", "--", "sh", "-c", "exit 2")
	if r := recorded(t, 10); r.Outcome != "succeeded" || r.Code != 0 || r.OkExits[2] != 1 {
		t.Fatalf("one-task slice: %+v", r)
	}
	// So is a batch that set --last cuts to one task.
	gate := filepath.Join(dir, "ok.go")
	var stderr bytes.Buffer
	c = background(t, new(bytes.Buffer), &stderr, "run", "-n", "5", "--max", "1", "--ok-exit", "3", "--", "sh", "-c",
		`while [ ! -f "$RIPSAW_HOME/ok.go" ]; do sleep .02; done; exit 3`)
	until(t, func(v snapshot) bool { return len(v.Tasks) == 1 })
	check(t, 0, "set", "--run", "11", "--last", "1")
	if err := os.WriteFile(gate, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := c.Wait(); err != nil {
		t.Fatal("a batch cut to one task with an ok code exits 0:", err, stderr.String())
	}
	if r := recorded(t, 11); r.Outcome != "succeeded" || r.Code != 0 || r.OkExits[3] != 1 || r.HandedOff != 4 {
		t.Fatalf("batch cut to one: %+v", r)
	}
}
