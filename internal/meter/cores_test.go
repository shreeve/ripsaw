package meter

import (
	"slices"
	"testing"
)

// The kinds of core behind the heatmap's rows: a host with more than one
// places every logical CPU in exactly one of them.
func TestCoreClasses(t *testing.T) {
	classes := CoreClasses()
	busy, _, err := CPUTicks()
	if err != nil {
		t.Fatal(err)
	}
	var cpus []int
	for _, c := range classes {
		if c.Name == "" || c.Physical < 1 || c.Logical < c.Physical || c.CPUs != nil && len(c.CPUs) != c.Logical {
			t.Errorf("class %+v", c)
		}
		cpus = append(cpus, c.CPUs...)
	}
	slices.Sort(cpus)
	if len(slices.Compact(slices.Clone(cpus))) != len(cpus) || len(cpus) > 0 && cpus[len(cpus)-1] >= len(busy) {
		t.Fatalf("CPUs %v of %d in %+v", cpus, len(busy), classes)
	}
	t.Logf("%+v", classes)
}
