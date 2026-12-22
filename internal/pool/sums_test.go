package pool

import (
	"encoding/json"
	"fmt"
	"math"
	"math/rand/v2"
	"testing"
	"time"

	"github.com/shreeve/ripsaw/internal/pressure"
)

func sameSums(a, b *sums) bool {
	c := func(x, y float64) bool { return math.Abs(x-y) <= 1e-6*(1+math.Abs(x)) }
	return a.all.full == b.all.full && a.all.fixed == b.all.fixed && c(a.all.mean, b.all.mean) && c(a.all.sd, b.all.sd) && c(a.all.variance, b.all.variance) && a.clear == b.clear && a.spare == b.spare
}

// The cached reservations must equal a fresh sum after any operation.
func TestReservedCache(t *testing.T) {
	bad := map[string]int{}
	ops, pooledSeen, passedSeen := 0, 0, 0
	for seed := range uint64(100) {
		r := rand.New(rand.NewPCG(seed, 3))
		p := New(64, 200, time.Second)
		now := start
		for i := range 3 {
			j := p.Add(Spec{Label: fmt.Sprint("a:", i), Count: 1, MemoryNeed: 2 * gib})
			for range 60 {
				j.label.add(sample{uint64(r.Int64N(4 * gib)), 0, 4 * gib})
				j.label.walls.add(float64(1 + 40*(i%2)))
			}
			p.Cancel(j)
		}
		for range 600 {
			now = now.Add(time.Duration(r.IntN(900)) * time.Millisecond)
			op := ""
			var j *Job
			if len(p.Jobs) > 0 {
				j = p.Jobs[r.IntN(len(p.Jobs))]
			}
			var live *Task
			for x := range p.Live {
				live = x
				break
			}
			switch k := r.IntN(24); {
			case k < 2:
				op = "add"
				if len(p.Jobs) < 12 {
					s := Spec{Project: fmt.Sprint(r.IntN(3)), Label: fmt.Sprint("a:", r.IntN(3)), Count: 1 + r.IntN(60), MemoryNeed: uint64(1+r.IntN(4)) * gib, MemoryPinned: r.IntN(4) == 0, Retries: 1, Solo: r.IntN(15) == 0}
					if r.IntN(6) == 0 {
						s.Count, s.MemoryPinned, s.MemoryNeed = 1, true, uint64(20+r.IntN(20))*gib
					}
					if r.IntN(5) == 0 {
						s.DiskNeed, s.DiskDevice = gib, 1
					}
					p.Add(s)
				}
			case k < 10:
				op = "next"
				if x := p.Next(now); x != nil {
					x.Job.pending, x.Job.warm = 0, true
					x.Pending = false
					if x.passed {
						passedSeen++
					}
				}
			case k < 14:
				op = "finish"
				if live != nil {
					live.Saw(uint64(r.Int64N(4 * gib)))
					p.FinishAt(live, r.IntN(5)/4, 0, now)
				}
			case k < 16:
				op = "sample+memory"
				use, cpu, u := map[*Task]uint64{}, map[*Task]time.Duration{}, uint64(0)
				for x := range p.Live {
					use[x] = min(x.Memory+uint64(r.Int64N(gib)), 5*gib)
					u += use[x]
					cpu[x] = x.CPU
				}
				p.Sample(now, cpu)
				if r.IntN(3) > 0 {
					p.SetMemory(48*gib-min(48*gib, u), true, use)
				}
			case k == 16:
				op = "need"
				if j != nil {
					p.SetMemoryNeed(j, uint64(1+r.IntN(5))*gib, r.IntN(2) == 0)
				}
			case k == 17:
				op = "pressure"
				p.SetPressure([]pressure.Level{pressure.Normal, pressure.Critical, pressure.Warning, pressure.Unknown, pressure.Normal, pressure.Normal}[r.IntN(6)])
			case k == 18:
				op = "cancel"
				if j != nil && r.IntN(3) == 0 {
					p.Cancel(j)
				}
			case k == 19:
				op = "withdraw"
				if j != nil && r.IntN(3) == 0 {
					p.Withdraw(j)
				}
			case k == 20:
				op = "last"
				if j != nil {
					p.Last(j, r.IntN(30))
				}
			case k == 21:
				op = "configure"
				p.Configure(32+r.IntN(40), 100+r.IntN(100), time.Second)
				p.SetLabelLimit(fmt.Sprint("a:", r.IntN(3)), r.IntN(40))
			case k == 22:
				op = "space"
				p.SetSpace(map[uint64]uint64{1: uint64(r.IntN(8)) * gib})
				p.SetSpaceReserve(uint64(r.IntN(3)) * gib)
			case k == 23:
				op = "handover"
				if r.IntN(4) == 0 {
					var ts []*Task
					for x := range p.Live {
						ts = append(ts, x)
					}
					raw, _ := json.Marshal(p.Save(ts))
					var s Saved
					if err := json.Unmarshal(raw, &s); err != nil {
						t.Fatal(err)
					}
					q := New(64, 200, time.Second)
					if _, _, err := q.Restore(s); err != nil {
						t.Fatal(err)
					}
					p = q
				}
			}
			ops++
			if c := p.sums; c != nil {
				p.sums = nil
				f := p.reserved()
				if !sameSums(c, f) {
					bad[op]++
				}
				if f.all.mean > 0 {
					pooledSeen++
				}
			} else {
				p.reserved()
			}
			if !p.guarded && r.IntN(20) == 0 { // end the rest, or pooling would hardly occur
				p.poolAfter, p.pressed, p.sums = time.Time{}, false, nil
			}
		}
	}
	t.Logf("%d operations, %d with pooling, %d passes", ops, pooledSeen, passedSeen)
	if len(bad) > 0 || pooledSeen == 0 || passedSeen == 0 {
		t.Fatalf("stale after %v; pooled %d, passed %d", bad, pooledSeen, passedSeen)
	}
}
