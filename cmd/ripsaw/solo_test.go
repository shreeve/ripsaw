package main

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/shreeve/ripsaw/internal/pool"
)

func TestSoloCLI(t *testing.T) {
	startPool(t, 1)
	out := check(t, 0, "run", "--solo", "-l", "bench:timing", "--", "echo", "result")
	if !strings.Contains(out, "SOLO job 1 (bench:timing) active") || !strings.Contains(out, "result\n") || !strings.Contains(out, "SOLO job 1 (bench:timing) ended") {
		t.Fatal(out)
	}
	check(t, 124, "run", "--solo", "-t", "70ms", "--", "sleep", "10")
	check(t, 13, "run", "--solo", "--", "sh", "-c", "exit 13")
	if out := check(t, 0, "run", "--", "echo", "after"); out != "after\n" {
		t.Fatal("solo output leaked into a later job", out)
	}
	t.Setenv("RIPSAW_ACTIVE", "1")
	if out := check(t, 2, "run", "--solo", "--", "true"); !strings.Contains(out, "outermost") {
		t.Fatal("nested solo must give a clear error", out)
	}
}

func TestSoloNotifiesWaitingClients(t *testing.T) {
	startPool(t, 1)
	start := func(stderr *bytes.Buffer, args ...string) *exec.Cmd {
		t.Helper()
		c := command(append([]string{"run"}, args...)...)
		c.Stderr = stderr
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
	var firstErr, soloErr, laterErr bytes.Buffer
	first := start(&firstErr, "-l", "app:work", "-n", "2", "--max", "1", "--", "sh", "-c", `if [ "$RIPSAW_INDEX" = 1 ]; then while [ ! -f "$RIPSAW_HOME/release" ]; do [ -d "$RIPSAW_HOME" ] || exit 1; sleep 0.1; done; fi`)
	until(t, func(v snapshot) bool { return len(v.Tasks) == 1 && v.Jobs[0].Waiting == 1 })
	solo := start(&soloErr, "--solo", "-l", "bench:timing", "--", "sleep", "15")
	until(t, func(v snapshot) bool { return len(v.Jobs) == 2 && v.Jobs[1].Held == "draining other tasks" })
	later := start(&laterErr, "-l", "test:check", "--", "true")
	until(t, func(v snapshot) bool { return len(v.Jobs) == 3 && v.Jobs[2].Held == "solo job 2" })
	checkState := func(state string) {
		t.Helper()
		var got struct {
			Solo struct {
				ID           int
				Label, State string
			}
			Jobs []struct{ Solo bool }
		}
		data := check(t, 0, "status", "--json")
		if err := json.Unmarshal([]byte(data), &got); err != nil || got.Solo.ID != 2 || got.Solo.Label != "bench:timing" || got.Solo.State != state || len(got.Jobs) != 3 || !got.Jobs[1].Solo {
			t.Fatal(err, data)
		}
		if out := check(t, 0, "status"); !strings.Contains(out, "SOLO job 2 (bench:timing) "+state) {
			t.Fatal(out)
		}
	}
	checkState("draining")
	if err := os.WriteFile(os.Getenv("RIPSAW_HOME")+"/release", nil, 0600); err != nil {
		t.Fatal(err)
	}
	v := until(t, func(v snapshot) bool {
		return len(v.Tasks) == 1 && v.Tasks[0].Job == 2 && v.Balance == 1 && len(v.Jobs) == 3 && v.Jobs[0].Held == "solo job 2"
	})
	checkState("active")
	check(t, 0, "cancel", strconv.Itoa(v.Jobs[1].ID))
	if err := solo.Wait(); err == nil || solo.ProcessState.ExitCode() != 130 {
		t.Fatal(err, soloErr.String())
	}
	for _, c := range []*exec.Cmd{first, later} {
		if err := c.Wait(); err != nil {
			t.Fatal(err)
		}
	}
	for _, b := range []*bytes.Buffer{&firstErr, &soloErr, &laterErr} {
		for _, state := range []string{"draining", "active", "ended"} {
			if strings.Count(b.String(), "SOLO job 2 (bench:timing) "+state) != 1 {
				t.Fatalf("missing or duplicate %s notice: %q", state, b.String())
			}
		}
	}
}

func TestSoloClientDeath(t *testing.T) {
	startPool(t, 1)
	c := command("run", "--solo", "--", "sleep", "30")
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if c.ProcessState == nil {
			c.Process.Kill()
			c.Wait()
		}
	}()
	until(t, func(v snapshot) bool { return len(v.Tasks) == 1 })
	c.Process.Kill()
	c.Wait()
	until(t, func(v snapshot) bool { return len(v.Tasks) == 0 && len(v.Jobs) == 0 })
	d := time.Now()
	check(t, 0, "run", "--", "true")
	if time.Since(d) > 3*time.Second {
		t.Fatal("stuck after a solo caller disconnected")
	}
}

// A client predating --solo treats a reply without progress as the end of
// its run. It must never see an intermediate notice as a successful exit.
func TestSoloLegacyClient(t *testing.T) {
	s := &server{pool: pool.New(2, 0, 100*time.Millisecond), jobs: make(map[*pool.Job]*batch)}
	legacy := &client{request: request{Op: "run", Spec: pool.Spec{Project: "old", Count: 1}}, out: make(chan reply, 8)}
	bench := &client{request: request{Op: "run", Spec: pool.Spec{Project: "bench", Count: 1, Solo: true}}, out: make(chan reply, 8)}
	s.request(legacy)
	s.request(bench)
	if len(legacy.out) != 0 {
		t.Fatal("old client would exit before its command ran")
	}
	s.cancel(s.pool.Solo(), "test")
	if len(legacy.out) != 0 {
		t.Fatal("old client would treat solo release as job completion")
	}
}
