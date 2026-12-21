package meter

import (
	"os"
	"testing"
)

// One sample's scan: the process table, membership and each member's
// counters. On an M-series Mac with about 1,100 processes: 0.10 ms
// (v0.5.2), against 0.14 ms for the session-only scan of v0.5.1.
func BenchmarkReadScan(b *testing.B) {
	roots := []int{os.Getpid(), os.Getppid()}
	b.ReportAllocs()
	for b.Loop() {
		if _, err := Read(roots); err != nil {
			b.Fatal(err)
		}
	}
}
