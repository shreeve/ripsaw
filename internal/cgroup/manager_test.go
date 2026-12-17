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
