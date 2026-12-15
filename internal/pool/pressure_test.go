package pool

import (
	"testing"
	"time"

	"github.com/shreeve/ripsaw/internal/pressure"
)

// An idle command stays live throughout. Only the memory reading changes.
func TestPressureHoldAndRecovery(t *testing.T) {
	for _, test := range []struct {
		name   string
		levels []pressure.Level
		block  bool
	}{
		{"normal", []pressure.Level{pressure.Normal}, false},
		{"warning", []pressure.Level{pressure.Warning}, false},
		{"critical", []pressure.Level{pressure.Critical}, true},
		{"critical then warning", []pressure.Level{pressure.Critical, pressure.Warning}, false},
		{"critical then unknown", []pressure.Level{pressure.Critical, pressure.Unknown}, true},
		{"high PSI", []pressure.Level{pressure.High}, true},
		{"high PSI then unknown", []pressure.Level{pressure.High, pressure.Unknown}, true},
		{"unavailable", []pressure.Level{pressure.Unknown}, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			p := New(1, 0, tick)
			p.Add(Spec{Project: "wait", Count: 1})
			sleeper := launch(t, p, start)
			at := start
			read := map[*Task]time.Duration{sleeper: 0}
			for i := 0; i < 2; i++ {
				at = at.Add(tick)
				p.Sample(at, read)
			}
			probe := p.Add(Spec{Project: "other", Count: 1})
			for i, l := range test.levels {
				p.SetPressure(l)
				if i < len(test.levels)-1 && p.Next(at) != nil {
					t.Fatal("launched during pressure")
				}
			}
			for i := 0; i < 4800; i++ {
				at = at.Add(tick)
				p.Sample(at, read)
				p.SetPressure(test.levels[len(test.levels)-1])
				want(t, p, 1)
				x := p.Next(at)
				if !test.block {
					if x == nil || x.Job != probe {
						t.Fatalf("eligible work stalled: %s", p.Blocked())
					}
					p.Finish(x, 0, time.Millisecond)
					if i < 4799 {
						probe = p.Add(Spec{Project: "other", Count: 1})
					}
				} else if x != nil || p.Blocked() == "" {
					t.Fatal("missing admission guard or explanation")
				}
			}
			p.SetPressure(pressure.Normal)
			if test.block && launch(t, p, at).Job != probe {
				t.Fatal("probe did not resume on recovery")
			}
			if _, ok := p.Live[sleeper]; !ok {
				t.Fatal("sleeper did not survive")
			}
		})
	}
}

func TestMemoryGuardAllowsOneFromEmpty(t *testing.T) {
	p := New(4, 0, tick)
	p.SetPressure(pressure.Critical)
	p.Add(Spec{Project: "a", Count: 1})
	p.Add(Spec{Project: "b", Count: 1})
	x := launch(t, p, start)
	if p.Next(start) != nil {
		t.Fatal("added concurrency under critical pressure")
	}
	p.Finish(x, 0, tick)
	y := launch(t, p, start)
	if y.Job == x.Job {
		t.Fatal("did not make progress at one task")
	}
}

func TestMemoryWarningExplainsOnlyAnOtherwiseEligibleStart(t *testing.T) {
	p := New(1, 0, tick)
	p.SetPressure(pressure.Warning)
	batch := p.Add(Spec{Project: "one", Count: 5})
	at := start
	totals := map[*Task]time.Duration{}
	for i := 0; i < 4; i++ {
		totals[launch(t, p, at)] = 0
		for k := 0; k < 2; k++ {
			at = at.Add(tick)
			p.Sample(at, totals)
		}
	}
	other := p.Add(Spec{Project: "two", Count: 1})
	if why := p.JobBlocked(batch); why != "live limit" {
		t.Fatalf("the batch cannot use its own sleepers even on recovery, held by %q", why)
	}
	if why := p.JobBlocked(other); why != "memory warning" {
		t.Fatalf("independent job held by %q", why)
	}
	// A sleeper wakes up without leaving the pool. Once the CPU is busy,
	// clearing the warning alone could no longer release the waiting job.
	for x := range totals {
		totals[x] = tick
		break
	}
	at = at.Add(tick)
	p.Sample(at, totals)
	if why := p.JobBlocked(other); why != "cpu" {
		t.Fatalf("a shortage of tokens is being attributed to %q", why)
	}
	for i := 0; i < 2; i++ {
		at = at.Add(tick)
		p.Sample(at, totals)
	}
	if why := p.JobBlocked(other); why != "memory warning" {
		t.Fatalf("warning lost on recovery from a CPU burst: %q", why)
	}
	p.SetPressure(pressure.Normal)
	if launch(t, p, at).Job != other {
		t.Fatal("restoring memory did not release the eligible job")
	}
}
