//go:build darwin || linux

package meter

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"syscall"
	"testing"
	"time"
)

// One dedicated session, one root, and one CPU-bound descendant. Commands
// synchronize through markers, so the ordering does not depend on machine load.
func memberProcess(dir, role string) *exec.Cmd {
	exe, err := os.Executable()
	if err != nil {
		panic(err)
	}
	cmd := exec.Command(exe, "-test.run=^TestMeterMemberHelper$")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "RIPSAW_TEST_MEMBER="+role, "GORACE=atexit_sleep_ms=0")
	cmd.Stderr = os.Stderr
	return cmd
}

func untilFile(t *testing.T, name string) {
	t.Helper()
	end := time.Now().Add(10 * time.Second)
	for {
		if _, err := os.Stat(name); err == nil {
			return
		}
		if time.Now().After(end) {
			t.Fatalf("timeout waiting for %s", name)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func touchFile(t *testing.T, name string) {
	t.Helper()
	if err := os.WriteFile(name, []byte(strconv.Itoa(os.Getpid())), 0600); err != nil {
		t.Fatal(err)
	}
}

func TestMeterMemberHelper(t *testing.T) {
	role := os.Getenv("RIPSAW_TEST_MEMBER")
	if role == "" {
		return
	}
	child := memberProcess(".", "worker")
	switch role {
	case "orphan":
		if err := memberProcess(".", "helper").Run(); err != nil {
			t.Fatal(err)
		}
		touchFile(t, "root-ready")
		untilFile(t, "finish")
	case "helper":
		if err := child.Start(); err != nil {
			t.Fatal(err)
		}
		// Deliberately exit first. The worker continues in the same session.
	case "wait":
		if err := child.Start(); err != nil {
			t.Fatal(err)
		}
		touchFile(t, "root-ready")
		untilFile(t, "reap")
		if err := child.Wait(); err != nil {
			t.Fatal(err)
		}
		touchFile(t, "reaped")
		untilFile(t, "finish")
	case "exec":
		// Collect a worker, then become another program in the same process,
		// as a shell's exec or a tool that compiles and then runs does.
		if err := child.Start(); err != nil {
			t.Fatal(err)
		}
		touchFile(t, "root-ready")
		if err := child.Wait(); err != nil {
			t.Fatal(err)
		}
		touchFile(t, "reaped")
		untilFile(t, "exec")
		next := memberProcess(".", "exec-next")
		if err := syscall.Exec(next.Path, next.Args, next.Environ()); err != nil {
			t.Fatal(err)
		}
	case "exec-next":
		touchFile(t, "exec-done")
		untilFile(t, "burn")
		var r syscall.Rusage
		if err := syscall.Getrusage(syscall.RUSAGE_SELF, &r); err != nil {
			t.Fatal(err)
		}
		spin(t, time.Duration(r.Utime.Nano()+r.Stime.Nano())+200*time.Millisecond)
		touchFile(t, "burned")
		untilFile(t, "finish")
	case "detach-wait":
		// The worker starts its own session; the root waits for it.
		spinner := memberProcess(".", "spinner")
		spinner.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
		if err := spinner.Start(); err != nil {
			t.Fatal(err)
		}
		touchFile(t, "root-ready")
		untilFile(t, "reap")
		if err := spinner.Wait(); err != nil {
			t.Fatal(err)
		}
		touchFile(t, "reaped")
		untilFile(t, "finish")
	case "detach-orphan":
		helper := memberProcess(".", "detach-helper")
		if err := helper.Start(); err != nil {
			t.Fatal(err)
		}
		touchFile(t, "root-ready")
		if err := helper.Wait(); err != nil {
			t.Fatal(err)
		}
		touchFile(t, "helper-gone")
		untilFile(t, "finish")
	case "detach-helper":
		// Start a worker in its own session, then exit: launchd or init
		// adopts a worker that is in neither the task's session nor its tree.
		spinner := memberProcess(".", "spinner")
		spinner.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
		if err := spinner.Start(); err != nil {
			t.Fatal(err)
		}
		untilFile(t, "helper-exit")
	case "spinner":
		spin(t, 150*time.Millisecond)
		touchFile(t, "ready")
		untilFile(t, "release")
		spin(t, 300*time.Millisecond)
		touchFile(t, "burned")
		untilFile(t, "finish")
	case "worker":
		for {
			var r syscall.Rusage
			if err := syscall.Getrusage(syscall.RUSAGE_SELF, &r); err != nil {
				t.Fatal(err)
			}
			if r.Utime.Nano()+r.Stime.Nano() > int64(150*time.Millisecond) {
				break
			}
			for i := 0; i < 10000; i++ {
			}
		}
		touchFile(t, "ready")
		untilFile(t, "release")
		touchFile(t, "leaving")
	default:
		t.Fatalf("unknown helper %q", role)
	}
	os.Exit(0)
}

// spin uses CPU until the process has used total.
func spin(t *testing.T, total time.Duration) {
	for {
		var r syscall.Rusage
		if err := syscall.Getrusage(syscall.RUSAGE_SELF, &r); err != nil {
			t.Fatal(err)
		}
		if r.Utime.Nano()+r.Stime.Nano() > int64(total) {
			return
		}
		for i := 0; i < 10000; i++ {
		}
	}
}

// A process that collected children and then calls exec keeps its PID and
// start time, but macOS clears the time it inherited. Reading must go on, and
// keep the children's time.
func TestLiveSessionExec(t *testing.T) {
	d := t.TempDir()
	mark := func(name string) { touchFile(t, filepath.Join(d, name)) }
	wait := func(name string) { untilFile(t, filepath.Join(d, name)) }
	cmd := memberProcess(d, "exec")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		for _, k := range []string{"release", "exec", "burn", "finish"} {
			mark(k)
		}
		if err := cmd.Wait(); err != nil {
			t.Error(err)
		}
	}()
	root := cmd.Process.Pid
	var s Session
	// The pool replaces a task's rate with an estimate on the third miss.
	read := func(when string) time.Duration {
		t.Helper()
		for range 3 {
			r, err := Read([]int{root})
			if err != nil {
				t.Fatal(err)
			}
			if v, ok := s.Read(r, root); ok {
				return v
			}
			time.Sleep(15 * time.Millisecond)
		}
		t.Fatalf("no reading %s", when)
		return 0
	}
	wait("ready")
	mark("release")
	wait("reaped")
	before := read("before exec")
	if before < 100*time.Millisecond {
		t.Fatalf("missed the worker: %s", before)
	}
	mark("exec")
	wait("exec-done")
	after := read("after exec")
	if after < before {
		t.Fatalf("exec lost time: %s, then %s", before, after)
	}
	mark("burn")
	wait("burned")
	if grown := read("after more work") - after; grown < 150*time.Millisecond || grown > 2*time.Second {
		t.Fatalf("counted %s for 200ms of work after exec", grown)
	}
}

func TestLiveSessionCounters(t *testing.T) {
	for _, role := range []string{"wait", "orphan"} {
		t.Run(role, func(t *testing.T) {
			d := t.TempDir()
			mark := func(name string) { touchFile(t, filepath.Join(d, name)) }
			wait := func(name string) { untilFile(t, filepath.Join(d, name)) }
			cmd := memberProcess(d, role)
			cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			defer func() {
				for _, k := range []string{"release", "reap", "finish"} {
					mark(k)
				}
				if err := cmd.Wait(); err != nil {
					t.Error(err)
				}
			}()
			wait("root-ready")
			wait("ready")
			root := cmd.Process.Pid
			var s Session
			read := func() (time.Duration, bool) {
				t.Helper()
				r, err := Read([]int{root})
				if err != nil {
					t.Fatal(err)
				}
				return s.Read(r, root)
			}
			initial, ok := read()
			if !ok || initial < 100*time.Millisecond {
				t.Fatalf("missed CPU-bound member: %s", initial)
			}
			mark("release")
			wait("leaving")
			if role == "wait" {
				// Delay wait until several scans have had a chance to see a zombie.
				for i := 0; i < 5; i++ {
					time.Sleep(15 * time.Millisecond)
					if v, ok := read(); !ok || v < initial || s.Rebases != 0 {
						t.Fatalf("lost child before wait: before=%s now=%s adjustments=%d", initial, v, s.Rebases)
					}
				}
				mark("reap")
				wait("reaped")
			}
			end := time.Now().Add(2 * time.Second)
			var current time.Duration
			for valid := 0; valid < 4; {
				time.Sleep(15 * time.Millisecond)
				if time.Now().After(end) {
					t.Fatalf("counter failed to recover: before=%s now=%s adjustments=%d", initial, current, s.Rebases)
				}
				// The first drop is a miss. An init process that leaves a
				// zombie visible may preserve its CPU without a drop.
				current, ok = read()
				if ok {
					valid++
				} else {
					valid = 0
				}
			}
			if s.Rebases > 1 || role == "wait" && s.Rebases != 0 {
				t.Fatalf("unexpected adjustments after %s: %d", role, s.Rebases)
			}
			if current < initial || current > initial+100*time.Millisecond {
				t.Fatalf("implausible total: before=%s after=%s", initial, current)
			}
		})
	}
}
