package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func detachForTest(t *testing.T, args ...string) string {
	t.Helper()
	c := command(append([]string{"run", "--detach"}, args...)...)
	body, err := c.Output()
	if err != nil {
		t.Fatalf("submit %v: %v", args, err)
	}
	dir := strings.TrimSpace(string(body))
	st, err := os.Stat(dir)
	if err != nil || !st.IsDir() || st.Mode().Perm() != 0700 || filepath.Dir(dir) != os.Getenv("RIPSAW_HOME") {
		t.Fatalf("expected a private result directory, got %q %v", dir, err)
	}
	return dir
}

func expectResult(t *testing.T, dir string, code int) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); {
		b, err := os.ReadFile(filepath.Join(dir, "result.json"))
		if os.IsNotExist(err) {
			time.Sleep(10 * time.Millisecond)
			continue
		}
		var v struct{ Code *int }
		if err != nil || json.Unmarshal(b, &v) != nil || v.Code == nil || *v.Code != code {
			t.Fatalf("invalid completion: %q %v, want %d", b, err, code)
		}
		return
	}
	t.Fatalf("no completion in %s", dir)
}

func TestDetachedSurvivesSubmitter(t *testing.T) {
	startPool(t, 1)
	t.Setenv("WORKER_VALUE", "env ok")
	dir := detachForTest(t, "-l", "test:detached", "-t", "15s", "--", "sh", "-ec", `
		while [ ! -e "$RIPSAW_HOME/release" ]; do [ -d "$RIPSAW_HOME" ] || exit 1; sleep .03; done
		if read x; then exit 8; fi
		echo "$WORKER_VALUE $RIPSAW_INDEX $RIPSAW_TRY"
		echo error >&2
		exit 7`)
	check(t, 1, "stop")
	if !strings.Contains(check(t, 0, "status", "--json"), dir) {
		t.Fatal("detached directory missing from status")
	}
	if err := os.WriteFile(filepath.Join(os.Getenv("RIPSAW_HOME"), "release"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	expectResult(t, dir, 7)
	for name, want := range map[string]string{"stdout": "env ok 1 1\n", "stderr": "error\n"} {
		p := filepath.Join(dir, name)
		st, err := os.Stat(p)
		data, readErr := os.ReadFile(p)
		if err != nil || readErr != nil || st.Mode().Perm() != 0600 || string(data) != want {
			t.Fatalf("%s: %q, %v, %v", name, data, err, readErr)
		}
	}
	until(t, func(v snapshot) bool { return len(v.Jobs) == 0 && v.Balance == 1 })
}

func TestDetachedQueuedCancelAndRetry(t *testing.T) {
	startPool(t, 2)
	first := detachForTest(t, "--solo", "--why", "measure latency", "--", "sleep", "12")
	second := detachForTest(t, "--", "false")
	v := until(t, func(v snapshot) bool { return len(v.Jobs) == 2 && v.Jobs[1].Waiting == 1 })
	if v.Starts == nil || *v.Starts != 1 || len(v.Tasks) != 1 || v.Jobs[0].SubmittedMS <= 0 ||
		v.Jobs[0].SubmittedMS > v.Tasks[0].StartedMS || v.Jobs[1].SubmittedMS <= 0 ||
		v.NowMS < v.Jobs[1].SubmittedMS || v.NowMS < v.Tasks[0].StartedMS {
		t.Fatalf("invalid queue snapshot: %+v", v)
	}
	if !strings.Contains(check(t, 0, "status"), "measure latency") {
		t.Fatal("solo reason missing")
	}
	check(t, 0, "cancel", strconv.Itoa(v.Jobs[1].ID))
	expectResult(t, second, 130)
	check(t, 0, "cancel", strconv.Itoa(v.Jobs[0].ID))
	expectResult(t, first, 130)
	retry := detachForTest(t, "-n", "3", "-r", "1", "--", "sh", "-c", `test "$RIPSAW_TRY" = 2`)
	expectResult(t, retry, 0)
	expired := detachForTest(t, "-t", "100ms", "--", "sleep", "10")
	expectResult(t, expired, 124)
	data, err := os.ReadFile(filepath.Join(expired, "result.json"))
	var result struct{ Error string }
	if err != nil || json.Unmarshal(data, &result) != nil || result.Error != "timeout" {
		t.Fatalf("timeout result: %q, %v", data, err)
	}
	v = until(t, func(v snapshot) bool { return len(v.Jobs) == 0 && v.Balance == 2 })
	// First solo attempt, six batch attempts, and one timeout. The
	// queued cancellation never launched.
	if v.Starts == nil || *v.Starts != 8 {
		t.Fatalf("expected eight starts, got %s", check(t, 0, "status", "--json"))
	}
}

func TestDetachedValidation(t *testing.T) {
	startPool(t, 2)
	check(t, 2, "run", "--detach", "--progress", "--", "true")
	check(t, 2, "run", "--why", "perf", "--", "true")
	check(t, 2, "run", "--solo", "--why", "two\nlines", "--", "true")
	t.Setenv("RIPSAW_ACTIVE", "1")
	check(t, 2, "run", "--detach", "--", "true")
}

func TestSoloReason(t *testing.T) {
	startPool(t, 1)
	out := check(t, 0, "run", "--solo", "--why", "compare timings", "--", "true")
	if !strings.Contains(out, "[compare timings] active") || !strings.Contains(out, "[compare timings] ended") {
		t.Fatal(out)
	}
}
