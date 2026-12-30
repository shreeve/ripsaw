package meter

import (
	"testing"
	"time"
)

type sessionStep struct {
	now     family
	want    time.Duration
	rebases uint64
}

// A live grandchild can be read first, then reaped before we collect
// its parent's counters. The mixed scan includes its lifetime CPU twice.
func TestSessionNestedWait(t *testing.T) {
	const work = 12 * time.Second
	root := usage{start: 1}
	parent := usage{start: 2}
	worker := usage{start: 3, self: work}
	var s Session
	exited := false
	read := func(members ...usage) (time.Duration, bool) {
		r := Reading{CPU: make(map[int]time.Duration), sessions: make(map[int]family)}
		for _, u := range members {
			r.addCPU(1, int(u.start), u)
		}
		return s.read(1, r.sessions[1], r.CPU[1], func(pid int, start uint64) bool {
			return pid == 3 && start == worker.start && exited
		})
	}
	if v, ok := read(root, worker, parent); !ok || v != work {
		t.Fatal(v, ok)
	}
	exited = true
	parent.children = work + time.Millisecond
	if v, ok := read(root, worker, parent); ok {
		t.Fatalf("accepted mixed scan: %s of CPU growth over 100ms", v-work)
	}
	for range 3 {
		if v, ok := read(root, parent); !ok || v != parent.children || s.Rebases != 0 {
			t.Fatalf("failed to recover: total %s valid %v rebases %d", v, ok, s.Rebases)
		}
	}
	if got := s.Final(parent.children); got != parent.children {
		t.Fatal(got)
	}
}

func TestSessionNestedWaitWithLiveSibling(t *testing.T) {
	// New CPU from an unseen child belongs in the total. A live sibling
	// sampled before the parent does not imply that work was duplicated.
	var s Session
	var checks int
	gone := func(pid int, start uint64) bool {
		checks++
		if pid != 3 || start != 3 {
			t.Fatalf("unnecessary recheck for PID %d", pid)
		}
		return false
	}
	root := usage{start: 1}
	parent := usage{start: 2, children: time.Second}
	sibling := usage{start: 3, self: time.Second}
	for i, order := range [][]usage{
		{root, parent, sibling},
		{root, sibling, parent},
		{root, sibling, {start: 2, children: 2 * time.Second}},
	} {
		r := Reading{CPU: make(map[int]time.Duration), sessions: make(map[int]family)}
		for _, u := range order {
			r.addCPU(1, int(u.start), u)
		}
		v, ok := s.read(1, r.sessions[1], r.CPU[1], gone)
		if !ok || v != r.CPU[1] || checks != []int{0, 0, 1}[i] {
			t.Fatalf("step %d total %s valid %v rechecks %d", i, v, ok, checks)
		}
	}
}

func TestSessionFinal(t *testing.T) {
	var s Session
	s.reconcile(120, 120) // root 20, worker 100
	s.reconcile(20, 0)    // the worker disappeared
	if got := s.Final(135); got != 135 {
		t.Fatalf("double charged a pending transfer: %d", got)
	}
	if got := s.Final(20); got != 120 {
		t.Fatalf("forgot observed work during confirmation: %d", got)
	}
	s.reconcile(20, 0)
	if got := s.Final(75); got != 175 {
		t.Fatalf("lost work after the last scan: %d", got)
	}
}

func TestSessionCPU(t *testing.T) {
	// Units are arbitrary. Reaped CPU appears under the process that
	// waited. The root is always PID 1. Process start times identify reuse.
	u := func(start uint64, self, children time.Duration) usage {
		return usage{start: start, self: self, children: children}
	}
	const miss = -1
	for _, tc := range []struct {
		name  string
		steps []sessionStep
	}{
		{"reap between reads", []sessionStep{
			{family{1: u(1, 5, 0), 2: u(2, 100, 0)}, 105, 0},
			{family{1: u(1, 6, 0)}, miss, 0},
			{family{1: u(1, 6, 102)}, 108, 0},
			{family{1: u(1, 7, 102)}, 109, 0},
		}},
		{"orphan then new phase", []sessionStep{
			{family{1: u(1, 5, 0), 2: u(2, 100, 0)}, 105, 0},
			{family{1: u(1, 6, 0)}, miss, 0},
			{family{1: u(1, 6, 0)}, 106, 1},
			{family{1: u(1, 6, 0), 3: u(3, 18, 0)}, 124, 1},
			{family{1: u(1, 6, 20)}, 126, 1},
		}},
		{"busy siblings and consecutive exits", []sessionStep{
			{family{1: u(1, 0, 0), 2: u(2, 100, 0), 3: u(3, 100, 0), 4: u(4, 100, 0)}, 300, 0},
			{family{1: u(1, 0, 0), 3: u(3, 120, 0), 4: u(4, 120, 0)}, miss, 0},
			{family{1: u(1, 0, 0), 4: u(4, 140, 0)}, 360, 1},
			{family{1: u(1, 0, 0), 4: u(4, 160, 0)}, 380, 2},
			{family{1: u(1, 0, 161)}, 381, 2},
		}},
		{"simultaneous exit and delayed reap", []sessionStep{
			{family{1: u(1, 0, 0), 2: u(2, 100, 0), 3: u(3, 80, 0)}, 180, 0},
			{family{1: u(1, 0, 0)}, miss, 0},
			{family{1: u(1, 0, 80)}, 180, 1},
			{family{1: u(1, 1, 90)}, 191, 1},
		}},
		{"growth hides disappearance", []sessionStep{
			{family{1: u(1, 0, 0), 2: u(2, 10, 0)}, 10, 0},
			{family{1: u(1, 20, 0)}, miss, 0},
			{family{1: u(1, 40, 0)}, 50, 1},
		}},
		{"reused child PID", []sessionStep{
			{family{1: u(1, 0, 0), 2: u(2, 50, 0)}, 50, 0},
			{family{1: u(1, 0, 0), 2: u(7, 4, 0)}, miss, 0},
			{family{1: u(1, 0, 0), 2: u(7, 19, 0)}, 69, 1},
		}},
		{"interrupted confirmation", []sessionStep{
			{family{1: u(1, 5, 0), 2: u(2, 100, 0)}, 105, 0},
			{family{1: u(1, 6, 0)}, miss, 0},
			{nil, miss, 0},
			{family{1: u(1, 7, 0)}, miss, 0},
			{family{1: u(1, 8, 0)}, 108, 1},
		}},
		{"missing process still alive", []sessionStep{
			{family{1: u(1, 10, 20), 9: u(9, 30, 0)}, 60, 0},
			{family{1: u(1, 10, 20)}, miss, 0},
			{family{1: u(1, 14, 20)}, miss, 0},
			{family{1: u(1, 15, 20), 9: u(9, 35, 0)}, 70, 0},
		}},
		{"exec drops inherited time", []sessionStep{
			{family{1: u(1, 5, 0), 2: u(2, 10, 100)}, 115, 0},
			{family{1: u(1, 5, 0), 2: u(2, 20, 0)}, miss, 0},
			{family{1: u(1, 5, 0), 2: u(2, 30, 0)}, 135, 1},
			{family{1: u(1, 5, 0), 2: u(2, 40, 0)}, 145, 1},
			{family{1: u(1, 5, 0), 2: u(2, 40, 7)}, 152, 1},
		}},
		{"root exec drops inherited time", []sessionStep{
			{family{1: u(1, 5, 100)}, 105, 0},
			{family{1: u(1, 9, 0)}, miss, 0},
			{family{1: u(1, 12, 0)}, 112, 1},
		}},
		{"invalid reads", []sessionStep{
			{family{1: u(1, 20, 10), 2: u(2, 5, 0)}, 35, 0},
			{family{1: u(8, 40, 0)}, miss, 0},
			{family{2: u(2, 50, 5)}, miss, 0},
			{family{1: u(1, 5, 10)}, miss, 0},
			{family{1: u(1, 19, 10)}, miss, 0},
			{family{1: u(1, 22, 10), 3: {}}, miss, 0},
			{family{1: u(1, 25, 15)}, 40, 0},
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var s Session
			gone := func(pid int, _ uint64) bool { return pid != 9 }
			for i, step := range tc.steps {
				var sum time.Duration
				for _, p := range step.now {
					sum += p.self + p.children
				}
				total, ok := s.read(1, step.now, sum, gone)
				if ok != (step.want != miss) || ok && total != step.want || s.Rebases != step.rebases {
					t.Fatalf("step %d got %v valid=%t rebases=%d, want %v rebases=%d", i, total, ok, s.Rebases, step.want, step.rebases)
				}
			}
		})
	}
}
