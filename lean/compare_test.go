//go:build lean

package lean_test

import (
	"bytes"
	"fmt"
	"io"
	"math"
	"os/exec"
	"testing"
	"time"

	"github.com/shreeve/ripsaw/internal/pool"
)

// A one-second sample turns each microsecond of CPU time into one
// millionth of a CPU. Exercise the real scheduler through its public API.
func TestAgainstLean(t *testing.T) {
	output, err := exec.Command("lake", "env", "lean", "--run", "Cases.lean").CombinedOutput()
	if err != nil {
		t.Fatalf("generate Lean cases: %v\n%s", err, output)
	}
	in := bytes.NewReader(output)
	allowed, held, recovered := 0, 0, 0
	for {
		var budget int
		var a, b, before, after, rebound, sustained int64
		n, err := fmt.Fscan(in, &budget, &a, &b, &before, &after, &rebound, &sustained)
		if n == 0 && err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("read Lean case %d: %v", allowed+held, err)
		}
		p := pool.New(budget, 0, time.Second)
		p.Add(pool.Spec{Project: "source", Count: 1})
		x := p.Next(time.Unix(1, 0))
		p.Sample(time.Unix(2, 0), map[*pool.Task]time.Duration{x: time.Duration(a) * time.Microsecond})
		total := time.Duration(a+b) * time.Microsecond
		now := time.Unix(3, 0)
		p.Sample(now, map[*pool.Task]time.Duration{x: total})
		check := func(want int64) {
			t.Helper()
			if got := int64(math.Round(p.Free() * 1_000_000)); got != want {
				t.Fatalf("budget %d, rates %d and %d: Go %d, Lean %d", budget, a, b, got, want)
			}
		}
		check(before)
		p.Add(pool.Spec{Project: "probe", Count: 1})
		y := p.Next(now)
		if (y != nil) != (before >= 1_000_000) {
			t.Fatalf("admission disagreement at budget %d, rates %d and %d", budget, a, b)
		}
		check(after)
		if y != nil {
			allowed++
			p.Finish(y, 0, 0)
			check(before)
		} else {
			held++
			// Keep the same command queued. A, B, A, B never has
			// two fitting readings if the first pair was blocked.
			// A final B should release it exactly when B fits.
			for _, step := range []struct{ rate, want int64 }{
				{a, rebound}, {b, before}, {b, sustained},
			} {
				now = now.Add(time.Second)
				total += time.Duration(step.rate) * time.Microsecond
				p.Sample(now, map[*pool.Task]time.Duration{x: total})
				check(step.want)
				z := p.Next(now)
				if (z != nil) != (step.want >= 1_000_000) {
					t.Fatalf("recovery disagreement at budget %d, rates %d and %d, time %d", budget, a, b, now.Unix())
				}
				if z != nil {
					recovered++
					check(step.want - 1_000_000)
					p.Finish(z, 0, 0)
					check(step.want)
				}
			}
		}
		p.Finish(x, 0, total)
		check(int64(budget) * 1_000_000)
	}
	if allowed == 0 || held == 0 || recovered == 0 || recovered >= held {
		t.Fatal("missing admission, hold, recovery or persistent hold cases")
	}
	t.Logf("%d admissions and %d holds agree with Lean, followed by %d recovery checks (%d reopened)", allowed, held, 3*held, recovered)
}
