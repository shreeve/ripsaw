package main

import (
	"strings"
	"testing"
)

// A slice of a larger batch keeps the global meaning of RIPSAW_INDEX and
// RIPSAW_COUNT, so a fanned-out task does the same work wherever it runs.
func TestIndexBase(t *testing.T) {
	startPool(t, 1)
	out := check(t, 0, "run", "-n", "3", "--index-base", "10", "--count-total", "40", "--", "sh", "-c", `echo "$RIPSAW_INDEX/$RIPSAW_COUNT"`)
	if out != "11/40\n12/40\n13/40\n" {
		t.Fatal(out)
	}
	if out = check(t, 0, "run", "-n", "2", "--index-base", "3", "--", "sh", "-c", `echo "$RIPSAW_INDEX/$RIPSAW_COUNT"`); out != "4/5\n5/5\n" {
		t.Fatal("count defaults to base + n:", out)
	}
	if out = check(t, 0, "run", "--detach", "--index-base", "7", "--count-total", "9", "--", "sh", "-c", `echo "$RIPSAW_INDEX/$RIPSAW_COUNT"`); out == "" {
		t.Fatal("no output directory")
	}
	for _, bad := range [][]string{{"--count-total", "2", "-n", "3"}, {"--index-base", "-1"}, {"--index-base", "5", "--count-total", "6", "-n", "2"}} {
		if msg := check(t, 2, append(append([]string{"run"}, bad...), "--", "true")...); !strings.Contains(msg, "index") {
			t.Errorf("%q: %s", bad, msg)
		}
	}
}
