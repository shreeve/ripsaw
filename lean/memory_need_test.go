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

// Start live tasks of their own jobs, read their use and free memory, then
// compare the hold on a waiting job, the dispatch and the reservation.
func TestMemoryNeedAgainstLean(t *testing.T) {
	data, err := exec.Command("lake", "env", "lean", "--run", "MemoryNeedCases.lean").CombinedOutput()
	if err != nil {
		t.Fatalf("generate memory need cases: %v\n%s", err, data)
	}
	const gib = 1 << 30
	in := bytes.NewReader(data)
	count, held := 0, 0
	for {
		var live, need, free, reserved uint64
		var cells [4]uint64
		var behind, known, hold bool
		n, err := fmt.Fscan(in, &live, &cells[0], &cells[1], &cells[2], &cells[3], &need, &behind, &known, &free, &reserved, &hold)
		if n == 0 && err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("read memory need case %d: %v", count, err)
		}
		p := pool.New(8, 8, time.Second)
		now := time.Unix(1, 0)
		use := map[*pool.Task]uint64{}
		for i := range live {
			p.Add(pool.Spec{Project: fmt.Sprint("live", i), Count: 1, MemoryNeed: cells[2*i] * gib})
			x := p.Next(now)
			if x == nil {
				t.Fatal("could not establish initial occupancy")
			}
			use[x] = cells[2*i+1] * gib
		}
		// Added first, so it is first among equally served jobs.
		var big *pool.Job
		if behind {
			big = p.Add(pool.Spec{Project: "big", Count: 1, MemoryNeed: 64 * gib})
		}
		j := p.Add(pool.Spec{Project: "cand", Count: 1, MemoryNeed: need * gib})
		p.SetMemory(free*gib, known, use)
		desc := fmt.Sprintf("tasks %v of %d, need %d, behind %t, free %d known %t", cells, live, need, behind, free, known)
		if big != nil && known && live > 0 && p.JobBlocked(big) != pool.MemoryNeed {
			t.Fatalf("%s: the large job was not held: %q", desc, p.JobBlocked(big))
		}
		want := ""
		if hold {
			want = pool.MemoryNeed
			held++
		}
		if got := p.JobBlocked(j); got != want || p.ReservedMemory() != reserved*gib {
			t.Fatalf("%s: got %q reserved %d, want %q reserved %d", desc, got, p.ReservedMemory()/gib, want, reserved)
		}
		x := p.Next(now)
		if (x == nil) != hold {
			t.Fatalf("%s: incorrect dispatch %v", desc, x)
		}
		// The new task sets aside its whole need, and the gate kept the
		// reservation and margin within the reading.
		if x != nil && x.Job == j {
			after := p.ReservedMemory()
			if after != (reserved+need)*gib || (need > 0 && known && live > 0 && free*gib < after+pool.MemoryMargin) {
				t.Fatalf("%s: reserved %d after the start", desc, after/gib)
			}
		}
		count++
	}
	if count != 7280 {
		t.Fatalf("received %d memory need cases", count)
	}
	t.Logf("%d memory need cases agree with Lean, %d held", count, held)
}
