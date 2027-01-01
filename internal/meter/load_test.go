package meter

import "testing"

func TestLoadAverage(t *testing.T) {
	load := LoadAverage()
	if load == nil {
		t.Fatal("no load average")
	}
	for _, v := range load {
		if v < 0 || v != v {
			t.Fatal(*load)
		}
	}
}
