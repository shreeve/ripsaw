//go:build lean

package lean_test

import (
	"bytes"
	"fmt"
	"io"
	"os/exec"
	"testing"

	"github.com/shreeve/ripsaw/internal/cgroup"
)

func TestCapacityAgainstLean(t *testing.T) {
	output, err := exec.Command("lake", "env", "lean", "--run", "CapacityCases.lean").CombinedOutput()
	if err != nil {
		t.Fatalf("generate capacity cases: %v\n%s", err, output)
	}
	in := bytes.NewReader(output)
	count := 0
	for {
		var slots, want int
		var quota, period uint64
		n, err := fmt.Fscan(in, &slots, &quota, &period, &want)
		if n == 0 && err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		got := cgroup.QuotaBudget(slots, quota, period)
		if got != want {
			t.Fatalf("bound %d, quota %d/%d: Go %d, Lean %d", slots, quota, period, got, want)
		}
		count++
	}
	if count != 350 {
		t.Fatalf("received %d quota cases", count)
	}
	t.Logf("%d quota cases agree with Lean", count)
}
