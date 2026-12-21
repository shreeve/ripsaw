package meter

import (
	"reflect"
	"testing"
)

// Root 100 runs sh (101), which starts python (102). Python starts a
// program in a new session (103, as start_new_session does), and that
// program starts a worker (104). Root 200 is another task.
func TestLineageFollowsTree(t *testing.T) {
	table := []proc{
		{pid: 104, ppid: 103, pgid: 103, start: 14},
		{pid: 103, ppid: 102, pgid: 103, start: 13},
		{pid: 102, ppid: 101, pgid: 100, start: 12},
		{pid: 101, ppid: 100, pgid: 100, start: 11},
		{pid: 100, ppid: 50, pgid: 100, start: 10},
		{pid: 201, ppid: 200, pgid: 200, start: 21},
		{pid: 200, ppid: 50, pgid: 200, start: 20},
		{pid: 300, ppid: 1, pgid: 300, start: 30},
		{pid: 50, ppid: 1, pgid: 50, start: 5},
	}
	sessions := map[int]int{104: 103, 103: 103, 102: 100, 101: 100, 100: 100, 201: 200, 200: 200, 300: 300, 50: 50}
	var asked []int
	session := func(pid int) int { asked = append(asked, pid); return sessions[pid] }
	var l lineage
	got := l.assign(table, []int{100, 200}, session)
	want := []member{{100, 100}, {200, 200}, {100, 101}, {100, 102}, {100, 103}, {100, 104}, {200, 201}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("members %v, want %v", got, want)
	}
	// Only processes outside every task's tree need their session, and
	// only if they started after a task did: 50 is older than both.
	if !reflect.DeepEqual(asked, []int{300}) {
		t.Fatalf("asked for sessions of %v", asked)
	}
}

// The program's parent exits and launchd adopts it. It is in neither the
// task's tree nor its session, but it was a member: it stays one.
func TestLineageKeepsAdoptedMembers(t *testing.T) {
	session := func(pid int) int { return pid }
	var l lineage
	root := proc{pid: 100, ppid: 50, pgid: 100, start: 10}
	helper := proc{pid: 101, ppid: 100, pgid: 100, start: 11}
	worker := proc{pid: 102, ppid: 101, pgid: 102, start: 12}
	child := proc{pid: 103, ppid: 102, pgid: 102, start: 13}
	l.assign([]proc{root, helper, worker}, []int{100}, session)

	worker.ppid = 1
	got := l.assign([]proc{root, worker, child}, []int{100}, session)
	if want := []member{{100, 100}, {100, 102}, {100, 103}}; !reflect.DeepEqual(got, want) {
		t.Fatalf("after adoption: %v, want %v", got, want)
	}

	// A reused PID is someone else's process.
	reused := proc{pid: 102, ppid: 1, pgid: 102, start: 99}
	if got := l.assign([]proc{root, reused}, []int{100}, session); len(got) != 1 {
		t.Fatalf("reused PID inherited membership: %v", got)
	}
	// And the memory goes with the process.
	if got := l.assign([]proc{root, worker}, []int{100}, session); len(got) != 1 {
		t.Fatalf("exited member came back: %v", got)
	}
}

// A new root with an old root's PID does not inherit its orphans.
func TestLineageRootReuse(t *testing.T) {
	session := func(pid int) int { return pid }
	var l lineage
	root := proc{pid: 100, ppid: 50, pgid: 100, start: 10}
	worker := proc{pid: 102, ppid: 100, pgid: 102, start: 12}
	l.assign([]proc{root, worker}, []int{100}, session)
	worker.ppid = 1
	root.start = 40
	if got := l.assign([]proc{root, worker}, []int{100}, session); len(got) != 1 {
		t.Fatalf("new root took the old root's orphan: %v", got)
	}
}

// An orphan that stayed in the task's session or process group is found
// as before, with its own tree.
func TestLineageSessionMembers(t *testing.T) {
	table := []proc{
		{pid: 100, ppid: 50, pgid: 100, start: 10},
		{pid: 101, ppid: 1, pgid: 100, start: 11}, // same group
		{pid: 102, ppid: 1, pgid: 102, start: 12}, // own group, same session
		{pid: 103, ppid: 102, pgid: 103, start: 13},
	}
	sessions := map[int]int{100: 100, 101: 100, 102: 100, 103: 103}
	var l lineage
	got := l.assign(table, []int{100}, func(pid int) int { return sessions[pid] })
	want := []member{{100, 100}, {100, 101}, {100, 102}, {100, 103}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("members %v, want %v", got, want)
	}
}

// A root that already exited finds no session members, and costs no
// getsid calls for the rest of the host.
func TestLineageMissingRoot(t *testing.T) {
	table := []proc{
		{pid: 100, ppid: 50, pgid: 100, start: 10},
		{pid: 300, ppid: 1, pgid: 300, start: 30},
		{pid: 50, ppid: 1, pgid: 50, start: 5},
	}
	var asked []int
	session := func(pid int) int { asked = append(asked, pid); return pid }
	var l lineage
	l.assign(table, []int{100, 999}, session)
	if !reflect.DeepEqual(asked, []int{300}) {
		t.Fatalf("asked for sessions of %v", asked)
	}
	asked = nil
	if got := l.assign(table, []int{999}, session); len(got) != 1 || len(asked) != 0 {
		t.Fatalf("members %v, asked %v", got, asked)
	}
}
