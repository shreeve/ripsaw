package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The next solo is submitted before both ordinary jobs. Release the
// first without a status request or sample to prompt a refill.
func TestSoloTurnWithoutPolling(t *testing.T) {
	startPressurePool(t, config{budget: 1, period: time.Minute}, 1)
	check(t, 0, "set", "--solo-gap", "0") // one start per waiting job; TestSoloInterlude covers the gap
	dir := os.Getenv("RIPSAW_HOME")
	launch := func(solo bool, name, script string, stderr *bytes.Buffer) *exec.Cmd {
		args := []string{"run", "-l", "wave:" + name}
		if solo {
			args = append(args, "--solo", "--why", name)
		}
		c := command(append(args, "--", "sh", "-eu", "-c", script)...)
		c.Dir = dir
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
	wait := func(file string) {
		t.Helper()
		stop := time.Now().Add(5 * time.Second)
		for time.Now().Before(stop) {
			if _, err := os.Stat(filepath.Join(dir, file)); err == nil {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatal("never observed", file)
	}
	release := func(file string) {
		if err := os.WriteFile(filepath.Join(dir, file), nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	first := launch(true, "first", `touch inside; while [ ! -f end ]; do sleep .02; done; rm inside`, new(bytes.Buffer))
	wait("inside")
	var notices bytes.Buffer
	next := launch(true, "second", `test -f done.a && test -f done.b || exit 3; touch second`, &notices)
	until(t, func(v snapshot) bool { return len(v.Jobs) == 2 })
	clients := []*exec.Cmd{first, next}
	for _, name := range []string{"a", "b"} {
		clients = append(clients, launch(false, name, `test ! -e inside; test ! -e second; touch ready.$RIPSAW_JOB; while [ ! -e go ]; do sleep .02; done; touch done.`+name, new(bytes.Buffer)))
	}
	until(t, func(v snapshot) bool { return len(v.Jobs) == 4 && len(v.Tasks) == 1 })
	release("end")
	// Either waiting task can be next, regardless of arrival order.
	limit := time.Now().Add(5 * time.Second)
	for {
		matches, _ := filepath.Glob(filepath.Join(dir, "ready.*"))
		if len(matches) == 1 {
			break
		}
		if time.Now().After(limit) {
			t.Fatal("no ordinary start between solos")
		}
		time.Sleep(10 * time.Millisecond)
	}
	v := until(t, func(v snapshot) bool { return len(v.Tasks) == 1 && v.Solo != nil && v.Solo.State == "waiting" })
	if v.Solo.Turns != 1 || v.Jobs[0].Held != "waiting for ordinary jobs" || v.Balance != 0 {
		t.Fatalf("unexpected handoff: %+v %+v", v.Solo, v.Jobs)
	}
	release("go")
	wait("second")
	for _, c := range clients {
		if err := c.Wait(); err != nil {
			t.Fatal(err)
		}
	}
	for _, stage := range []string{"waiting", "draining", "active", "ended"} {
		if n := strings.Count(notices.String(), "[second] "+stage); n != 1 {
			t.Errorf("%s count %d, got %q", stage, n, notices.String())
		}
	}
}
