package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

// Run the actual client and server from the test binary. This also exercises
// both sides of the socket when these tests are built with the race detector.
func TestMain(m *testing.M) {
	// Model two tagged releases of this test binary across an actual exec.
	if len(os.Args) > 1 && os.Getenv("RIPSAW_TEST_HANDOFF") == "1" {
		if os.Args[1] == "serve" {
			releaseTag = "v0.0.0"
		}
		if os.Args[1] == "_resume" || os.Args[1] == "_handover" {
			releaseTag = "v0.0.1"
		}
		// Inject a failed health check or exec to test the rollback.
		switch os.Getenv("RIPSAW_TEST_HANDOVER_FAIL") {
		case "check":
			if os.Args[1] == "_handover-check" {
				fmt.Fprintln(os.Stderr, "injected check failure")
				os.Exit(1)
			}
		case "exec":
			execHandover = func(string, []string, []string) error { return errors.New("injected exec failure") }
		}
	}
	if (len(os.Args) == 1 && os.Getenv("RIPSAW_CLI_TEST") == "1") ||
		(len(os.Args) > 1 && (!strings.HasPrefix(os.Args[1], "-") || os.Args[1] == "--version")) {
		os.Exit(cli(os.Args[1:]))
	}
	os.Exit(m.Run())
}

func command(args ...string) *exec.Cmd {
	cmd := exec.Command(os.Args[0], args...)
	if len(args) == 0 {
		cmd.Env = append(os.Environ(), "RIPSAW_CLI_TEST=1")
	}
	return cmd
}

func private(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "ripsaw-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	t.Setenv("RIPSAW_HOME", dir)
	t.Setenv("RIPSAW_ACTIVE", "")
	t.Setenv("GORACE", "atexit_sleep_ms=0")
	return dir
}

func startPool(t *testing.T, n int, flags ...string) *exec.Cmd {
	t.Helper()
	private(t)
	// A pool cannot claim more CPUs than the host has; CI runners have 3 or 4.
	// Tests that need more concurrency use tasks that wait rather than spin.
	n = min(n, runtime.NumCPU(), runtime.GOMAXPROCS(0))
	// Admission must not depend on what else the test host is running.
	args := []string{"serve", "--sample", "50ms", "--host-idle=false", "--cpus", strconv.Itoa(n)}
	cmd := command(append(args, flags...)...)
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	testPool = cmd.Process
	t.Cleanup(func() {
		if cmd.ProcessState == nil {
			cmd.Process.Signal(os.Interrupt)
			// A stuck pool prints its goroutines and dies.
			stuck := time.AfterFunc(30*time.Second, func() { cmd.Process.Signal(syscall.SIGQUIT) })
			defer stuck.Stop()
			if err := cmd.Wait(); err != nil {
				t.Error(err)
			}
		}
	})
	until(t, func(v snapshot) bool { return v.Budget == n })
	return cmd
}

// testPool is the latest pool startPool started.
var testPool *os.Process

// poolStatus asks for status --json. A pool that does not answer in 20
// seconds hangs: it prints its goroutines, and the test fails.
func poolStatus(t *testing.T) ([]byte, error) {
	t.Helper()
	c := command("status", "--json")
	var out bytes.Buffer
	c.Stdout, c.Stderr = &out, &out
	if err := c.Start(); err != nil {
		return nil, err
	}
	var hung atomic.Bool
	limit := time.AfterFunc(20*time.Second, func() {
		hung.Store(true)
		if testPool != nil {
			testPool.Signal(syscall.SIGQUIT)
			time.Sleep(time.Second)
		}
		c.Process.Kill()
	})
	defer limit.Stop()
	err := c.Wait()
	if hung.Load() {
		t.Fatal("the pool did not answer status for 20 seconds, its goroutines are on stderr")
	}
	return out.Bytes(), err
}

func until(t *testing.T, condition func(snapshot) bool) snapshot {
	t.Helper()
	var last snapshot
	var msg string
	for stop := time.Now().Add(5 * time.Second); time.Now().Before(stop); {
		data, err := poolStatus(t)
		msg = string(data)
		// Optional fields omitted on recovery must not survive from a prior poll.
		last = snapshot{}
		// Without a pool, status --json prints "running": false.
		if err == nil && json.Unmarshal(data, &last) == nil && last.Running && condition(last) {
			return last
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("condition never reached, last status %s", msg)
	return last
}

func check(t *testing.T, code int, args ...string) string {
	t.Helper()
	c := command(args...)
	out, err := c.CombinedOutput()
	if c.ProcessState == nil || c.ProcessState.ExitCode() != code {
		t.Fatalf("%q: want exit %d, got %v: %s", args, code, err, out)
	}
	return string(out)
}

func TestForwardAndStop(t *testing.T) {
	p := startPool(t, 1)
	if v := until(t, func(v snapshot) bool { return v.Budget == 1 }); v.Starts == nil || *v.Starts != 0 {
		t.Fatal("expected zero starts before the first run")
	}
	t.Setenv("MY_VAR", "test value")
	c := command("run", "--", "sh", "-c", `read x; echo "$MY_VAR $x $RIPSAW_COUNT" >&2; pwd`)
	c.Dir = os.Getenv("RIPSAW_HOME")
	c.Stdin = strings.NewReader("in\n")
	var out, errout bytes.Buffer
	c.Stdout, c.Stderr = &out, &errout
	if err := c.Run(); err != nil {
		t.Fatal(err, errout.String())
	}
	dir, _ := filepath.EvalSymlinks(c.Dir)
	got, _ := filepath.EvalSymlinks(strings.TrimSpace(out.String()))
	if got != dir || errout.String() != "test value in 1\n" {
		t.Fatal(out.String(), errout.String())
	}
	check(t, 17, "run", "--", "sh", "-c", "exit 17")
	if msg := check(t, 124, "run", "-t", "60ms", "--", "sleep", "3"); msg != "ripsaw: timeout\n" {
		t.Fatal("timeout diagnostic:", msg)
	}
	if msg := check(t, 124, "run", "-t", "2s", "--", "sh", "-c", "exit 124"); msg != "" {
		t.Fatal("child exit 124 misdiagnosed:", msg)
	}
	check(t, 127, "run", "--", "no-such-test-command-ripsaw")
	check(t, 0, "stop")
	if err := p.Wait(); err != nil {
		t.Fatal(err)
	}
}

func TestBatch(t *testing.T) {
	startPool(t, 1)
	out := check(t, 0, "run", "-n", "4", "-r", "1", "--", "sh", "-c", `echo "$RIPSAW_INDEX.$RIPSAW_TRY"; test "$RIPSAW_INDEX.$RIPSAW_TRY" != "2.1"`)
	if out != "1.1\n2.1\n3.1\n4.1\n2.2\n" {
		t.Fatal(out)
	}
	check(t, 1, "run", "-n", "2", "--", "false")
	out = check(t, 0, "run", "-n", "2", "--progress", "--", "true")
	if !strings.Contains(out, "2/2 finished") {
		t.Fatal("no final progress:", out)
	}
}

func TestSleepersAndCancellation(t *testing.T) {
	startPool(t, 1)
	j := command("run", "-n", "2", "-l", "test:wait", "--", "sleep", "10")
	if err := j.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if j.ProcessState == nil {
			j.Process.Kill()
			j.Wait()
		}
	}()
	v := until(t, func(v snapshot) bool { return len(v.Tasks) == 2 && v.Balance >= 1 })
	check(t, 1, "stop")
	check(t, 0, "run", "--", "true")
	v = until(t, func(v snapshot) bool { return len(v.Tasks) == 2 && v.Jobs[0].Label == "test:wait" })
	if len(v.Jobs[0].Command) != 2 || v.Jobs[0].Command[1] != "10" {
		t.Fatal("command", v.Jobs[0].Command)
	}
	check(t, 1, "cancel", fmt.Sprint(v.Jobs[0].ID), "test:other")
	check(t, 0, "cancel", fmt.Sprint(v.Jobs[0].ID), "test:wait")
	if err := j.Wait(); err == nil || j.ProcessState.ExitCode() != 130 {
		t.Fatal(err)
	}
	until(t, func(v snapshot) bool { return len(v.Tasks) == 0 && len(v.Jobs) == 0 && v.Balance == 1 })
}

func TestClientDeath(t *testing.T) {
	startPool(t, 1)
	j := command("run", "--", "sleep", "30")
	if err := j.Start(); err != nil {
		t.Fatal(err)
	}
	until(t, func(v snapshot) bool { return len(v.Tasks) == 1 })
	j.Process.Kill()
	j.Wait()
	until(t, func(v snapshot) bool { return len(v.Jobs) == 0 && len(v.Tasks) == 0 && v.Balance == 1 })
}

// Hold a CPU phase open until the test has observed a blocked submission.
// A one-CPU container can deliver at most one CPU of measured service.
// The policy test covers exact negative balances independent of the host.
func TestFanOut(t *testing.T) {
	startPool(t, 1)
	runBursts(t, `
 busy() { while [ ! -f "$1" ]; do :; done; }
 for phase in 1 2; do
   busy "$1.$phase" &
   busy "$1.$phase" &
   wait
   read -r next || exit 1
 done`)
}

// The helper exits first. Its worker stays in the same session, but its CPU
// time can disappear from the family sum when another process reaps it.
func TestSessionOrphan(t *testing.T) {
	startPool(t, 1, "--cgroup=off")
	runBursts(t, `
 for phase in 1 2; do
   sh -c 'while [ ! -f "$1" ]; do :; done &' helper "$1.$phase"
   read -r next || exit 1
 done`)
}

func runBursts(t *testing.T, script string) {
	t.Helper()
	release := filepath.Join(os.Getenv("RIPSAW_HOME"), "release")
	root := command("run", "-l", "a:build", "-t", "30s", "--", "sh", "-c", script, "build", release)
	input, err := root.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	defer input.Close()
	if err := root.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if root.ProcessState == nil {
			root.Process.Kill()
			root.Wait()
		}
	}()
	checkBurst(t, release+".1")
	// Wake the same idle parent and require a fresh hold and recovery.
	if _, err := fmt.Fprintln(input, "again"); err != nil {
		t.Fatal(err)
	}
	checkBurst(t, release+".2")
	check(t, 0, "cancel", "1")
	if err := root.Wait(); err == nil || root.ProcessState.ExitCode() != 130 {
		t.Fatal(err)
	}
}

func checkBurst(t *testing.T, release string) {
	t.Helper()
	until(t, func(v snapshot) bool { return len(v.Tasks) == 1 && !v.Tasks[0].Pending && v.Tasks[0].CPU > .1 })
	queued := command("run", "-l", "b:probe", "--", "true")
	if err := queued.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if queued.ProcessState == nil {
			queued.Process.Kill()
			queued.Wait()
		}
	}()
	v := until(t, func(v snapshot) bool {
		return len(v.Tasks) == 1 && len(v.Jobs) == 2 && v.Jobs[1].Held == "cpu" && v.Jobs[1].Waiting == 1 && v.Balance < 1
	})
	t.Logf("balance during child burst %+.2f", v.Balance)
	when := time.Now()
	if err := os.WriteFile(release, nil, 0600); err != nil {
		t.Fatal(err)
	}
	// A status request would itself wake the event loop. Only a new CPU
	// reading should be needed to launch the queued command.
	guard := time.AfterFunc(5*time.Second, func() { queued.Process.Kill() })
	defer guard.Stop()
	if err := queued.Wait(); err != nil {
		t.Fatalf("probe failed to finish without polling status: %v", err)
	}
	t.Logf("probe finished after %s with parent alive", time.Since(when))
	until(t, func(v snapshot) bool {
		return len(v.Jobs) == 1 && v.Jobs[0].ID == 1 && len(v.Tasks) == 1 && v.Balance == 1
	})
}

// A batch with more work in its queue cannot occupy every spare place by
// submitting more sleepers. An independent caller can still use the CPU.
func TestAgentBehindSleepers(t *testing.T) {
	// The extra slot requires a known normal memory reading.
	startPressurePool(t, config{budget: 1, period: 50 * time.Millisecond}, 1)
	batch := command("run", "-l", "same:wait", "-n", "12", "--", "sleep", "20")
	if err := batch.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if batch.ProcessState == nil {
			batch.Process.Kill()
			batch.Wait()
		}
	}()
	v := until(t, func(v snapshot) bool { return len(v.Tasks) == 4 && v.Balance == 1 })
	probe := command("run", "-l", "same:check", "--", "true")
	if err := probe.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- probe.Wait() }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		probe.Process.Kill()
		<-done
		t.Fatal("a second agent waited behind an idle batch")
	}
	until(t, func(v snapshot) bool {
		return len(v.Tasks) == 4 && len(v.Jobs) == 1 && v.Jobs[0].Waiting == 8 && v.Balance == 1
	})
	check(t, 0, "cancel", strconv.Itoa(v.Jobs[0].ID))
	if err := batch.Wait(); err == nil || batch.ProcessState.ExitCode() != 130 {
		t.Fatal(err)
	}
}
