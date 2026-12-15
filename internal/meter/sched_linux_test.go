package meter

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestSchedstat(t *testing.T) {
	a := schedstat("90000000 5500000 17\n", 29)
	if a.start != 29 || a.cpu != 90*time.Millisecond || a.runnable != 95500*time.Microsecond {
		t.Fatal(a)
	}
	for _, bad := range []string{"", "0 0 0", "100 2", "1234 a 1", "1 0 -2", "9223372036854775807 1 0", "-100 5 2"} {
		if schedstat(bad, 1) != (activity{}) {
			t.Errorf("accepted %q", bad)
		}
	}
	p := t.TempDir()
	stat := "174 (a b) c) R " + strings.Repeat("0 ", 18) + "29 7\n"
	if err := os.WriteFile(filepath.Join(p, "stat"), []byte(stat), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(p, "schedstat"), []byte("90000000 5500000 17\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if got := threadActivity(p); got != a {
		t.Fatalf("wrong start time or thread counters %+v", got)
	}
}

func TestConcurrentStatusProbes(t *testing.T) {
	probe := NewProbe()
	members := []int{os.Getpid()}
	if d := probe(members); d != nil {
		t.Fatal("reported an interval without a baseline")
	}
	time.Sleep(120 * time.Millisecond)
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if d := probe(members); d != nil && (d.Source != "schedstat" || d.Waiting < 0 || d.Runnable < d.Waiting || d.IntervalMS < 100) {
				t.Errorf("bad estimate %+v", d)
			}
		}()
	}
	wg.Wait()
}
