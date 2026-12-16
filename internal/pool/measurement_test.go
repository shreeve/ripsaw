package pool

import (
	"testing"
	"time"

	"github.com/shreeve/ripsaw/internal/pressure"
)

func TestIOMeasurementWorkersKeepTheirSchedule(t *testing.T) {
	for _, solo := range []bool{false, true} {
		name := "observe"
		if solo {
			name = "solo"
		}
		t.Run(name, func(t *testing.T) {
			p := New(6, 0, tick)
			measured := p.Add(Spec{Project: "db", Label: "db:disk", Count: 3, Solo: solo})
			a := launch(t, p, start)
			p.Sample(start.Add(tick), map[*Task]time.Duration{a: 0})
			p.Sample(start.Add(2*tick), map[*Task]time.Duration{a: 0})
			var hot map[*Task]string
			if solo {
				hot = map[*Task]string{a: "write"}
			} // Observation alone never requests pacing.
			p.ObserveIO(start, hot)
			p.ObserveIO(start, hot)
			if got := p.JobBlocked(measured); got != "" {
				t.Fatalf("the meter changed the measured workload: %q", got)
			}
			b := launch(t, p, start.Add(2*tick))
			if b.Job != measured {
				t.Fatal("wrong job")
			}
			p.Sample(start.Add(3*tick), map[*Task]time.Duration{a: 0, b: 0})
			p.ObserveIO(start, hot)
			p.SetPressure(pressure.Critical)
			if p.Next(start.Add(3*tick)) != nil || p.Blocked() != "memory pressure" {
				t.Fatal("missed independent safety limit")
			}
			p.SetPressure(pressure.Normal)
			c := launch(t, p, start.Add(3*tick))
			if c.Job != measured {
				t.Fatal("worker mix changed")
			}
			other := p.Add(Spec{Project: "db", Label: "db:independent", Count: 1})
			if solo && p.Next(start.Add(3*tick)) != nil {
				t.Fatal("broke isolation")
			}
			for _, x := range []*Task{a, b, c} {
				p.Finish(x, 0, time.Millisecond)
			}
			if launch(t, p, start.Add(4*tick)).Job != other {
				t.Fatal("no release")
			}
		})
	}
}
