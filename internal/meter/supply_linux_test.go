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
	if s := supplyFrom(mem, vm(9000000, 100, 0), 0, t0); s.Known {
		t.Fatalf("no window has completed, got %+v", s)
	}
	if s := supplyFrom(mem, vm(9001000, 100, 0), 0, t0.Add(500*time.Millisecond)); s.Known {
		t.Fatalf("half a window is not a verdict, got %+v", s)
	}
	// pup 21:23: thousands of compaction stalls per second, a few pages of
	// scan and swap-in. That is not reclaim.
	s := supplyFrom(mem, vm(9002446, 104, 2), 0, t0.Add(time.Second))
	if !s.Known || s.Reclaiming || s.AvailablePct < 50 || s.AvailablePct > 51 {
		t.Fatalf("compaction with background noise: got %+v", s)
	}
	// The verdict holds within the next window.
	if s := supplyFrom(mem, vm(9003000, 5000, 2), 0, t0.Add(1500*time.Millisecond)); s.Reclaiming {
		t.Fatalf("verdict changed mid-window: got %+v", s)
	}
	// 4,896 pages scanned over one second is sustained reclaim.
	if s := supplyFrom(mem, vm(9003000, 5000, 2), 0, t0.Add(2*time.Second)); !s.Known || !s.Reclaiming {
		t.Fatalf("sustained scan: got %+v", s)
	}
	if s := supplyFrom([]byte("MemTotal: 10 kB\n"), vm(0, 5000, 2), 0, t0.Add(3*time.Second)); s.Known {
		t.Fatalf("missing MemAvailable: got %+v", s)
	}
}

// pup 12-19: ZFS keeps its cache (the ARC) outside MemAvailable, yet shrinks
// it to c_min when memory runs short, so that part is free for new work.
func TestAvailableCountsShrinkableARC(t *testing.T) {
	mem := []byte("MemTotal:       31930760 kB\nMemFree:         9000000 kB\nMemAvailable:   20997752 kB\n")
	arc := []byte("13 1 0x01 147 39984 1146425442 170166427377315\nname                            type data\nhits                            4    934823\nc_min                           4    1021788160\nsize                            4    7327170560\n")
	want := uint64(20997752)<<10 + 7327170560 - 1021788160
	if got, ok := availableFrom(mem, arc); !ok || got != want {
		t.Fatalf("with an ARC: got %d %v, want %d", got, ok, want)
	}
	if got, ok := availableFrom(mem, nil); !ok || got != 20997752<<10 {
		t.Fatalf("without ZFS: got %d %v", got, ok)
	}
	small := []byte("name type data\nc_min 4 1021788160\nsize 4 900000000\n")
	if got, ok := availableFrom(mem, small); !ok || got != 20997752<<10 {
		t.Fatalf("ARC below c_min: got %d %v", got, ok)
	}
	if _, ok := availableFrom([]byte("MemTotal: 10 kB\n"), arc); ok {
		t.Fatal("missing MemAvailable must be unknown")
	}

	reclaimed.Lock()
	reclaimed.ok, reclaimed.known = false, false
	reclaimed.Unlock()
	vm := []byte("pgscan_kswapd 10\npgscan_direct 0\npswpin 0\npswpout 0\n")
	t0 := time.Unix(5000, 0)
	supplyFrom(mem, vm, arcReclaimable(arc), t0)
	s := supplyFrom(mem, vm, arcReclaimable(arc), t0.Add(time.Second))
	if pct := 100 * float64(want>>10) / 31930760; !s.Known || s.AvailablePct < pct-0.01 || s.AvailablePct > pct+0.01 {
		t.Fatalf("supply share must count the shrinkable ARC: got %+v, want %.2f%%", s, pct)
	}
}

func TestHostMemoryFrom(t *testing.T) {
	mem := []byte("MemTotal:       32768000 kB\nMemFree:         1000000 kB\nMemAvailable:   20997752 kB\n")
	total, avail, ok := hostMemoryFrom(mem, nil)
	if !ok || total != 32768000<<10 || avail != 20997752<<10 {
		t.Fatal(total, avail, ok)
	}
	if _, _, ok := hostMemoryFrom([]byte("MemAvailable: 1 kB\n"), nil); ok {
		t.Fatal("no MemTotal accepted")
	}
}
