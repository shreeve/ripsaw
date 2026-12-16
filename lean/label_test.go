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

func TestLabelLimitAgainstLean(t *testing.T) {
	data, err := exec.Command("lake", "env", "lean", "--run", "LabelCases.lean").CombinedOutput()
	if err != nil {
		t.Fatalf("generate label cases: %v\n%s", err, data)
	}
	in := bytes.NewReader(data)
	count := 0
	for {
		var a, b, c, live, before, after int
		var open, released bool
		n, err := fmt.Fscan(in, &a, &b, &c, &live, &before, &open, &after, &released)
		if n == 0 && err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		p := pool.New(8, 8, time.Second)
		now := time.Unix(1, 0)
		add := func(cap int) *pool.Job {
			return p.Add(pool.Spec{Project: "app", Label: "app:unit", MaxLabel: cap, Count: 1})
		}
		for i := 0; i < live; i++ {
			add(0)
			if p.Next(now) == nil {
				t.Fatal("could not establish initial occupancy")
			}
		}
		j := add(a)
		middle := add(b)
		add(c)
		check := func(limit int, allowed bool) {
			t.Helper()
			if p.LabelLimit(j.Label) != limit || (p.JobBlocked(j) == "") != allowed || p.Free() != float64(8-live) {
				t.Fatalf("limits %d %d %d, live %d: got %d %q balance %g, want %d open=%t",
					a, b, c, live, p.LabelLimit(j.Label), p.JobBlocked(j), p.Free(), limit, allowed)
			}
		}
		check(before, open)
		p.Cancel(middle)
		check(after, released)
		if (p.Next(now) != nil) != released {
			t.Fatalf("incorrect dispatch with limits %d and %d at occupancy %d", a, c, live)
		}
		count++
	}
	if count != 750 {
		t.Fatalf("received %d label cases", count)
	}
	t.Logf("%d label cases agree with Lean before and after cancellation", count)
}
