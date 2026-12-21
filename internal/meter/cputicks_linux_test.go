package meter

import (
	"slices"
	"testing"
)

// An offline CPU is missing from /proc/stat. The entries stay by CPU
// number, the offline one reading 0 and 0, so a viewer pairs them by
// position and the array keeps its shape.
func TestCPUTicksOfflineCPU(t *testing.T) {
	stat := "cpu  30 0 30 300 10 0 0 0 0 0\n" +
		"cpu0 10 0 10 100 5 0 0 0 0 0\n" +
		"cpu2 20 0 20 200 5 1 1 1 0 0\n" +
		"intr 1 2 3\n"
	busy, idle, err := cpuTicks(stat)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(busy, []uint64{20, 0, 43}) || !slices.Equal(idle, []uint64{105, 0, 205}) {
		t.Fatal(busy, idle)
	}
	if _, _, err := cpuTicks("cpu  1 1 1 1 1 1 1 1\ncpu1 1 1 1 1 1 1 1 1\ncpu0 1 1 1 1 1 1 1 1\n"); err == nil {
		t.Fatal("CPUs out of order accepted")
	}
}
