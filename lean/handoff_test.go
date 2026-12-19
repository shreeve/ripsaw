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
)

func TestHandoffAgainstLean(t *testing.T) {
	data, err := exec.Command("lake", "env", "lean", "--run", "HandoffCases.lean").CombinedOutput()
	if err != nil {
		t.Fatalf("generate handoff cases: %v\n%s", err, data)
	}
	in := bytes.NewReader(data)
	count := 0
	for {
		var jobs, withdrawn, started, live, owed int
		var allowed bool
		n, err := fmt.Fscan(in, &jobs, &withdrawn, &started, &live, &owed, &allowed)
		if n == 0 && err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		now := time.Unix(1, 0)
		p := pool.New(22, 22, time.Second)
		p.SetSoloGap(0) // the model covers the turns, not the interlude
		solo := pool.Spec{Project: "timer", Solo: true, Count: 1}
		ordinary := pool.Spec{Project: "tests", Count: 2}
		p.Add(solo)
		first := p.Next(now)
		next := p.Add(solo)
		var waiting []*pool.Job
		for i := 0; i < jobs; i++ {
			waiting = append(waiting, p.Add(ordinary))
		}
		p.Finish(first, 0, time.Millisecond)
		later := p.Add(pool.Spec{Project: "later", Count: 1, Weight: 100})
		for _, job := range waiting[:withdrawn] {
			p.Cancel(job)
		}
		for i := 0; i < started; i++ {
			x := p.Next(now)
			if x == nil || x.Job != waiting[i+withdrawn] {
				t.Fatalf("case %d: wrong start %d", count, i)
			}
			if i >= live {
				p.Finish(x, 0, time.Millisecond)
			}
		}
		if p.Turns() != owed || (p.JobBlocked(next) == "") != allowed {
			t.Fatalf("jobs=%d cancelled=%d started=%d live=%d, got %d turns and hold %q, want %d turns and allowed=%t", jobs, withdrawn, started, live, p.Turns(), p.JobBlocked(next), owed, allowed)
		}
		x := p.Next(now)
		if (x != nil && x.Job == next) != allowed || (x != nil && x.Job == later) || (x == nil) != (owed == 0 && !allowed) {
			t.Fatalf("case %d: incorrect dispatch, turns=%d allowed=%t", count, owed, allowed)
		}
		count++
	}
	if count != 1820 {
		t.Fatalf("received %d handoff cases", count)
	}
	t.Logf("%d solo handoffs agree with Lean", count)
}
