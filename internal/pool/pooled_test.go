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
	w := &profile{}
	for _, v := range mixed(100) {
		w.add(sample{peak: v})
	}
	if mean, _, ok := w.expect(learnKey{}, 0); !ok || math.Abs(mean/gib-1.4) > .01 {
		t.Fatal(mean/gib, ok)
	}
	if mean, _, ok := w.expect(learnKey{}, gib+1); !ok || math.Abs(mean/gib-3) > .01 {
		t.Fatal(mean/gib, ok)
	}
	if _, _, ok := w.expect(learnKey{}, 3*gib+1); ok {
		t.Fatal("expected a peak past every one on record")
	}
	// The newest peaks alone count when they are larger.
	for range poolRecent {
		w.add(sample{peak: 3 * gib})
	}
	if mean, _, _ := w.expect(learnKey{}, 0); math.Abs(mean/gib-3) > .01 {
		t.Fatal("kept to the past:", mean/gib)
	}
	few := &profile{}
	for range poolSamples - 1 {
		few.add(sample{peak: gib})
	}
	if _, _, ok := few.expect(learnKey{}, 0); ok {
		t.Fatal("pooled from too few peaks")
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
	if !p.pooling() {
		t.Fatal("never pooling again")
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

// Under an endless stream of quick tasks the front run starts about one
// quick task after memory allows it.
func TestPassNeverStarves(t *testing.T) {
	p := New(100, 200, tick)
	p.Add(Spec{Project: "a", Label: "a:long", Count: 1, MemoryNeed: 10 * gib})
	hog := startMeasured(t, p, start)
	build := p.Add(Spec{Project: "b", Label: "b:build", Count: 1, MemoryNeed: 12 * gib})
	unit := p.Add(Spec{Project: "c", Label: "c:unit", Count: 100000, MemoryNeed: gib})
	teach(unit, 5*time.Second, gib, gib, gib, gib, gib)
	const total, hogEnds, quick = 20 * gib, 60, 5
	passed := 0
	for s := range 120 {
		now := start.Add(time.Duration(s) * time.Second)
		if s == hogEnds {
			p.Finish(hog, 0, tick)
		}
		use, used := map[*Task]uint64{}, uint64(0)
		for x := range p.Live {
			if x != hog && now.Sub(x.Started) >= quick*time.Second {
				p.Finish(x, 0, tick)
				continue
			}
			use[x] = x.Job.MemoryNeed
			used += use[x]
		}
		p.SetMemory(total-used, true, use)
		for x := p.Next(now); x != nil; x = p.Next(now) {
			if x.Job == build {
				if s < hogEnds || s > hogEnds+quick+1 || passed < 50 {
					t.Fatalf("build started at %d s after %d passes", s, passed)
				}
				return
			}
			passed++
			unit.warm, unit.pending = true, 0
		}
	}
	t.Fatal("the build starved")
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
	for seed := range uint64(10) {
		for i, c := range classes {
			replay := func(pooled, steep bool) (seconds int, worst float64) {
				r := rand.New(rand.NewPCG(uint64(i), seed))
				p := New(c.CPUs, 0, time.Second)
				j := p.Add(Spec{Label: c.Job, Count: 300, MemoryNeed: c.Need * mib})
				for _, v := range c.Peaks[:headStart] {
					teach(j, time.Minute, v*mib)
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
				gain += math.Log(float64(before) / float64(after))
			}
		}
	}
	if gain = math.Exp(gain / float64(runs)); gain < 1.05 {
		t.Errorf("speed x%.2f", gain)
	} else {
		t.Logf("mean speed x%.2f", gain)
	}
}

func BenchmarkPooledBlocked(b *testing.B) {
	p := New(400, 1000, tick)
	j := p.Add(Spec{Label: "a:b", Count: 1000, MemoryNeed: 4 * gib})
	teach(j, time.Minute, mixed(peakWindow)...)
	for i := range 96 {
		p.Live[&Task{attempt: attempt{i + 1, 1}, Job: j, Memory: gib / 2}] = struct{}{}
	}
	p.SetMemory(10*gib, true, nil)
	for b.Loop() {
		p.memoryBlock(j)
	}
}
