package meter

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

// A worker that calls setsid leaves the task's session but not its tree.
// On dude (2026-12-21) a pairsync profile's sshd sessions and Rig's
// matrix programs (start_new_session) ran this way: their CPU was
// invisible while they ran, and lost when launchd reaped an orphan.
func TestDetachedDescendants(t *testing.T) {
	for _, role := range []string{"detach-wait", "detach-orphan"} {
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
				for _, k := range []string{"release", "helper-exit", "reap", "finish"} {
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
			settle := func() time.Duration {
				t.Helper()
				end := time.Now().Add(2 * time.Second)
				var v time.Duration
				for valid := 0; valid < 4; {
					time.Sleep(15 * time.Millisecond)
					if time.Now().After(end) {
						t.Fatalf("no stable reading: %s", v)
					}
					var ok bool
					if v, ok = read(); ok {
						valid++
					} else {
						valid = 0
					}
				}
				return v
			}
			initial := settle()
			if initial < 100*time.Millisecond {
				t.Fatalf("missed a running worker in its own session: %s", initial)
			}
			if role == "detach-orphan" {
				mark("helper-exit")
				wait("helper-gone")
				settle()
			}
			mark("release")
			wait("burned")
			burned := settle()
			if burned < initial+100*time.Millisecond {
				t.Fatalf("missed the worker's later work: %s, then %s", initial, burned)
			}
			if role == "detach-wait" {
				// The root's reaped-children counter now holds the worker's
				// lifetime: count it once.
				mark("finish")
				time.Sleep(50 * time.Millisecond)
				if v, ok := read(); ok && v > burned+100*time.Millisecond {
					t.Fatalf("zombie worker counted twice: %s, then %s", burned, v)
				}
				mark("reap")
				wait("reaped")
			} else {
				mark("finish")
				time.Sleep(100 * time.Millisecond)
			}
			final := settle()
			if final < burned || final > burned+100*time.Millisecond {
				t.Fatalf("after the worker exited: %s, then %s", burned, final)
			}
		})
	}
}

// A member outside the session that turns unreadable (a setsid child that
// runs a setuid program) counts as departed: its CPU so far stays, and the
// task keeps its readings instead of missing every sample until it exits.
func TestSessionUnreadableMember(t *testing.T) {
	live := os.Getpid() // alive, so only the unreadable mark can explain its absence
	self, err := Read([]int{live})
	if err != nil || self.sessions[live][live].start == 0 {
		t.Fatal(err)
	}
	reading := func(members map[int]usage, unreadable bool) Reading {
		r := Reading{CPU: make(map[int]time.Duration), sessions: make(map[int]family)}
		for _, pid := range []int{1, live} {
			if u, ok := members[pid]; ok {
				r.addCPU(1, pid, u)
			}
		}
		if unreadable {
			r.unreadable = map[int]bool{live: true}
		}
		return r
	}
	root := usage{start: 1, self: time.Second}
	child := usage{start: self.sessions[live][live].start, self: 3 * time.Second}
	var s Session
	if v, ok := s.Read(reading(map[int]usage{1: root, live: child}, false), 1); !ok || v != 4*time.Second {
		t.Fatal(v, ok)
	}
	var plain Session = s
	if _, ok := plain.Read(reading(map[int]usage{1: root}, false), 1); ok {
		t.Fatal("a live member vanished without a reason and the scan was accepted")
	}
	valid := 0
	var v time.Duration
	for range 3 {
		var ok bool
		if v, ok = s.Read(reading(map[int]usage{1: root}, true), 1); ok {
			valid++
		}
	}
	if valid < 2 || v != 4*time.Second {
		t.Fatalf("after the member turned unreadable: %s, %d valid of 3", v, valid)
	}
}
