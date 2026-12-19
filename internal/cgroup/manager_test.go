package cgroup

import (
	"os"
	"path/filepath"
	"testing"
)

// On burst a task stuck in uninterruptible ZFS I/O outlived cgroup.kill.
// Its attempt group could not be removed. That must stay one attempt's
// problem: the group lingers until it empties, and its project is kept
// for it rather than failing the next release.
func TestLingeringAttemptGroup(t *testing.T) {
	work := t.TempDir()
	m := &Manager{Tree: Tree{dir: work}, projects: map[string]*project{}}
	p := &project{name: "emdb", dir: filepath.Join(work, "project-1"), live: 2}
	m.projects[p.name] = p
	stuck := &Attempt{dir: filepath.Join(p.dir, "attempt-1"), project: p}
	clean := &Attempt{dir: filepath.Join(p.dir, "attempt-2"), project: p}
	for _, a := range []*Attempt{stuck, clean} {
		if err := os.MkdirAll(a.dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	// A regular file stands in for the process that keeps a group busy.
	busy := filepath.Join(stuck.dir, "busy")
	if err := os.WriteFile(busy, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := m.Release(stuck); err == nil {
		t.Fatal("a busy group must report its failure")
	}
	if m.Lingering() != 1 || m.Sweep() != 1 {
		t.Fatal("busy group not kept for a sweep")
	}
	// The project's last attempt leaves cleanly. The lingering group keeps
	// the project directory, and that is not this attempt's failure.
	if err := m.Release(clean); err != nil {
		t.Fatal("clean attempt failed because of another group:", err)
	}
	if m.projects["emdb"] != p {
		t.Fatal("project dropped while a group lingers in it")
	}
	if err := os.Remove(busy); err != nil {
		t.Fatal(err)
	}
	if m.Sweep() != 0 {
		t.Fatal("empty group not removed")
	}
	if _, err := os.Stat(p.dir); !os.IsNotExist(err) || m.projects["emdb"] != nil {
		t.Fatal("idle project not removed after its last group", err)
	}
}

// A memory kill is the task's own limit only when its own group counted an
// oom. A kill from above is the pool's when the pool's local count rose.
func TestKilledForMemory(t *testing.T) {
	parent := t.TempDir()
	work := filepath.Join(parent, "ripsaw-work-1")
	p := &project{name: "emdb", dir: filepath.Join(work, "project-1"), live: 1}
	m := &Manager{Tree: Tree{dir: work}, memory: true, projects: map[string]*project{p.name: p}}
	a := &Attempt{dir: filepath.Join(p.dir, "attempt-1"), project: p, poolOOM: 2}
	if err := os.MkdirAll(a.dir, 0700); err != nil {
		t.Fatal(err)
	}
	put := func(dir, name, data string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if m.Killed(a) != NoKill {
		t.Fatal("no memory.events must report nothing")
	}
	for _, c := range []struct {
		events, pool string
		want         Kill
	}{
		{"max 0\noom 0\noom_kill 0\noom_group_kill 0\n", "oom 3\n", NoKill},
		{"max 9\noom 1\noom_kill 0\noom_group_kill 0\n", "oom 2\n", NoKill},
		{"max 9\noom 1\noom_kill 2\noom_group_kill 1\n", "oom 3\n", LimitKill},
		{"max 0\noom 0\noom_kill 2\noom_group_kill 1\n", "oom 3\n", PoolKill},
		{"max 0\noom 0\noom_kill 2\noom_group_kill 1\n", "oom 2\n", HostKill},
		{"max 0\noom 0\noom_kill 1\noom_group_kill 0\n", "", HostKill}, // pool count unreadable
	} {
		put(a.dir, "memory.events", c.events)
		os.Remove(filepath.Join(parent, "memory.events.local"))
		if c.pool != "" {
			put(parent, "memory.events.local", "low 0\nhigh 0\nmax 4\n"+c.pool+"oom_kill 5\n")
		}
		if got := m.Killed(a); got != c.want {
			t.Errorf("events %q, pool %q: got %d, want %d", c.events, c.pool, got, c.want)
		}
	}
	m.memory = false
	if m.Killed(a) != NoKill {
		t.Fatal("without the memory controller nothing is known")
	}
}

// set --project changes a project's weight while its attempts run, so the
// kernel shares CPU by the new weight at once.
func TestSetWeight(t *testing.T) {
	work := t.TempDir()
	m := &Manager{Tree: Tree{dir: work}, projects: map[string]*project{}}
	p := &project{name: "emdb", dir: work, live: 1}
	m.projects[p.name] = p
	if err := os.WriteFile(filepath.Join(work, "cpu.weight"), []byte("1"), 0600); err != nil { // a kernel file takes the whole write
		t.Fatal(err)
	}
	m.SetWeight("emdb", 2)
	m.SetWeight("absent", 3)
	if data, err := os.ReadFile(filepath.Join(work, "cpu.weight")); err != nil || string(data) != "2" {
		t.Fatal(string(data), err)
	}
}
