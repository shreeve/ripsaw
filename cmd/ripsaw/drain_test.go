package main

import (
	"bufio"
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A connected job and an accepted batch must both finish on the old
// generation. A late detached caller must get exactly one new receipt.
func TestDrainHandoff(t *testing.T) {
	t.Setenv("RIPSAW_TEST_HANDOFF", "1")
	srv := startPool(t, 1, "--max", "1", "--disk", "off")
	path, err := endpoint()
	if err != nil {
		t.Fatal(err)
	}
	first := command("run", "--", "sh", "-c", "read x && echo $x")
	in, err := first.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	var output bytes.Buffer
	first.Stdout = &output
	if err = first.Start(); err != nil {
		t.Fatal(err)
	}
	until(t, func(s snapshot) bool { return len(s.Tasks) == 1 })
	queued := command("run", "-n", "2", "--", "true")
	if err = queued.Start(); err != nil {
		t.Fatal(err)
	}
	until(t, func(s snapshot) bool { return len(s.Jobs) == 2 })
	if !requestUpgrade(t).Pending {
		t.Fatal("expected pending")
	}
	done := make(chan error, 1)
	go func() { done <- drainUpdate(path, "v0.0.1", buildVersion(), 10*time.Second) }()
	until(t, func(s snapshot) bool { return s.Draining })
	if !strings.Contains(check(t, 0, "version"), "draining") {
		t.Fatal("invisible drain")
	}
	marker := filepath.Join(filepath.Dir(path), "late")
	late := command("run", "--detach", "--", "sh", "-ec", `echo "$RIPSAW_JOB" >> "$1"`, "sh", marker)
	notices, err := late.StderrPipe()
	if err != nil {
		t.Fatal(err)
	}
	var receipt bytes.Buffer
	late.Stdout = &receipt
	if err = late.Start(); err != nil {
		t.Fatal(err)
	}
	line, err := bufio.NewReader(notices).ReadString('\n')
	if err != nil || !strings.Contains(line, "before submitting") {
		t.Fatal(line, err)
	}
	if v := until(t, func(s snapshot) bool { return s.Draining }); len(v.Jobs) != 2 || *v.Starts != 1 {
		t.Fatal(v)
	}
	if _, err = in.Write([]byte("finished\n")); err != nil {
		t.Fatal(err)
	}
	if err = first.Wait(); err != nil || output.String() != "finished\n" {
		t.Fatal(output.String(), err)
	}
	if err = queued.Wait(); err != nil {
		t.Fatal(err)
	}
	if err = <-done; err != nil {
		t.Fatal(err)
	}
	if err = late.Wait(); err != nil {
		t.Fatal(err)
	}
	v := until(t, func(s snapshot) bool { return len(s.Jobs) == 0 && s.PoolRelease == "v0.0.1" })
	if v.PID != srv.Process.Pid || v.Draining || *v.Starts != 4 {
		t.Fatal(v)
	}
	if raw, err := os.ReadFile(marker); err != nil || string(raw) != "3\n" {
		t.Fatal(string(raw), err)
	}
	if !strings.HasPrefix(receipt.String(), filepath.Dir(path)+"/job-") {
		t.Fatal(receipt.String())
	}
}

func TestDrainTimeout(t *testing.T) {
	t.Setenv("RIPSAW_TEST_HANDOFF", "1")
	startPool(t, 2, "--disk", "off")
	path, err := endpoint()
	if err != nil {
		t.Fatal(err)
	}
	first := command("run", "--", "sh", "-c", "read x")
	in, err := first.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	if err = first.Start(); err != nil {
		t.Fatal(err)
	}
	until(t, func(s snapshot) bool { return len(s.Tasks) == 1 })
	if !requestUpgrade(t).Pending {
		t.Fatal("expected pending")
	}
	err = drainUpdate(path, "v0.0.1", buildVersion(), 100*time.Millisecond)
	if err == nil || !strings.Contains(err.Error(), "timed out") || activeDrain(path) {
		t.Fatal(err)
	}
	check(t, 0, "run", "--", "true")
	until(t, func(s snapshot) bool { return !s.Draining && s.PendingRelease == "v0.0.1" && len(s.Tasks) == 1 })
	if _, err = in.Write([]byte("done\n")); err != nil {
		t.Fatal(err)
	}
	if err = first.Wait(); err != nil {
		t.Fatal(err)
	}
	until(t, func(s snapshot) bool { return s.PoolRelease == "v0.0.1" })
}
