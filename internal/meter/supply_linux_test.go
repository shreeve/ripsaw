package meter

import (
	"fmt"
	"testing"
	"time"
)

func TestSupplySeparatesReclaimFromCompaction(t *testing.T) {
	reclaimed.Lock()
	reclaimed.ok, reclaimed.known = false, false
	reclaimed.Unlock()
	mem := []byte("MemTotal:       31930760 kB\nMemFree:        17000000 kB\nMemAvailable:   16197040 kB\n")
	vm := func(stall, scan, swapin int) []byte {
		return []byte(fmt.Sprintf("compact_stall %d\npgscan_kswapd 10\npgscan_direct %d\npswpin %d\npswpout 0\nallocstall_movable %d\n", stall, scan, swapin, stall/3))
	}
	t0 := time.Unix(1000, 0)
	if s := supplyFrom(mem, vm(9000000, 100, 0), t0); s.Known {
		t.Fatalf("no window has completed, got %+v", s)
	}
	if s := supplyFrom(mem, vm(9001000, 100, 0), t0.Add(500*time.Millisecond)); s.Known {
		t.Fatalf("half a window is not a verdict, got %+v", s)
	}
	// pup 21:23: thousands of compaction stalls per second, a few pages of
	// scan and swap-in. That is not reclaim.
	s := supplyFrom(mem, vm(9002446, 104, 2), t0.Add(time.Second))
	if !s.Known || s.Reclaiming || s.AvailablePct < 50 || s.AvailablePct > 51 {
		t.Fatalf("compaction with background noise: got %+v", s)
	}
	// The verdict holds within the next window.
	if s := supplyFrom(mem, vm(9003000, 5000, 2), t0.Add(1500*time.Millisecond)); s.Reclaiming {
		t.Fatalf("verdict changed mid-window: got %+v", s)
	}
	// 4,896 pages scanned over one second is sustained reclaim.
	if s := supplyFrom(mem, vm(9003000, 5000, 2), t0.Add(2*time.Second)); !s.Known || !s.Reclaiming {
		t.Fatalf("sustained scan: got %+v", s)
	}
	if s := supplyFrom([]byte("MemTotal: 10 kB\n"), vm(0, 5000, 2), t0.Add(3*time.Second)); s.Known {
		t.Fatalf("missing MemAvailable: got %+v", s)
	}
}
