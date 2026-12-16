package storage

import (
	"testing"
	"time"
)

func TestDirectContributorsAndBystander(t *testing.T) {
	var d Detector
	for n := uint64(0); n <= 6; n++ {
		s := single(n)
		// The small writer accounts for an entire small tail interval but
		// barely any of the recent traffic in the same direction.
		s.Tasks[3] = Task{Identity: 32, Bytes: &Amount{Write: n * (300 << 10)}}
		if n >= 4 {
			s.Devices[0].Write.Bytes = (25 << 20) + (n-3)*(500<<10)
		}
		w, x := d.Observe(s)
		if n < 4 && len(x) != 0 {
			t.Fatal("no history")
		}
		if n >= 4 && (w == nil || w.Matched[3].Write < w.WriteBytes/5 || x[3].Direction != "" || x[1].Direction != "write" || x[1].Span != 2*time.Second) {
			t.Fatalf("interval %d unexpected attribution %+v", n, x)
		}
	}
	s := single(7)
	s.Devices[0].Write.Bytes = 27 << 20
	s.Tasks[1] = single(6).Tasks[1]
	if _, x := d.Observe(s); len(x) > 0 {
		t.Fatal("old writes charged to a sleeper")
	}
	s = single(8)
	s.Tasks[1] = Task{Identity: 12}
	if _, x := d.Observe(s); len(x) > 0 {
		t.Fatal("identity changed")
	}
	if w, x := d.Observe(Snapshot{}); w != nil || x != nil || d.recent != nil {
		t.Fatal("gap kept history")
	}
	for i := uint64(9); i <= 12; i++ {
		if _, x := d.Observe(single(i)); len(x) > 0 {
			t.Fatal("reused old series")
		}
	}
}

func TestReaderWaitAloneIsNotAWriterAndLinuxEvidenceDoesNotCrossSamples(t *testing.T) {
	var d Detector
	d.Observe(linux(0))
	w, x := d.Observe(linux(1))
	if w == nil || x[1].Direction != "write" || x[2].Direction != "read" || len(x) != 2 || w.WaitPct[1] < 16.3 || w.WaitPct[1] > 16.5 {
		t.Fatalf("unmatched evidence: %v", x)
	}
	b := linux(2)
	b.FullUS = nil
	if w, x := d.Observe(b); w != nil || x != nil {
		t.Fatal("missing PSI")
	}
	a, b := single(0), single(1)
	a.FullUS = number64(123)
	if Compare(a, b) != nil {
		t.Fatal("mixed sensor types")
	}
}

func TestSlowReadNeedsFreshMatchedReader(t *testing.T) {
	var d Detector
	for n := uint64(0); n <= 4; n++ {
		s := single(n)
		s.Devices[0].Read = Counter{n * 10, n << 21, n * 1600000000}
		s.Devices[0].Write = Counter{}
		_, m := d.Observe(s)
		if n == 4 && (m[2].Direction != "read" || len(m) != 1) {
			t.Fatal(m)
		}
	}
}

func TestBoundGroupReadsByHostSignal(t *testing.T) {
	n := uint64(10)
	for _, row := range []struct {
		us   uint64
		want bool
	}{{0, false}, {9, false}, {50009, false}, {50010, true}, {500010, true}, {500011, false}} {
		if HostStalled(&n, &row.us, 500*time.Millisecond) != row.want {
			t.Fatalf("counter %d", row.us)
		}
	}
	if HostStalled(nil, &n, 500*time.Millisecond) || HostStalled(&n, nil, 500*time.Millisecond) || HostStalled(&n, number64(2000000), 2*time.Second) {
		t.Fatal("invalid pressure sample")
	}
}

// Eight active siblings write the full device traffic. None alone
// accounts for a fifth, and different labels must not borrow their share.
func TestManySmallWritersWithOneLabel(t *testing.T) {
	for _, together := range []bool{false, true} {
		var detector Detector
		for n := uint64(0); n <= 4; n++ {
			x := single(n)
			x.Tasks = map[int]Task{}
			x.Labels = map[int]string{}
			for i := 1; i <= 8; i++ {
				x.Tasks[i] = Task{Identity: uint64(i), Bytes: &Amount{Write: n << 20}}
				if together {
					x.Labels[i] = "db:load"
				}
			}
			x.Tasks[9] = Task{Identity: 9, Bytes: &Amount{Read: n << 20}}
			x.Labels[9] = "db:load"
			_, observed := detector.Observe(x)
			if n == 4 {
				if together && len(observed) != 8 {
					t.Fatalf("missed concurrent contributors: %v", observed)
				}
				if !together && len(observed) != 0 {
					t.Fatal("combined unrelated traffic")
				}
				if _, ok := observed[9]; ok {
					t.Fatal("charged the reader")
				}
			}
		}
	}
}
