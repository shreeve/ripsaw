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
	// Resident pages follow the virtual size.
	if bytes, ok := rss(raw + " 25"); !ok || bytes != 25*pageSize {
		t.Fatal(bytes, ok)
	}
	if _, ok := rss(raw); ok {
		t.Fatal("read a missing resident size")
	}
}
