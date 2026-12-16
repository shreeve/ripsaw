package storage

import "testing"

func linux(n uint64) Snapshot {
	s := single(n)
	s.Devices = nil
	s.FullUS = number64(1_000 + 60_000*n)
	s.Tasks = map[int]Task{
		1: {Identity: 44, Bytes: &Amount{Write: n << 20}, WaitUS: number64(82_000 * n)},
		2: {Identity: 55, Bytes: &Amount{Read: n << 20}, WaitUS: number64(82_000 * n)},
		3: {Identity: 66, Bytes: &Amount{}, WaitUS: number64(212_000 * n)},
		4: {Identity: 77, Bytes: &Amount{Write: 40 * n << 20}, WaitUS: number64(1_000 * n)},
	}
	return s
}
func TestPSIRequiresFreshBytesAndWait(t *testing.T) {
	a, b := linux(0), linux(1)
	var d Detector
	d.Observe(a)
	w, e := d.Observe(b)
	if w == nil || w.FullPct != 12 || len(e) != 2 || e[1].Direction != "write" || e[2].Direction != "read" {
		t.Fatalf("evidence = %#v", w)
	}
	*b.FullUS = 50000
	if w := Compare(a, b); w == nil || w.WaitPct[1] != 0 {
		t.Error("no host pressure")
	}
	*b.FullUS = 502000
	if w := Compare(a, b); w != nil {
		t.Error("impossible host percentage")
	}
	*b.FullUS = 100
	if Compare(a, b) != nil {
		t.Error("host reset")
	}
	b = linux(1)
	*b.Tasks[1].WaitUS = 2_000_000
	if w := Compare(a, b); w != nil && w.WaitPct[1] != 0 {
		t.Error("impossible group stall duration")
	}
	b = linux(1)
	b.Tasks[1] = Task{Identity: 44, Bytes: &Amount{Write: 2 << 20}}
	if w := Compare(a, b); w == nil || w.WaitPct[1] != 0 {
		t.Error("missing wait")
	}
	b = linux(1)
	b.Tasks[1] = Task{Identity: 44, WaitUS: number64(240000)}
	if w := Compare(a, b); w == nil || w.WaitPct[1] != 0 {
		t.Error("missing bytes")
	}
}
func TestIOParsers(t *testing.T) {
	b := []byte("some avg10=0.00 total=33021\nfull avg10=0.00 total=217\n")
	if k := total(b, "full"); k == nil || *k != 217 {
		t.Error("full")
	}
	if total([]byte("some total=4"), "full") != nil || total([]byte("full total=3 total=8"), "full") != nil || total([]byte("full total=1\nfull total=2"), "full") != nil {
		t.Error("corrupt PSI")
	}
	z := groupIO([]byte("8:0 rbytes=2048 wbytes=4096 rios=0\n8:1 wbytes=77 rbytes=500"))
	if z == nil || z.Read != 2548 || z.Write != 4173 {
		t.Fatal("io.stat")
	}
	for _, raw := range []string{"", "8:1 rbytes=3", "8:1 rbytes=2 wbytes=1 rbytes=3", "8:1 rbytes=1 wbytes=0\n8:1 rbytes=2 wbytes=1", "8:1 rbytes=18446744073709551615 wbytes=0\n8:3 rbytes=1 wbytes=1", "invalid rbytes=14 wbytes=31"} {
		if x := groupIO([]byte(raw)); x != nil {
			t.Errorf("invalid io.stat accepted %q", raw)
		}
	}
	n, ok := physical([]byte("wchar: 100\nread_bytes: 8192\nwrite_bytes: 200\ncancelled_write_bytes: 0\n"))
	if !ok || n.Read != 8192 || n.Write != 200 {
		t.Error("wrong /proc/io metric")
	}
	if _, ok := physical([]byte("read_bytes: 100\nwrite_bytes: -1\n")); ok {
		t.Error("bad counter")
	}
}
