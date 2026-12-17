package main

import (
	"fmt"
	"os"
	"strconv"
	"time"

	"github.com/shreeve/ripsaw/internal/cpuset"
	"github.com/shreeve/ripsaw/internal/pool"
)

// A partitioned solo (run --solo --on CPUS) reserves CPUs instead of the
// whole pool. While it holds the barrier, other jobs start pinned to the
// remaining CPUs, and tasks already running are moved off the reserved ones.
// The solo waits only for tasks that cannot move: those pinned onto its CPUs,
// or any thread the kernel will not re-pin.
// The platform's affinity calls. Tests replace them.
var (
	poolCPUs = ownCPUs
	pinAway  = moveOff
	pinBack  = moveBack
)

type partition struct {
	cpus  cpuset.Set // the reservation in force, nil for none
	base  cpuset.Set // the pool's own CPUs when it took effect
	swept time.Time  // last full re-check of every task
}

// reserveCPUs validates a solo's --on list against the pool's own CPUs.
// It returns why the solo stays host-wide, if it does.
func reserveCPUs(spec *pool.Spec, list string) (hostWide string, err error) {
	set, err := cpuset.Parse(list)
	if err != nil {
		return "", err
	}
	base := poolCPUs()
	switch {
	case base == nil:
		return "needs Linux", nil
	case !base.Contains(set):
		return "", fmt.Errorf("--on %s is outside the pool's CPUs %s", list, base)
	case len(base.Minus(set)) == 0:
		return "covers every pool CPU", nil
	}
	spec.Reserve = set
	return "", nil
}

// syncPartition follows the pool's reservation. Run it before each dispatch,
// so a start under a reservation is always launched outside it.
func (s *server) syncPartition(now time.Time) {
	want := s.pool.Reserved()
	if want.Equal(s.part.cpus) {
		return
	}
	if s.part.cpus != nil {
		s.releasePartition()
	}
	s.part = partition{cpus: want}
	if want == nil {
		return
	}
	s.part.base = poolCPUs()
	if s.cfg.trace {
		fmt.Fprintf(os.Stderr, "%d reserve cpus=%s others=%s\n", now.UnixMilli(), want, s.part.base.Minus(want))
	}
	s.sweep(now, true)
}

// sweep moves tasks of other jobs off the reserved CPUs and marks those it
// has verified. A pass that finds nothing left to move, over a fresh list
// of processes, verifies a task: any thread created after that inherits the
// narrowed mask. With all, it re-checks verified tasks too, in case a program
// set its own affinity back onto the reserved CPUs.
func (s *server) sweep(now time.Time, all bool) {
	reserved := s.part.cpus
	if reserved == nil {
		return
	}
	owner := s.pool.Solo()
	var pending []*pool.Task
	for t := range s.procs {
		// A task pinned by its own --on is never moved. The pool decides
		// from its list whether the solo must wait for it.
		if t.Job != owner && len(t.Job.Pinned) == 0 && (all || !t.Away) {
			pending = append(pending, t)
		}
	}
	if all {
		s.part.swept = now
	}
	for pass := 0; pass < 3 && len(pending) > 0; pass++ {
		families := s.families(pending)
		var again []*pool.Task
		for _, t := range pending {
			r := s.procs[t]
			if r.moved == nil {
				r.moved = make(map[int]cpuset.Set)
			}
			n, err := pinAway(families[t], reserved, r.moved)
			switch {
			case err != nil:
				t.Away = false
				s.record("pin-failed", t, 0, " error="+strconv.Quote(err.Error()))
			case n == 0:
				t.Away = true
			default:
				t.Away = false
				again = append(again, t)
				s.record("pin-away", t, 0, fmt.Sprintf(" threads=%d", n))
			}
		}
		pending = again
	}
}

// releasePartition puts back what sweep and the launch wrapper took away.
func (s *server) releasePartition() {
	var tasks []*pool.Task
	for t := range s.procs {
		t.Away = false
		if len(t.Job.Pinned) == 0 {
			tasks = append(tasks, t)
		}
	}
	families := s.families(tasks)
	for _, t := range tasks {
		r := s.procs[t]
		pinBack(families[t], s.part.cpus, s.part.base, r.moved)
		r.moved = nil
	}
	if s.cfg.trace {
		fmt.Fprintf(os.Stderr, "%d release cpus=%s\n", time.Now().UnixMilli(), s.part.cpus)
	}
}

// awayArgs wraps a command started under a reservation, so it and all its
// children begin outside the reserved CPUs.
func (s *server) awayArgs(t *pool.Task, path string, args []string) (string, []string) {
	reserved := s.part.cpus
	if reserved == nil || t.Job == s.pool.Solo() || len(t.Job.Pinned) > 0 {
		return path, args
	}
	self := s.executable
	if self == "" {
		self, _ = os.Executable()
	}
	return self, append([]string{"ripsaw", "_exec-away", s.part.base.Minus(reserved).String(), path}, args...)
}

// movedTasks counts live tasks with at least one thread moved off the
// reserved CPUs.
func (s *server) movedTasks() int {
	n := 0
	for _, r := range s.procs {
		if len(r.moved) > 0 {
			n++
		}
	}
	return n
}
