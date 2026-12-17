package main

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/shreeve/ripsaw/internal/cpuset"
	"github.com/shreeve/ripsaw/internal/pool"
)

// The server side of a partitioned solo, with the kernel calls replaced:
// one running task moves off the reserved CPUs, one refuses and must drain,
// new work starts wrapped outside the reservation, and release restores.
func TestPartitionedSoloServer(t *testing.T) {
	cpus, away, back := poolCPUs, pinAway, pinBack
	t.Cleanup(func() { poolCPUs, pinAway, pinBack = cpus, away, back })
	all, _ := cpuset.Parse("0-7")
	poolCPUs = func() cpuset.Set { return all }
	passes := make(map[int]int)
	pinAway = func(pids []int, reserved cpuset.Set, moved map[int]cpuset.Set) (int, error) {
		pid := pids[0]
		if pid == 102 {
			return 0, errors.New("operation not permitted")
		}
		// The first pass moves a thread, the next finds nothing left.
		if passes[pid]++; passes[pid] == 1 {
			moved[pid] = reserved
			return 1, nil
		}
		return 0, nil
	}
	var restored []int
	pinBack = func(pids []int, reserved, base cpuset.Set, moved map[int]cpuset.Set) {
		if reserved.String() == "0-3" && base.String() == "0-7" {
			restored = append(restored, pids...)
		}
	}

	s := &server{pool: pool.New(8, 0, 100*time.Millisecond), jobs: make(map[*pool.Job]*batch), procs: make(map[*pool.Task]*process), executable: "/rs"}
	submit := func(spec pool.Spec, r request) *client {
		t.Helper()
		r.Op, r.Spec, r.Path, r.Args = "run", spec, "/bin/sh", []string{"sh"}
		r.Notices = true
		c := &client{request: r, out: make(chan reply, 8)}
		s.request(c)
		return c
	}
	now := time.Now()
	launch := func(pid int) *pool.Task {
		t.Helper()
		s.syncPartition(now)
		x := s.pool.Next(now)
		if x == nil {
			t.Fatal("no start")
		}
		s.procs[x] = &process{pid: pid}
		return x
	}
	submit(pool.Spec{Project: "a", Label: "a:x", Count: 1}, request{Timeout: time.Hour})
	submit(pool.Spec{Project: "b", Label: "b:x", Count: 1}, request{})
	movable, stuck := launch(101), launch(102)
	submit(pool.Spec{Project: "c", Label: "c:x", Count: 4}, request{})
	pinned := submit(pool.Spec{Project: "p", Label: "p:x", Count: 1}, request{Affinity: "2"})
	solo := submit(pool.Spec{Project: "bench", Label: "bench:t", Count: 1, Solo: true}, request{Reserve: "0-3", Affinity: "0-3"})

	if !movable.Away || stuck.Away || passes[101] != 2 {
		t.Fatalf("moved %t, stuck %t, passes %d", movable.Away, stuck.Away, passes[101])
	}
	v := s.soloStatus()
	if v.CPUs != "0-3" || v.OthersCPUs != "4-7" || *v.OthersBudget != 4 || v.Moved != 1 || v.Draining != 1 || v.OldestJob != 2 ||
		v.Wait != "solo waits for 1 running task on CPUs 0-3; oldest is b:x job 2, running 0s, no time limit" {
		t.Fatalf("%+v", v)
	}
	if got := (<-solo.out).Notice; got != v.Wait {
		t.Fatal(got)
	}
	if got := (<-solo.out).Notice; got != "SOLO job 5 (bench:t) on CPUs 0-3 draining. Waiting for 1 running task that cannot leave those CPUs. Other jobs keep running on CPUs 4-7." {
		t.Fatal(got)
	}
	if got := (<-pinned.out).Notice; !strings.HasPrefix(got, "SOLO job 5 (bench:t) on CPUs 0-3 draining") {
		t.Fatal("a job pinned onto reserved CPUs is held and told:", got)
	}
	if got := s.pool.JobBlocked(s.pool.Outstanding(4)); got != "solo job 5" {
		t.Fatal(got)
	}

	// Other work keeps starting, wrapped outside the reservation.
	other := launch(103)
	if other.Job.Label != "c:x" || !other.Away {
		t.Fatal("other work should start outside the reservation")
	}
	path, args := s.awayArgs(other, "/bin/sh", []string{"sh", "-c", "x"})
	if path != "/rs" || !slices.Equal(args, []string{"ripsaw", "_exec-away", "4-7", "/bin/sh", "sh", "-c", "x"}) {
		t.Fatal(path, args)
	}

	// The stuck task exits. The solo starts on its own CPUs, unwrapped.
	s.pool.Finish(stuck, 0, time.Millisecond)
	delete(s.procs, stuck)
	own := launch(104)
	if own.Job.ID != 5 {
		t.Fatal("solo did not start")
	}
	if path, _ := s.awayArgs(own, "/bin/sh", []string{"sh"}); path != "/bin/sh" {
		t.Fatal("the solo itself must not be wrapped")
	}
	if v := s.soloStatus(); v.State != "active" || !strings.Contains(v.message(), "active. Only this job may start tasks on those CPUs. Other jobs keep running on CPUs 4-7.") {
		t.Fatal(v.message())
	}

	// Release restores every task the reservation touched.
	s.pool.Finish(own, 0, time.Millisecond)
	delete(s.procs, own)
	s.syncPartition(now)
	if s.part.cpus != nil || !slices.Contains(restored, 101) || !slices.Contains(restored, 103) || movable.Away || other.Away {
		t.Fatal(restored)
	}
}

// A CPU list outside the pool is an error at submission. One covering the
// whole pool is host-wide.
func TestReserveCPUs(t *testing.T) {
	cpus := poolCPUs
	t.Cleanup(func() { poolCPUs = cpus })
	all, _ := cpuset.Parse("0-3")
	poolCPUs = func() cpuset.Set { return all }
	var spec pool.Spec
	if _, err := reserveCPUs(&spec, "2-5"); err == nil || !strings.Contains(err.Error(), "outside the pool's CPUs 0-3") {
		t.Fatal(err)
	}
	if why, err := reserveCPUs(&spec, "0-3"); err != nil || why != "covers every pool CPU" || spec.Reserve != nil {
		t.Fatal(why, err)
	}
	if why, err := reserveCPUs(&spec, "1"); err != nil || why != "" || spec.Reserve.String() != "1" {
		t.Fatal(why, err)
	}
	poolCPUs = func() cpuset.Set { return nil }
	spec = pool.Spec{}
	if why, _ := reserveCPUs(&spec, "1"); why != "needs Linux" || spec.Reserve != nil {
		t.Fatal(why)
	}
}
