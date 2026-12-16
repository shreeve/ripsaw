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
		return usage{start, self, children}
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
		{"invalid reads", []sessionStep{
			{family{1: u(1, 20, 10), 2: u(2, 5, 0)}, 35, 0},
			{family{1: u(8, 40, 0)}, miss, 0},
			{family{2: u(2, 50, 5)}, miss, 0},
			{family{1: u(1, 5, 10)}, miss, 0},
			{family{1: u(1, 20, 9)}, miss, 0},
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
