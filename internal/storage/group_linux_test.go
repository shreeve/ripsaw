package storage

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLiveHostTotalsAndProcessFallback(t *testing.T) {
	s := Host()
	if s.FullUS == nil {
		t.Skip("host PSI unavailable")
	}
	if s.Duration < 0 || s.Duration > time.Second {
		t.Errorf("suspicious elapsed %v", s.Duration)
	}
	dir := t.TempDir()
	put := func(name, value string) {
		if e := os.WriteFile(filepath.Join(dir, name), []byte(value), 0600); e != nil {
			t.Fatal(e)
		}
	}
	put("cgroup.procs", fmt.Sprintln(os.Getpid()))
	if g := Group(dir, 9); g.WaitUS != nil || len(g.Members) > 0 {
		t.Error("missing PSI")
	}
	put("io.pressure", "some avg10=0.00 total=250000\nfull avg10=0.00 total=220000\n")
	g := Group(dir, 9)
	if g.WaitUS == nil || *g.WaitUS != 250000 || len(g.Members) != 1 || g.Members[os.Getpid()].Start == 0 {
		t.Fatalf("process fallback %#v", g)
	}
	put("cgroup.procs", strings.Repeat("1\n", 513))
	if g := Group(dir, 9); len(g.Members) > 0 {
		t.Error("overlarge scan")
	}
	put("io.stat", "1:3 rbytes=1200 wbytes=3000\n")
	g = Group(dir, 9)
	if g.Bytes == nil || g.Bytes.Write != 3000 || g.Bytes.Read != 1200 || len(g.Members) > 0 {
		t.Errorf("direct group %#v", g)
	}
	if g := Group(dir, 0); g.Bytes != nil || g.WaitUS != nil {
		t.Error("absent identity")
	}
}
