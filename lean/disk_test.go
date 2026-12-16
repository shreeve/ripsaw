//go:build lean

package lean_test

import (
	"bytes"
	"fmt"
	"io"
	"os/exec"
	"testing"
	"time"

	"github.com/shreeve/ripsaw/internal/pool"
	"github.com/shreeve/ripsaw/internal/pressure"
)

func TestDiskAgainstLean(t *testing.T) {
	data, err := exec.Command("lake", "env", "lean", "--run", "DiskCases.lean").CombinedOutput()
	if err != nil {
		t.Fatalf("disk cases: %v\n%s", err, data)
	}
	in := bytes.NewReader(data)
	count, holds := 0, 0
	for {
		var auto, solo, same, trial, guarded, held, allowed bool
		var phase, ms int
		n, err := fmt.Fscan(in, &auto, &solo, &same, &phase, &trial, &guarded, &ms, &held, &allowed)
		if n == 0 && err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		now := time.Unix(100, 0)
		p := pool.New(6, 12, 100*time.Millisecond)
		spec := pool.Spec{Project: "bench", Label: "bench:io", Count: 1, Solo: solo}
		if solo {
			spec.Count = 3
		}
		j := p.Add(spec)
		a := p.Next(now.Add(-time.Second))
		p.Sample(now.Add(-900*time.Millisecond), map[*pool.Task]time.Duration{a: 0})
		p.Sample(now.Add(-800*time.Millisecond), map[*pool.Task]time.Duration{a: 0})
		signal := func(at time.Time, dir string) {
			var active map[*pool.Task]string
			if auto && dir != "" {
				active = map[*pool.Task]string{a: dir}
			}
			p.ObserveIO(at, active)
		}
		if phase >= 2 {
			signal(now.Add(-500*time.Millisecond), "write")
		}
		switch phase {
		case 0:
			signal(now, "")
		case 2:
			signal(now, "read")
		default:
			signal(now, "write")
		}
		if phase == 4 {
			signal(now, "")
		}
		if phase == 5 {
			p.Finish(a, 0, time.Millisecond)
		}
		if trial {
			if !solo {
				p.Add(spec)
			}
			b := p.Next(now.Add(time.Second))
			if b == nil {
				t.Fatalf("case %d missed trial", count)
			}
			p.Finish(b, 0, time.Millisecond)
		}
		if !solo {
			if !same {
				spec.Label = "bench:other"
			}
			j = p.Add(spec)
		}
		if guarded {
			p.SetPressure(pressure.Critical)
		}
		when := now.Add(time.Duration(ms) * time.Millisecond)
		p.AdvanceIO(when)
		why := p.JobBlocked(j)
		x := p.Next(when)
		if (why == pool.DiskWait) != held || (x != nil) != allowed || x != nil && x.Job != j {
			t.Fatalf("auto=%t solo=%t same=%t phase=%d trial=%t guarded=%t age=%d want disk=%t allow=%t got %q started=%t", auto, solo, same, phase, trial, guarded, ms, held, allowed, why, x != nil)
		}
		if held {
			holds++
		}
		count++
	}
	if count != 1080 || holds == 0 {
		t.Fatalf("received %d cases, %d holds", count, holds)
	}
	t.Logf("%d disk cases agree with Lean, including %d holds", count, holds)
}
