package pool

import (
	"encoding/json"
	"math"
	"testing"
	"time"

	"github.com/shreeve/ripsaw/internal/cpuset"
)

// teachCPU starts and cleanly ends n tasks of j, each averaging cpus over
// ten seconds.
func teachCPU(t *testing.T, p *Pool, j *Job, n int, cpus float64) {
	t.Helper()
	for range n {
		x := p.Next(start)
		if x == nil || x.Job != j {
			t.Fatalf("expected a start of run %d: %v", j.ID, p.JobBlocked(j))
		}
		wall := 10 * time.Second
		p.FinishAt(x, 0, time.Duration(cpus*float64(wall)), start.Add(wall))
	}
}

// burst counts the tasks that start at once, with no reading between.
func burst(p *Pool, at time.Time) int {
	n := 0
	for p.Next(at) != nil {
		n++
	}
	return n
}

// Rig submits each zig build, about 14 CPUs, as its own one-task run. Once
// the job has learned that, a 10-CPU pool starts one, not ten.
func TestLearnedCPUChargesUnmeasuredStart(t *testing.T) {
	p := New(10, 0, tick)
	teach := p.Add(Spec{Project: "rig", Label: "rig:build", Count: 5})
	teachCPU(t, p, teach, 4, 14)
	if c := teach.StartCharge(p.Budget); c != 1 {
		t.Fatal("charged before five clean tasks:", c)
	}
	teachCPU(t, p, teach, 1, 14)
	if c, n := teach.LearnedCPU(); c != 14 || n != 5 {
		t.Fatal(c, n)
	}
	for range 10 {
		p.Add(Spec{Project: "rig", Label: "rig:build", Count: 1})
	}
	if n := burst(p, start); n != 1 {
		t.Fatalf("a 14-CPU job on a 10-CPU budget started %d tasks at once", n)
	}
	if p.Free() != 0 || p.CPULimit() != "budget" {
		t.Fatal("the start charge is capped at the budget:", p.Free(), p.CPULimit())
	}
	if idle, _ := p.HostIdle(); idle != 0 {
		t.Fatal(idle)
	}
	p.SetHostIdle(10, true)
	if idle, _ := p.HostIdle(); idle != 0 {
		t.Fatal("an unmeasured start costs its charge in host idle too:", idle)
	}
}

// A job with no learned figure is charged one CPU per start, as before:
// twelve one-task runs each get their trial start.
func TestUnlearnedCPUChargesOne(t *testing.T) {
	p := New(10, 0, tick)
	few := p.Add(Spec{Project: "rig", Label: "rig:build", Count: 4})
	teachCPU(t, p, few, 4, 14)
	for range 12 {
		p.Add(Spec{Project: "rig", Label: "rig:build", Count: 1})
	}
	if n := burst(p, start); n != 10 || p.Free() != 0 {
		t.Fatal(n, p.Free())
	}
	// A job whose tasks use under one CPU is still charged one.
	q := New(10, 0, tick)
	light := q.Add(Spec{Project: "a", Label: "a:light", Count: 5})
	teachCPU(t, q, light, 5, 0.2)
	if c := light.StartCharge(q.Budget); c != 1 {
		t.Fatal(c)
	}
	for range 12 {
		q.Add(Spec{Project: "a", Label: "a:light", Count: 1})
	}
	if n := burst(q, start); n != 10 {
		t.Fatal(n)
	}
}

// An empty pool starts one task even when the learned figure is beyond the
// budget. The charge stays a floor until a reading reaches 80% of it or
// the task has run RampBound; then readings alone count.
func TestLearnedCPUReplacedByReadings(t *testing.T) {
	p := New(10, 0, tick)
	j := p.Add(Spec{Project: "rig", Label: "rig:build", Count: 5})
	teachCPU(t, p, j, 5, 40)
	k := p.Add(Spec{Project: "rig", Label: "rig:build", Count: 3})
	x := p.Next(start)
	if x == nil || x.Job != k || p.Next(start) != nil {
		t.Fatal("an empty pool must start one task")
	}
	if x.Rate != 10 || p.Free() != 0 {
		t.Fatal(x.Rate, p.Free())
	}
	// It uses 3 CPUs, under 80% of its 10-CPU floor: the floor holds.
	cpu := time.Duration(0)
	at := start
	for range 20 {
		at, cpu = at.Add(tick), cpu+3*tick
		p.Sample(at, map[*Task]time.Duration{x: cpu})
	}
	if p.Free() != 0 || p.JobBlocked(k) != "measuring launch" {
		t.Fatal("the floor ended early:", p.Free(), p.JobBlocked(k))
	}
	// After RampBound readings alone count.
	at, cpu = start.Add(RampBound), cpu+3*tick
	p.Sample(at, map[*Task]time.Duration{x: cpu})
	at, cpu = at.Add(tick), cpu+3*tick
	p.Sample(at, map[*Task]time.Duration{x: cpu})
	if got := p.Free(); math.Abs(got-7) > 1e-6 {
		t.Fatal(got)
	}
	if y := p.Next(at); y == nil || y.Rate != 10 {
		t.Fatal("measured: a second task starts with its charge")
	}
}

// The v0.5.3 review: a build that spends its first second at one CPU shed
// its learned charge after two readings, and eight of twelve one-task
// builds started in that second. With the floor only one starts until the
// first reaches its learned rate.
func TestLearnedCPURamp(t *testing.T) {
	p := New(18, 0, tick)
	teach := p.Add(Spec{Project: "rig", Label: "rig:build", Count: 5})
	teachCPU(t, p, teach, 5, 14)
	for range 12 {
		p.Add(Spec{Project: "rig", Label: "rig:build", Count: 1})
	}
	use := map[*Task]time.Duration{}
	at := start
	started := func() int {
		for x := p.Next(at); x != nil; x = p.Next(at) {
			use[x] = 0
		}
		return len(use)
	}
	if n := started(); n != 1 {
		t.Fatal("started", n)
	}
	// Each build uses 1 CPU for its first second, then 14.
	for range 10 {
		at = at.Add(tick)
		for x := range use {
			use[x] += tick
		}
		p.Sample(at, use)
		if n := started(); n != 1 {
			t.Fatalf("%d builds started at %v while the first ramps", n, at.Sub(start))
		}
	}
	for range 2 {
		at = at.Add(tick)
		for x := range use {
			use[x] += 14 * tick
		}
		p.Sample(at, use)
	}
	// The first reached 14: the floor ends, 4 CPUs are left, and the
	// second build starts on its own floor, which holds the rest.
	if n := started(); n != 2 || p.Free() >= 1 {
		t.Fatal("after the ramp", n, p.Free())
	}
}

// A partitioned solo's side caps the charge: the owner's start costs at
// most its reserved CPUs.
func TestStartChargeWithinSide(t *testing.T) {
	p := New(10, 0, tick)
	j := p.Add(Spec{Project: "rig", Label: "rig:build", Count: 5})
	teachCPU(t, p, j, 5, 14)
	solo := p.Add(Spec{Project: "rig", Label: "rig:build", Count: 1, Solo: true, Reserve: cpuset.Set{0, 1, 2, 3}})
	x := p.Next(start)
	if x == nil || x.Job != solo || x.Rate != 4 {
		t.Fatal(x)
	}
}

// The start charge does not mark a quiet task wide.
func TestStartChargeIsNoReading(t *testing.T) {
	p := New(10, 0, tick)
	j := p.Add(Spec{Project: "a", Label: "a:b", Count: 8})
	teachCPU(t, p, j, 5, 3)
	x := p.Next(start)
	p.Sample(start.Add(tick), map[*Task]time.Duration{x: tick / 2})
	if x.wide || j.wide != 0 {
		t.Fatal("a 3-CPU charge counted as a wide reading")
	}
}

// Failures, cancelled runs, tasks shorter than a sample and handed-over
// tasks teach no CPU.
func TestLearnedCPUOnlyFromCleanExits(t *testing.T) {
	p := New(10, 0, tick)
	j := p.Add(Spec{Project: "a", Label: "a:b", Count: 20, Retries: 0})
	for range 5 {
		x := p.Next(start)
		p.FinishAt(x, 1, 10*time.Second, start.Add(time.Second))
	}
	for range 5 {
		x := p.Next(start)
		p.FinishAt(x, 0, time.Second, start.Add(tick/2))
	}
	for range 5 {
		x := p.Next(start)
		p.Finish(x, 0, time.Second) // no end time: no CPU learned
	}
	if _, n := j.LearnedCPU(); n != 0 {
		t.Fatal(n)
	}
	x := p.Next(start)
	x.handed = true
	p.FinishAt(x, 0, 10*time.Second, start.Add(time.Second))
	if _, n := j.LearnedCPU(); n != 0 {
		t.Fatal("a handed-over task taught", n)
	}
	k := p.Add(Spec{Project: "a", Label: "a:b", Count: 2})
	y := p.Next(start)
	for y != nil && y.Job != k {
		p.Finish(y, 0, 0)
		y = p.Next(start)
	}
	p.Cancel(k)
	p.FinishAt(y, 0, 10*time.Second, start.Add(time.Second))
	if _, n := j.LearnedCPU(); n != 0 {
		t.Fatal("a cancelled run taught", n)
	}
}

// The learned CPUs are kept in the standing state; invalid values are
// dropped with an error and the rest kept.
func TestLearnedCPUPersists(t *testing.T) {
	p := New(10, 0, tick)
	j := p.Add(Spec{Project: "rig", Label: "rig:build", Count: 6})
	teachCPU(t, p, j, 6, 13.5)
	data, err := json.Marshal(p.Standing())
	if err != nil {
		t.Fatal(err)
	}
	var s Standing
	if err := json.Unmarshal(data, &s); err != nil || len(s.CPU) != 1 || len(s.CPU[0].CPUs) != 6 {
		t.Fatal(err, string(data))
	}
	q := New(10, 0, tick)
	if err := q.SetStanding(s); err != nil {
		t.Fatal(err)
	}
	k := q.Add(Spec{Project: "rig", Label: "rig:build", Count: 1})
	if c := k.StartCharge(q.Budget); c != 10 {
		t.Fatal(c)
	}
	if c, n := k.LearnedCPU(); c != 13.5 || n != 6 {
		t.Fatal(c, n)
	}
	s.CPU[0].CPUs = append(s.CPU[0].CPUs, -1, MaxCPURate+1)
	r := New(10, 0, tick)
	if err := r.SetStanding(s); err == nil {
		t.Fatal("invalid averages accepted")
	}
	if c, n := r.Add(Spec{Project: "rig", Label: "rig:build", Count: 1}).LearnedCPU(); c != 13.5 || n != 6 {
		t.Fatal(c, n)
	}
}
