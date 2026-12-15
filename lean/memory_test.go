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

// Establish live, independently submitted sleepers with a full CPU balance.
// Then compare guard history and dispatch with the same sequence in Lean.
func TestMemoryAgainstLean(t *testing.T) {
	output, err := exec.Command("lake", "env", "lean", "--run", "MemoryCases.lean").CombinedOutput()
	if err != nil {
		t.Fatalf("generate memory cases: %v\n%s", err, output)
	}
	in := bytes.NewReader(output)
	allowed, held := 0, 0
	for {
		var budget, limit, live int
		var a, b, c string
		var guard, start bool
		n, err := fmt.Fscan(in, &budget, &limit, &live, &a, &b, &c, &guard, &start)
		if n == 0 && err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("read memory case %d: %v", allowed+held, err)
		}
		p := pool.New(budget, limit, time.Second)
		p.SetPressure(pressure.Normal)
		now := time.Unix(1, 0)
		read := make(map[*pool.Task]time.Duration)
		for i := 0; i < live; i++ {
			p.Add(pool.Spec{Project: "sleep", Count: 1})
			task := p.Next(now)
			if task == nil {
				t.Fatalf("failed to create sleeper %d of %d, budget %d limit %d", i+1, live, budget, limit)
			}
			read[task] = 0
			for j := 0; j < 2; j++ {
				now = now.Add(time.Second)
				p.Sample(now, read)
			}
		}
		for _, s := range []string{a, b, c} {
			p.SetPressure(pressure.Level(s))
		}
		p.Add(pool.Spec{Project: "probe", Count: 1})
		if p.Free() != float64(budget) {
			t.Fatal("memory reading changed CPU balance")
		}
		got := p.Next(now) != nil
		if got != start || p.Guarded() != guard {
			t.Fatalf("budget %d, limit %d, live %d, readings %s/%s/%s: guard/start Go %v/%v Lean %v/%v",
				budget, limit, live, a, b, c, p.Guarded(), got, guard, start)
		}
		if got {
			allowed++
		} else {
			held++
		}
	}
	const want = (6 + 11 + 4) * 5 * 5 * 5
	if allowed+held != want || held == 0 || allowed == 0 {
		t.Fatalf("expected %d cases spanning starts and holds, got %d and %d", want, allowed, held)
	}
	t.Logf("%d admissions and %d holds agree with Lean's memory model", allowed, held)
}
