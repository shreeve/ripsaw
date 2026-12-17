package main

import (
	"bufio"
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

// A busy pool hands over at once. A connected job keeps its stdin, stdout
// and exit status across the new image, an accepted batch finishes there,
// and a later detached caller gets exactly one receipt.
func TestHandoverKeepsConnectedJob(t *testing.T) {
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
	before := until(t, func(s snapshot) bool { return len(s.Tasks) == 1 })
	queued := command("run", "-n", "2", "--", "true")
	if err = queued.Start(); err != nil {
		t.Fatal(err)
	}
	until(t, func(s snapshot) bool { return len(s.Jobs) == 2 })
	if !requestUpgrade(t).Reload {
		t.Fatal("a busy pool must hand over at once")
	}
	v := until(t, func(s snapshot) bool { return s.PoolRelease == "v0.0.1" })
	if v.PID != srv.Process.Pid || len(v.Jobs) != 2 || len(v.Tasks) != 1 || v.Tasks[0].PID != before.Tasks[0].PID ||
		v.PendingRelease != "" || *v.Starts != 1 {
		t.Fatalf("handover lost work: %+v", v)
	}
	marker := filepath.Join(filepath.Dir(path), "late")
	late := command("run", "--detach", "--", "sh", "-ec", `echo "$RIPSAW_JOB" >> "$1"`, "sh", marker)
	var receipt bytes.Buffer
	late.Stdout = &receipt
	if err = late.Start(); err != nil {
		t.Fatal(err)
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
	if err = late.Wait(); err != nil {
		t.Fatal(err)
	}
	v = until(t, func(s snapshot) bool { return len(s.Jobs) == 0 && *s.Starts == 4 })
	if v.PID != srv.Process.Pid {
		t.Fatal(v)
	}
	if raw, err := os.ReadFile(marker); err != nil || string(raw) != "3\n" {
		t.Fatal(string(raw), err)
	}
	if !strings.HasPrefix(receipt.String(), filepath.Dir(path)+"/job-") {
		t.Fatal(receipt.String())
	}
}

// Pools before v0.2.2 still switch only when idle. update --drain holds
// new top-level runs at the client while one of those pools empties.
func TestDrainGateForOlderPools(t *testing.T) {
	startPool(t, 1, "--disk", "off")
	path, err := endpoint()
	if err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(path+".drain", os.O_RDWR|os.O_CREATE, 0600)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		t.Fatal(err)
	}
	if !activeDrain(path) {
		t.Fatal("drain lock not visible")
	}
	held := command("run", "--", "true")
	notices, err := held.StderrPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err = held.Start(); err != nil {
		t.Fatal(err)
	}
	line, err := bufio.NewReader(notices).ReadString('\n')
	if err != nil || !strings.Contains(line, "before submitting") {
		t.Fatal(line, err)
	}
	if v := until(t, func(s snapshot) bool { return true }); len(v.Jobs) != 0 {
		t.Fatal("submitted during a drain", v.Jobs)
	}
	syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
	if err = held.Wait(); err != nil {
		t.Fatal(err)
	}
}
