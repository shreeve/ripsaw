package meter

import "testing"

// The per-CPU readings behind the watch feed's cpu_ticks: an entry for
// every logical CPU the host reading counts, and cumulative.
func TestCPUTicks(t *testing.T) {
	busy, idle, err := CPUTicks()
	if err != nil {
		t.Fatal(err)
	}
	host := ReadHost()
	if len(busy) == 0 || len(busy) != len(idle) || len(busy) < host.cpus {
		t.Fatalf("got %d busy and %d idle entries, host has %d CPUs", len(busy), len(idle), host.cpus)
	}
	spin := 0
	for i := range 20_000_000 {
		spin += i
	}
	_ = spin
	busy2, idle2, err := CPUTicks()
	if err != nil {
		t.Fatal(err)
	}
	if len(busy2) != len(busy) {
		t.Fatalf("CPU count changed from %d to %d", len(busy), len(busy2))
	}
	for i := range busy {
		if busy2[i] < busy[i] || idle2[i] < idle[i] {
			t.Fatalf("CPU %d went back: busy %d to %d, idle %d to %d", i, busy[i], busy2[i], idle[i], idle2[i])
		}
	}
}
