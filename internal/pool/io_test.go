package pool

import (
	"testing"
	"time"

	"github.com/shreeve/ripsaw/internal/pressure"
)

func TestIOPressureOnlyPacesParticipatingLabels(t *testing.T) {
	p := New(4, 0, tick)
	writer := Spec{Project: "app", Label: "app:writer", Count: 1}
	p.Add(writer)
	x := launch(t, p, start)
	p.Sample(start.Add(tick), map[*Task]time.Duration{x: 0})
	p.Sample(start.Add(2*tick), map[*Task]time.Duration{x: 0})
	another := p.Add(writer)
	p.Add(writer)
	hot := map[*Task]string{x: "write"}
	p.ObserveIO(start, hot)
	if p.JobBlocked(another) != "" {
		t.Fatal("one spike held a start")
	}
	p.ObserveIO(start, hot)
	if p.JobBlocked(another) != DiskWait || p.Next(start) != nil {
		t.Fatal("sustained stalls left admission open")
	}
	want(t, p, 4)
	check := p.Add(Spec{Project: "app", Label: "app:unit", Count: 1})
	if y := launch(t, p, start); y.Job != check {
		t.Fatal("unrelated work held")
	} else {
		p.Finish(y, 0, tick)
	}
	p.ObserveIO(start.Add(DiskTrial/2), hot)
	if p.Next(start.Add(DiskTrial-time.Nanosecond)) != nil {
		t.Fatal("yielded too early")
	}
	p.ObserveIO(start.Add(DiskTrial), hot)
	if y := launch(t, p, start.Add(DiskTrial)); y.Job != another || p.Next(start.Add(DiskTrial)) != nil {
		t.Fatal("expected one trial start")
	}
	want(t, p, 3)
	p.ObserveIO(start.Add(DiskTrial), nil)
	if p.Next(start.Add(DiskTrial)) == nil {
		t.Fatal("no immediate recovery with writer still alive")
	}
}

func TestIOHoldIsBoundedAndIndependent(t *testing.T) {
	p := New(2, 0, tick)
	spec := Spec{Project: "db", Label: "db:test", Count: 1}
	p.Add(spec)
	x := launch(t, p, start)
	hit := func() { p.ObserveIO(start, map[*Task]string{x: "write"}) }
	ready := p.Add(spec)
	hit()
	hit()
	if p.Next(start) != nil {
		t.Fatal("second launch despite pressure")
	}
	p.SetPressure(pressure.Critical)
	p.ObserveIO(start, nil)
	if p.Blocked() != "memory pressure" || p.JobBlocked(ready) != "" {
		t.Fatal("independent gates confused")
	}
	p.SetPressure(pressure.Normal)
	hit()
	hit()
	p.Sample(start.Add(tick), map[*Task]time.Duration{x: 3 * tick})
	hit()
	hit()
	if p.Next(start) != nil || p.Blocked() != "cpu" {
		t.Fatal("trial bypassed debt")
	}
	p.Finish(x, 0, 3*tick)
	if y := launch(t, p, start); y.Job != ready {
		t.Fatal("stalled after exit")
	}
}

func TestIOHoldReleasesOnLastContributingExit(t *testing.T) {
	p := New(6, 0, tick)
	spec := Spec{Project: "db", Label: "db:test", Count: 1}
	add := func() *Task { p.Add(spec); return launch(t, p, start) }
	a, b, c := add(), add(), add()
	hot := map[*Task]string{a: "write", b: "write"}
	p.ObserveIO(start, hot)
	p.ObserveIO(start, hot)
	j := p.Add(spec)
	p.Finish(a, 0, time.Millisecond)
	p.Finish(a, 0, time.Millisecond)
	if p.Next(start) != nil {
		t.Fatal("released despite another live writer")
	}
	p.Finish(b, 0, time.Millisecond)
	if p.JobBlocked(j) != "" || p.Next(start) == nil || c.Job.Running != 1 {
		t.Fatal("kept historical charge on a sleeper")
	}
}

func TestIORequiresSameLiveParticipant(t *testing.T) {
	p := New(4, 0, tick)
	spec := Spec{Project: "db", Label: "db:test", Count: 1}
	p.Add(spec)
	a := launch(t, p, start)
	p.Add(spec)
	b := launch(t, p, start)
	c := p.Add(spec)
	for i := 0; i < 8; i++ {
		p.ObserveIO(start, map[*Task]string{[]*Task{a, b}[i%2]: "write"})
		if p.JobBlocked(c) != "" {
			t.Fatal("joined unrelated I/O spikes")
		}
	}
}

func TestIODefersAdditionalBatchWorkerAndExpiresWithoutSamples(t *testing.T) {
	p := New(4, 0, tick)
	j := p.Add(Spec{Project: "db", Label: "db:test", Count: 6})
	a := launch(t, p, start)
	p.Sample(start.Add(tick), map[*Task]time.Duration{a: 0})
	p.Sample(start.Add(2*tick), map[*Task]time.Duration{a: 0})
	hot := map[*Task]string{a: "write"}
	t0 := start.Add(time.Second)
	p.ObserveIO(t0.Add(-time.Second/2), hot)
	p.ObserveIO(t0, hot)
	if p.JobBlocked(j) != DiskWait || p.Next(t0) != nil {
		t.Fatal("batch escaped pressure")
	}
	p.SetPressure(pressure.Critical)
	if p.JobBlocked(j) != "" || p.Blocked() != "memory pressure" {
		t.Fatal("claimed I/O under independent memory hold")
	}
	p.SetPressure(pressure.Normal)
	b := launch(t, p, t0.Add(DiskTrial))
	if p.Next(t0.Add(DiskTrial)) != nil {
		t.Fatal("burst after first trial")
	}
	p.Sample(t0.Add(DiskTrial+tick), map[*Task]time.Duration{a: 0, b: 0})
	if p.Next(t0.Add(DiskExpiry)) == nil {
		t.Fatal("expired meter blocked progress")
	}
	if since, _ := p.IOPacing(a); !since.IsZero() {
		t.Fatal("stale evidence")
	}
}

func TestIOStartsFreshAfterChangeOfDirection(t *testing.T) {
	p := New(4, 0, tick)
	spec := Spec{Project: "db", Label: "db:test", Count: 1}
	p.Add(spec)
	a := launch(t, p, start)
	b := p.Add(spec)
	for i := range 8 {
		p.ObserveIO(start.Add(time.Duration(i)*tick), map[*Task]string{a: []string{"read", "write"}[i%2]})
		if p.JobBlocked(b) != "" {
			t.Fatal("joined unrelated directions")
		}
	}
}
