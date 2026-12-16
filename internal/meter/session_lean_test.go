//go:build lean

package meter

import (
	"bytes"
	"fmt"
	"io"
	"os/exec"
	"testing"
	"time"
)

func TestSessionAgainstLean(t *testing.T) {
	cmd := exec.Command("lake", "env", "lean", "--run", "SessionCases.lean")
	cmd.Dir = "../../lean"
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("generate session cases: %v\n%s", err, output)
	}
	in := bytes.NewReader(output)
	count := 0
	for {
		var prior, carry, pending, raw, self, want, wantCarry, wantPending int64
		var usable bool
		n, err := fmt.Fscan(in, &prior, &carry, &pending, &raw, &self, &want, &wantCarry, &wantPending, &usable)
		if n == 0 && err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		s := Session{total: time.Duration(prior), carried: time.Duration(carry), pending: time.Duration(pending)}
		value, ok := s.reconcile(time.Duration(raw), time.Duration(self))
		if int64(s.total) != want || int64(s.carried) != wantCarry || int64(s.pending) != wantPending ||
			ok != usable || ok && value != s.total || (s.Rebases == 1) != (wantCarry > carry) {
			t.Fatalf("input (%d, %d, %d) raw=%d direct=%d: got %+v usable=%t, Lean (%d, %d, %d) usable=%t",
				prior, carry, pending, raw, self, s, ok, want, wantCarry, wantPending, usable)
		}
		count++
	}
	if count != 1080 {
		t.Fatalf("received %d session cases", count)
	}
	t.Logf("%d session counter cases agree with Lean", count)
}
