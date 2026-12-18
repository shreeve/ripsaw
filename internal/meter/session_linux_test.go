package meter

import (
	"strings"
	"testing"
	"time"
)

func TestSessionStat(t *testing.T) {
	raw := "17 (job ) name\n) S 1 17 44 0 0 0 0 0 0 0 3 4 5 6 0 0 0 0 777 0"
	sid, cpu, ok := stat(raw)
	unit := time.Second / time.Duration(ticks)
	if !ok || sid != 44 || cpu != (usage{start: 777, self: 7 * unit, children: 11 * unit}) {
		t.Fatal(sid, cpu, ok)
	}
	for _, invalid := range []string{
		strings.Split(raw, " 777")[0], strings.Replace(raw, "777", "bad", 1),
		strings.Replace(raw, " 5 ", " -5 ", 1),
	} {
		if _, _, ok := stat(invalid); ok {
			t.Fatalf("accepted %q", invalid)
		}
	}
	// statm: size, resident, shared. Shared pages are not counted.
	if bytes, ok := anonymous("900 25 5 3 0 40 0\n"); !ok || bytes != 20*pageSize {
		t.Fatal(bytes, ok)
	}
	if bytes, ok := anonymous("900 5 25"); !ok || bytes != 0 {
		t.Fatal(bytes, ok)
	}
	if _, ok := anonymous("900 x"); ok {
		t.Fatal("read a malformed statm")
	}
}
