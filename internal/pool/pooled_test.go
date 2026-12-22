package pool

import (
	"encoding/json"
	"math"
	"math/rand/v2"
	"os"
	"reflect"
	"testing"
	"time"

	"github.com/shreeve/ripsaw/internal/pressure"
)

// teach gives j's job clean tasks with these peaks and run time.
func teach(j *Job, wall time.Duration, peaks ...uint64) {
	for _, v := range peaks {
		j.label.add(sample{v, j.MemoryCap, j.MemoryNeed})
		j.label.walls.add(wall.Seconds())
		j.own.add(v)
	}
}

// mixed is n peaks of 1 GiB with every fifth at 3 GiB.
func mixed(n int) []uint64 {
	v := make([]uint64, n)
	for i := range v {
		v[i] = gib
		if i%5 == 0 {
			v[i] = 3 * gib
		}
	}
	return v
}

// startAll starts tasks until the pool holds, with no reading in between.
func startAll(p *Pool) (n int) {
	for ; p.Next(start) != nil; n++ {
		for t := range p.Live {
			t.Job.warm, t.Job.pending = true, 0
		}
	}
	return n
}

func TestPooledReservation(t *testing.T) {
	admitted := func(pooled bool, spec Spec) int {
		p := New(400, 1000, tick)
		spec.Count = 1000
		j := p.Add(spec)
		teach(j, time.Minute, mixed(100)...)
		if !pooled {
			p.poolAfter = start
		}
		p.SetMemory(101*gib, true, nil)
		return startAll(p)
	}
	plain := Spec{Label: "a:b", MemoryNeed: 4 * gib}
	whole, pooled := admitted(false, plain), admitted(true, plain)
	// The need is 3.75 GiB; the peaks average 1.4.
	if whole != 26 || pooled < 40 || pooled > 71 {
		t.Fatal(whole, pooled)
	}
	pinned := plain
	pinned.MemoryPinned = true
	if n := admitted(true, pinned); n != 25 {
		t.Fatal("a pinned need was pooled:", n)
	}
}

// A task past the usual size is expected to be a large one, and one past
// every peak on record reserves its whole gap.
func TestPooledGrowthFollowsUse(t *testing.T) {
	p := New(100, 200, tick)
	j := p.Add(Spec{Label: "a:b", Count: 9, MemoryNeed: 4 * gib})
	teach(j, time.Second, mixed(100)...)
	if mean, _, ok := j.expect(0); !ok || math.Abs(mean/gib-1.4) > .01 {
		t.Fatal(mean/gib, ok)
	}
	if mean, _, ok := j.expect(gib + 1); !ok || math.Abs(mean/gib-3) > .01 {
		t.Fatal(mean/gib, ok)
	}
	if _, _, ok := j.expect(3*gib + 1); ok {
		t.Fatal("expected a peak past every one on record")
	}
	// Another run of the job is pooled only on its own evidence, and then
	// a heavier batch is judged by its own peaks.
	k := p.Add(Spec{Label: "a:b", Count: 9, MemoryNeed: 4 * gib})
	for range poolOwn {
		if _, _, ok := k.expect(0); ok {
			t.Fatal("pooled a run on its job's record alone")
		}
		teach(k, time.Second, 3*gib)
	}
	if mean, _, ok := k.expect(0); !ok || math.Abs(mean/gib-3) > .01 {
		t.Fatal("kept to the past:", mean/gib, ok)
	}
}

// Pooling never reserves more than the needs, and each run's share adds up.
func TestPooledNeverStricter(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 2))
	for range 300 {
		p := New(100, 200, tick)
		for i := range 4 {
			j := p.Add(Spec{Label: "a:" + string(rune('a'+i)), Count: 20, MemoryNeed: 2 * gib, MemoryPinned: i == 3})
			for range r.IntN(60) {
				teach(j, time.Second, 1+uint64(r.Int64N(4*gib)))
			}
			for k := range r.IntN(10) {
				x := &Task{attempt: attempt{k + 1, 1}, Job: j, Memory: uint64(r.Int64N(4 * gib))}
				x.Peak = x.Memory + uint64(r.Int64N(gib))
				p.Live[x] = struct{}{}
			}
		}
		var full, sum uint64
		for x := range p.Live {
			if need := x.Job.Need(); need > x.Memory {
				full += need - x.Memory
			}
		}
		for _, v := range p.SetAsideMemory() {
			sum += v
		}
		if got := p.ReservedMemory(); got > full || got != sum {
			t.Fatal(got, full, sum)
		}
	}
}

func TestPooledStopsUnderPressure(t *testing.T) {
	p := New(100, 200, tick)
	p.Sample(start, nil)
	if !p.pooling() {
		t.Fatal("not pooling at rest")
	}
	p.SetPressure(pressure.Critical)
	if p.pooling() {
		t.Fatal("pooling under pressure")
	}
	p.SetPressure(pressure.Normal)
	p.Sample(start.Add(poolRest-time.Second), nil)
	if p.pooling() {
		t.Fatal("pooling again too soon")
	}
	p.Sample(start.Add(poolRest), nil)
	if p.pooling() {
		t.Fatal("the rest is counted from the sample after the pressure")
	}
	raw, _ := json.Marshal(p.Save(nil))
	var saved Saved
	if err := json.Unmarshal(raw, &saved); err != nil {
		t.Fatal(err)
	}
	q := New(100, 200, tick)
	if _, _, err := q.Restore(saved); err != nil {
		t.Fatal(err)
	}
	for _, p := range []*Pool{p, q} {
		p.Sample(start.Add(poolRest+time.Second), nil)
		if p.pooling() {
			t.Fatal("an update or a sample ended the rest")
		}
		p.Sample(start.Add(2*poolRest), nil)
		if !p.pooling() {
			t.Fatal("never pooling again")
		}
	}
	// Pressure on an idle pool, whose last sample is forgotten.
	i := New(100, 200, tick)
	i.SetPressure(pressure.Critical)
	i.SetPressure(pressure.Normal)
	i.Sample(start, nil)
	if i.pooling() {
		t.Fatal("pooling right after pressure on an idle pool")
	}
}

// Quick small tasks run while a build waits for memory that only a long
// task can free, and stop as soon as they alone stand in its way.
func TestPassMemoryQueue(t *testing.T) {
	p := New(100, 200, tick)
	long := p.Add(Spec{Project: "a", Label: "a:long", Count: 1, MemoryNeed: 10 * gib})
	hog := startMeasured(t, p, start)
	if hog.Job != long {
		t.Fatal("wrong start")
	}
	build := p.Add(Spec{Project: "b", Label: "b:build", Count: 1, MemoryNeed: 9 * gib})
	unit := p.Add(Spec{Project: "c", Label: "c:unit", Count: 100, MemoryNeed: gib})
	slow := p.Add(Spec{Project: "d", Label: "d:slow", Count: 100, MemoryNeed: gib})
	p.SetMemory(6*gib, true, map[*Task]uint64{hog: 10 * gib})
	if p.JobBlocked(build) != MemoryNeed || p.JobBlocked(unit) != MemoryTurn || p.JobBlocked(slow) != MemoryTurn {
		t.Fatal("an unknown run time passed", p.JobBlocked(unit))
	}
	teach(unit, 5*time.Second, gib, gib, gib, gib, gib)
	teach(slow, 5*time.Minute, gib, gib, gib, gib, gib)
	p.SetMemory(6*gib, true, nil)
	if p.JobBlocked(unit) != "" || p.JobBlocked(slow) != MemoryTurn {
		t.Fatal(p.JobBlocked(unit), p.JobBlocked(slow))
	}
	x := p.Next(start)
	if x == nil || x.Job != unit || !x.passed {
		t.Fatal("the quick task did not pass", x)
	}
	// The flag survives an update.
	raw, _ := json.Marshal(p.Save([]*Task{x}))
	var s Saved
	if err := json.Unmarshal(raw, &s); err != nil || !s.Tasks[0].Passed {
		t.Fatal("handover lost the pass", err)
	}
	// The hog leaves. The build still does not fit, but would without the
	// passer, so nothing else passes and the build is next.
	unit.warm, unit.pending = true, 0
	p.SetMemory(9*gib+gib/2, true, map[*Task]uint64{x: gib})
	p.Finish(hog, 0, tick)
	p.SetMemory(9*gib+gib/2, true, nil)
	if p.JobBlocked(build) != MemoryNeed || p.JobBlocked(unit) != MemoryTurn {
		t.Fatal("kept passing", p.JobBlocked(build), p.JobBlocked(unit))
	}
	p.Finish(x, 0, tick)
	p.SetMemory(10*gib+gib/2, true, nil)
	if y := p.Next(start); y == nil || y.Job != build {
		t.Fatal("the build did not start next", y)
	}
}

// sim drives a pool as the server does: exits are dispatched at once, but
// memory is read only once a second.
type sim struct {
	*Pool
	total uint64
	drift float64 // memory really gone, over what the readings add up to
	life  func(x *Task) (time.Duration, int)
	use   func(x *Task, age time.Duration) uint64
	ends  map[*Task]time.Duration
	codes map[*Task]int
	began map[*Job]time.Duration
	worst float64
}

func (s *sim) run(until time.Duration, done func() bool) {
	s.ends, s.codes, s.began = map[*Task]time.Duration{}, map[*Task]int{}, map[*Job]time.Duration{}
	for now := time.Duration(0); now <= until && !done(); now += 100 * time.Millisecond {
		at := start.Add(now)
		for x := range s.Live {
			if now >= s.ends[x] {
				x.Saw(s.use(x, now-x.Started.Sub(start)))
				s.FinishAt(x, s.codes[x], 0, at)
			}
		}
		if now%time.Second == 0 {
			use, cpu, sum := map[*Task]uint64{}, map[*Task]time.Duration{}, uint64(0)
			for x := range s.Live {
				use[x] = s.use(x, at.Sub(x.Started))
				sum += use[x]
			}
			sum = uint64(float64(sum) * s.drift)
			s.worst = max(s.worst, float64(sum)/float64(s.total))
			s.Sample(at, cpu)
			s.SetMemory(s.total-min(s.total, sum), true, use)
		}
		for x := s.Next(at); x != nil; x = s.Next(at) {
			if _, ok := s.began[x.Job]; !ok {
				s.began[x.Job] = now
			}
			d, code := s.life(x)
			s.ends[x], s.codes[x] = now+d, code
			// Starts and CPU are not what this measures.
			x.Job.warm, x.Job.pending = true, 0
			x.Pending, x.Rate, x.previous, x.previousPending, x.Misses = false, 0, 0, false, 0
		}
		for x := range s.Live {
			x.Misses, x.Rate, x.previous = 0, 0, 0
			if x.wide {
				x.wide = false
				x.Job.wide--
			}
		}
	}
}

// frontDelay is how long after a hog exits the front run starts, with an
// endless stream of quick tasks queued behind it.
func frontDelay(slack, unit uint64, drift float64, slowPct, slowCode int) (delay time.Duration, passed int) {
	const total, hogEnds = 20 * gib, 600 * time.Second
	r := rand.New(rand.NewPCG(1, 7))
	p := New(400, 1000, time.Second)
	hog := p.Add(Spec{Project: "a", Label: "a:hog", Count: 1, MemoryNeed: 10 * gib})
	front := p.Add(Spec{Project: "b", Label: "b:build", Count: 1, MemoryNeed: total - gib - slack})
	quick := p.Add(Spec{Project: "c", Label: "c:unit", Count: 1000000, MemoryNeed: gib})
	quick.service, front.project.service, quick.project.service = 0, 1, 2
	for range 60 {
		quick.label.add(sample{unit, 0, gib})
		quick.label.walls.add(5)
	}
	s := &sim{Pool: p, total: total, drift: drift}
	s.use = func(x *Task, _ time.Duration) uint64 {
		if x.Job == quick {
			return unit
		}
		return x.Job.MemoryNeed
	}
	s.life = func(x *Task) (time.Duration, int) {
		switch {
		case x.Job == hog:
			return hogEnds, 0
		case x.Job == quick && r.IntN(100) < slowPct:
			return 20 * time.Minute, slowCode
		}
		return time.Duration(2000+r.IntN(6000)) * time.Millisecond, 0
	}
	p.SetMemory(total, true, nil)
	s.run(time.Hour, func() bool { _, ok := s.began[front]; return ok })
	at, ok := s.began[front]
	if !ok {
		return time.Hour, quick.Done
	}
	return at - hogEnds, quick.Done
}

// v0.5.4 review: an exit between readings read as no memory freed, so each
// one admitted another quick task and the front run never started. Its wait
// must stay bounded even when more memory goes than the readings show. With
// little to spare beside the front run, few or none pass.
func TestPassNeverStarves(t *testing.T) {
	t.Parallel()
	for _, unit := range []uint64{64 * mib, 256 * mib, gib} {
		for _, slack := range []uint64{512 * mib, 2 * gib, 6 * gib} {
			for _, drift := range []float64{1, 1.1} {
				if drift > 1 && slack < gib {
					continue // may look too large while others run (DESIGN.md)
				}
				delay, passed := frontDelay(slack, unit, drift, 0, 0)
				t.Logf("unit %4d MiB, slack %4d MiB, drift %.1f: front %5.1f s after the hog, %d passed", unit/mib, slack/mib, drift, delay.Seconds(), passed)
				if delay > 2*time.Second {
					t.Errorf("the front run waited %v", delay)
				}
				if passed < 200 && slack >= 6*gib {
					t.Errorf("only %d quick tasks ran in the hog's 10 minutes", passed)
				}
			}
		}
	}
}

// Rig's unit tests take a second, but 1-2% take minutes. Those must not
// pile up behind the hog and then hold the front run.
func TestPassSlowTasksDoNotPileUp(t *testing.T) {
	for _, code := range []int{0, 124} {
		for _, pct := range []int{1, 2, 8} {
			delay, passed := frontDelay(2*gib, gib, 1, pct, code)
			t.Logf("%d%% take 20 minutes, exit %d: front %.1f s after the hog, %d passed", pct, code, delay.Seconds(), passed)
			if delay > 2*time.Second {
				t.Errorf("the front run waited %v", delay)
			}
		}
	}
}

// Runs too large for the host must not hold the others, however many, and
// a hung task that passed a front run must not keep its turn for good.
func TestPassTooLargeRunHoldsNoOne(t *testing.T) {
	t.Parallel()
	work := func(need uint64) int {
		p := New(400, 1000, time.Second)
		long := p.Add(Spec{Project: "z", Label: "z:long", Count: 1, MemoryNeed: gib})
		j := p.Add(Spec{Project: "a", Label: "a:work", Count: 100000, MemoryNeed: 4 * gib})
		for range 20 {
			if need > 0 {
				p.Add(Spec{Project: "b", Label: "b:big", Count: 1, MemoryNeed: need, MemoryPinned: true})
			}
		}
		s := &sim{Pool: p, total: 180 * gib, drift: 1}
		s.use = func(x *Task, _ time.Duration) uint64 { return x.Job.MemoryNeed }
		s.life = func(x *Task) (time.Duration, int) {
			if x.Job == long {
				return 24 * time.Hour, 0
			}
			return time.Duration(240+x.Index*37%120) * time.Second, 0
		}
		p.SetMemory(180*gib, true, nil)
		p.firstHeld = nil
		s.run(2*time.Hour, func() bool { return false })
		return j.Done
	}
	alone := work(0)
	for _, need := range []uint64{179*gib + gib/2, 180 * gib, 185 * gib} {
		done := work(need)
		t.Logf("need %.1f GiB: %d tasks done, %d without it", float64(need)/gib, done, alone)
		if done < alone*93/100 {
			t.Errorf("a %d GiB run cost the others %d of %d tasks", need/gib, alone-done, alone)
		}
	}
}

func TestPassHungTaskReleasesTurn(t *testing.T) {
	p := New(100, 200, tick)
	hogJob := p.Add(Spec{Project: "a", Label: "a:hog", Count: 1, MemoryNeed: 20 * gib})
	hog := startMeasured(t, p, start)
	front := p.Add(Spec{Project: "b", Label: "b:front", Count: 1, MemoryNeed: 30 * gib})
	unit := p.Add(Spec{Project: "c", Label: "c:unit", Count: 1, MemoryNeed: gib})
	teach(unit, time.Second, gib, gib, gib, gib, gib)
	p.Sample(start, nil)
	p.SetMemory(20*gib, true, map[*Task]uint64{hog: 20 * gib})
	hung := p.Next(start)
	if hog.Job != hogJob || hung == nil || hung.Job != unit || !hung.passed || p.firstHeld != front {
		t.Fatal("no pass", hung)
	}
	// Work outside the pool takes 12 GiB, so the front cannot fit again.
	small := p.Add(Spec{Project: "d", Label: "d:small", Count: 1, MemoryNeed: 2 * gib})
	at := func(d time.Duration) string {
		p.Sample(start.Add(d), map[*Task]time.Duration{hog: 0, hung: 0})
		p.SetMemory(7*gib, true, map[*Task]uint64{hog: 20 * gib, hung: gib})
		return p.JobBlocked(small)
	}
	if why := at(passWall); why != MemoryTurn {
		t.Fatal("the front lost its turn at once:", why)
	}
	if why := at(2 * passWall); why == MemoryTurn {
		t.Fatal("a hung task keeps the turn")
	}
}

// Twenty quick failures say nothing about what a batch uses.
func TestPooledIgnoresFailures(t *testing.T) {
	p := New(100, 200, tick)
	j := p.Add(Spec{Label: "a:b", Count: 100, MemoryNeed: 4 * gib})
	for _, v := range mixed(100) {
		j.label.add(sample{v, 0, j.MemoryNeed})
	}
	p.SetMemory(100*gib, true, nil)
	for i := range 2 * poolOwn {
		x := p.Next(start)
		p.SetMemory(100*gib, true, map[*Task]uint64{x: 50 * mib})
		p.Finish(x, 1-i/poolOwn, tick)
		if _, _, ok := j.expect(0); ok != (i == 2*poolOwn-1) {
			t.Fatal("pooled after", i+1, "exits:", ok)
		}
	}
	raw, _ := json.Marshal(p.Save(nil))
	var s Saved
	if err := json.Unmarshal(raw, &s); err != nil {
		t.Fatal(err)
	}
	q := New(100, 200, tick)
	jobs, _, err := q.Restore(s)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, ok := jobs[j.ID].expect(0); !ok {
		t.Fatal("an update lost the run's own peaks")
	}
}

// Batches unlike their job's record: 12% of the record is heavy, and the
// batch is mostly heavy, or its light tasks end first and hide the rest.
func TestPooledHeavyBatch(t *testing.T) {
	t.Parallel()
	for _, size := range [][3]uint64{{900 * mib, 2200 * mib, 26}, {512 * mib, 4 * gib, 180}} {
		for _, record := range []int{12, 20, 40} {
			for _, batch := range []string{"all heavy", "60% heavy", "light first", "light ends first"} {
				worst := func(pooled bool) (float64, time.Duration) {
					p := New(400, 100, time.Second)
					spec := Spec{Project: "a", Label: "a:b", Count: 1, MemoryNeed: 1200 * mib}
					j := p.Add(spec)
					for i := range 200 {
						v := size[0]
						if i*37%100 < record {
							v = size[1]
						}
						j.label.add(sample{v, 0, spec.MemoryNeed})
					}
					p.Cancel(j)
					spec.Count = 300
					j = p.Add(spec)
					if !pooled {
						p.poolAfter = start.Add(1000 * time.Hour)
					}
					heavy := func(x *Task) bool {
						switch batch {
						case "60% heavy":
							return x.Index*37%100 < 60
						case "light first":
							return x.Index > 100
						case "light ends first":
							return x.Index*37%100 < 50
						}
						return true
					}
					life := func(x *Task) (time.Duration, int) {
						if batch == "light ends first" && !heavy(x) {
							return time.Minute, 0
						}
						return time.Duration(240+x.Index%60) * time.Second, 0
					}
					s := &sim{Pool: p, total: size[2] * gib, drift: 1, life: life}
					s.use = func(x *Task, age time.Duration) uint64 {
						v := size[0]
						if heavy(x) {
							v = size[1]
						}
						d, _ := life(x)
						return uint64(float64(v) * min(1, age.Seconds()/(.9*d.Seconds())))
					}
					var ended time.Duration
					s.run(12*time.Hour, func() bool { return j.Complete() })
					for _, e := range s.ends {
						ended = max(ended, e)
					}
					return s.worst, ended
				}
				was, slow := worst(false)
				got, fast := worst(true)
				t.Logf("%d/%d MiB, record %d%% heavy, %-16s: %3.0f%% of memory, was %3.0f%%; x%.2f", size[0]/mib, size[1]/mib, record, batch, 100*got, 100*was, slow.Seconds()/fast.Seconds())
				if got > max(1, was) {
					t.Errorf("used %.0f%% of memory", 100*got)
				}
			}
		}
	}
}

func TestRunTimesPersist(t *testing.T) {
	p := New(4, 0, tick)
	j := p.Add(Spec{Label: "a:unit", Count: 9, MemoryNeed: gib})
	for range minSamples {
		x := p.Next(start)
		p.FinishAt(x, 0, tick/4, start.Add(tick/2)) // too short to teach CPUs
	}
	if !j.quick() {
		t.Fatal("not quick")
	}
	raw, err := json.Marshal(p.Standing())
	var s Standing
	if err != nil || json.Unmarshal(raw, &s) != nil {
		t.Fatal(err)
	}
	q := New(4, 0, tick)
	if err := q.SetStanding(s); err != nil || !reflect.DeepEqual(q.Standing().CPU, p.Standing().CPU) {
		t.Fatal(err, q.Standing().CPU, p.Standing().CPU)
	}
	if !q.Add(Spec{Label: "a:unit", Count: 1}).quick() {
		t.Fatal("run times were not kept")
	}
	s.CPU[0].Walls[0] = -1
	if err := New(4, 0, tick).SetStanding(s); err == nil {
		t.Fatal("accepted a negative run time")
	}
}

// Real peaks from pup and burst on 2026-12-21, replayed through the pool.
// Every task climbs to its own peak and holds it. A job learns only from
// tasks that have already ended. Pooling must finish sooner over all, and
// never use more memory than the host has.
func TestPooledReplay(t *testing.T) {
	t.Parallel()
	raw, err := os.ReadFile("testdata/peaks.json")
	if err != nil {
		t.Fatal(err)
	}
	var classes []struct {
		Host  string
		Free  uint64 `json:"free_gib"`
		CPUs  int
		Job   string
		Need  uint64   `json:"need_mib"`
		Peaks []uint64 `json:"peaks_mib"`
	}
	if err := json.Unmarshal(raw, &classes); err != nil {
		t.Fatal(err)
	}
	const headStart = 20 // peaks on record before the replay
	var gain float64
	runs := 0
	by := make([]float64, len(classes))
	for seed := range uint64(10) {
		for i, c := range classes {
			replay := func(pooled, steep bool) (seconds int, worst float64) {
				r := rand.New(rand.NewPCG(uint64(i), seed))
				p := New(c.CPUs, 0, time.Second)
				j := p.Add(Spec{Label: c.Job, Count: 300, MemoryNeed: c.Need * mib})
				for _, v := range c.Peaks[:headStart] {
					j.label.add(sample{v * mib, 0, j.MemoryNeed})
				}
				if !pooled {
					p.poolAfter = start.Add(1000 * time.Hour)
				}
				// Neighbours stay together: one batch's inputs are alike.
				rest := c.Peaks[headStart:]
				var queue []uint64
				for len(queue) < 300 {
					at := r.IntN(len(rest))
					queue = append(queue, rest[at:min(len(rest), at+10)]...)
				}
				life := map[*Task]int{}
				free := c.Free * gib
				for s := 0; j.Done < 300; s++ {
					now := start.Add(time.Duration(s) * time.Second)
					use, total, cpu := map[*Task]uint64{}, uint64(0), map[*Task]time.Duration{}
					for x := range p.Live {
						age := int(now.Sub(x.Started) / time.Second)
						if age >= life[x] {
							p.Finish(x, 0, time.Duration(age)*time.Second)
							continue
						}
						climb := 0.9
						if steep {
							climb = 0.1
						}
						use[x] = uint64(float64(queue[x.Index-1]*mib) * min(1, float64(age)/(climb*float64(life[x]))))
						total += use[x]
						cpu[x] = time.Duration(age) * time.Second
					}
					worst = max(worst, float64(total)/float64(free))
					p.SetMemory(free-min(free, total), true, use)
					p.Sample(now, cpu)
					for x := p.Next(now); x != nil; x = p.Next(now) {
						life[x] = 30 + r.IntN(30)
						j.pending = 0 // starts are not what this measures
						x.Pending, x.Rate = false, 1
					}
					seconds = s
				}
				return seconds, worst
			}
			for _, steep := range []bool{false, true} {
				before, _ := replay(false, steep)
				after, worst := replay(true, steep)
				if worst > 1 {
					t.Errorf("%s %s (seed %d, steep %v) used %.0f%% of memory", c.Host, c.Job, seed, steep, 100*worst)
				}
				runs++
				by[i] += math.Log(float64(before)/float64(after)) / 20
				gain += math.Log(float64(before) / float64(after))
			}
		}
	}
	for i, c := range classes {
		t.Logf("%-5s %-10s x%.2f", c.Host, c.Job, math.Exp(by[i]))
	}
	if gain = math.Exp(gain / float64(runs)); gain < 1.05 {
		t.Errorf("speed x%.2f", gain)
	} else {
		t.Logf("mean speed x%.2f", gain)
	}
}

// 500 quick runs queued behind the front one, with 480 tasks live.
func BenchmarkPassNext(b *testing.B) {
	p := New(1000, 2000, time.Second)
	use := map[*Task]uint64{}
	for i := range 1000 {
		j := p.Add(Spec{Project: "p" + string(rune('a'+i%10)), Label: "a:" + string(rune('a'+i%50)), MemoryNeed: 2 * gib, Count: 1})
		if i < 50 {
			for k := range uint64(peakWindow) {
				j.label.add(sample{(k + 1) * 10 * mib, 0, j.MemoryNeed})
				j.label.walls.add(1)
			}
		}
		if i%25 < 12 {
			j.next, j.Running, j.warm = 1, 1, true
			x := &Task{attempt: attempt{1, 1}, Job: j, Started: start}
			p.Live[x] = struct{}{}
			use[x] = 200 * mib
		}
	}
	p.SetMemory(3*gib, true, use)
	b.Run("Next", func(b *testing.B) {
		for b.Loop() {
			p.sums = nil // as after a start or an exit
			p.Next(start)
		}
	})
	b.Run("SetMemory", func(b *testing.B) {
		for b.Loop() {
			p.SetMemory(3*gib, true, use)
		}
	})
}
