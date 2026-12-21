package meter

import "testing"

// A buffer freed after a spike is sized again by the next read, and a read
// that fills most of the buffer keeps it.
func TestProcessTableShrinks(t *testing.T) {
	first, err := processTable()
	if err != nil || len(first) == 0 {
		t.Fatal(err)
	}
	table.Lock()
	table.small = shrinkAfter - 1
	table.Unlock()
	if _, err := processTable(); err != nil {
		t.Fatal(err)
	}
	table.Lock()
	kept := table.kinfo != nil && table.small == 0
	releaseTable()
	table.Unlock()
	if !kept {
		t.Fatal("a buffer in use was freed")
	}
	again, err := processTable()
	if err != nil || len(again) == 0 || table.size == 0 {
		t.Fatal(err, len(again))
	}
}
