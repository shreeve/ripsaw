package pressure

import "testing"

func TestDarwinLevels(t *testing.T) {
	for _, test := range []struct {
		raw  int
		want Level
	}{{1, Normal}, {2, Warning}, {4, Critical}, {-1, Unknown}, {0, Unknown}, {3, Unknown}, {8, Unknown}} {
		r := Darwin(test.raw)
		if r.State != test.want || r.Threshold != 4 || r.Source != "kern.memorystatus_vm_pressure_level" {
			t.Errorf("level %d: got %+v, want %s", test.raw, r, test.want)
		}
		if test.raw == -1 && r.Value != nil {
			t.Error("failed sysctl produced a value")
		}
		if test.raw >= 0 && (r.Value == nil || *r.Value != float64(test.raw)) {
			t.Errorf("lost raw level %d", test.raw)
		}
	}
}

func TestLinuxMemoryPSI(t *testing.T) {
	for _, test := range []struct {
		input string
		want  Level
	}{
		{"some avg10=0.00 avg60=10.6", Normal},
		{"some avg10=0.99 avg60=20.00", Normal},
		{"some avg10=9.99 avg60=9.99\nfull avg10=5.12", Normal},
		{"some avg10=10.00 avg60=1.00", High},
		{"some avg10=99.01", High},
		{"full avg10=11.00", Unknown},
		{"some avg10=NaN", Unknown},
		{"some avg10=+Inf", Unknown},
		{"some avg10=-0.1", Unknown},
		{"some avg10=100.1", Unknown},
		{"some avg10=invalid", Unknown},
		{"", Unknown},
	} {
		r := Linux([]byte(test.input))
		if r.State != test.want || r.Threshold != 10 || (r.Value == nil) != (test.want == Unknown) {
			t.Errorf("%q: got %+v, want %s", test.input, r, test.want)
		}
	}
}

// pup, 2026-12-16 21:23: 35 QEMU guests madvise their RAM for huge pages, so
// faults wait in direct compaction (2,446 compact_stall/s). PSI read 31% with
// half of RAM available and no reclaim or swap, and 406 tasks waited on a host
// at 4.2 of 22 CPUs. Compaction alone must not hold ordinary starts.
func TestLinuxCompactionWithoutReclaimIsWarning(t *testing.T) {
	psi := []byte("some avg10=31.34 avg60=21.94 avg300=21.41 total=3369502790\nfull avg10=24.92")
	half := 50.7
	for _, test := range []struct {
		name   string
		supply Supply
		want   Level
	}{
		{"compaction only", Supply{Known: true, AvailablePct: half}, Warning},
		{"reclaim", Supply{Known: true, Reclaiming: true, AvailablePct: half}, High},
		{"short supply", Supply{Known: true, AvailablePct: 9.9}, High},
		{"supply unreadable", Supply{}, High},
	} {
		r := LinuxSupply(psi, test.supply)
		if r.State != test.want {
			t.Errorf("%s: got %s, want %s", test.name, r.State, test.want)
		}
	}
	// Below the threshold, supply cannot raise the state.
	if r := LinuxSupply([]byte("some avg10=2.00"), Supply{Known: true, Reclaiming: true, AvailablePct: 1}); r.State != Normal {
		t.Errorf("low PSI with reclaim: got %s, want normal", r.State)
	}
}

// burst, 2026-12-17 18:40 UTC: 242 Zig builds filled ripsaw.service's 172 GB
// limit. The ten-second value swung between about 3% and 99% while the
// one-minute average held near 60%, so a guard on avg10 alone kept admitting
// work in the troughs, and the kernel killed tasks over and over.
func TestLinuxMinuteAverageHoldsThroughTroughs(t *testing.T) {
	for _, test := range []struct {
		input string
		want  Level
		cause string
	}{
		{"some avg10=2.87 avg60=60.35 avg300=60.24", High, CauseMinute},
		{"some avg10=99.00 avg60=60.35", High, CauseShort},
		// Recovered: the burst is over even though the minute has not decayed.
		{"some avg10=0.00 avg60=7.03", Normal, ""},
		{"some avg10=0.50 avg60=60.00", Normal, ""},
		// A malformed minute value leaves the ten-second rule in charge.
		{"some avg10=5.00 avg60=bad", Normal, ""},
	} {
		r := Linux([]byte(test.input))
		if r.State != test.want || r.Cause != test.cause {
			t.Errorf("%q: got %s %q, want %s %q", test.input, r.State, r.Cause, test.want, test.cause)
		}
	}
	r := Linux([]byte("some avg10=2.87 avg60=60.35"))
	if r.Minute == nil || *r.Minute != 60.35 || *r.Value != 2.87 {
		t.Fatalf("%+v", r)
	}
	// Compaction without reclaim still lowers a minute-average reading.
	if r := LinuxSupply([]byte("some avg10=2.87 avg60=60.35"), Supply{Known: true, AvailablePct: 50}); r.State != Warning || r.Cause != "" {
		t.Errorf("compaction: got %s %q", r.State, r.Cause)
	}
}

func TestAfterOOMRaisesButKeepsCritical(t *testing.T) {
	v := 1.0
	for _, in := range []Reading{{State: Normal, Value: &v}, {State: Warning}, {State: Unknown}, {State: High}} {
		if r := in.AfterOOM(OOMHost); r.State != High || r.Cause != CauseOOM || r.OOMScope != OOMHost || r.Value != in.Value {
			t.Errorf("%+v: got %+v", in, r)
		}
	}
	if r := (Reading{State: Critical}).AfterOOM(OOMPool); r.State != Critical {
		t.Error("critical lowered")
	}
}
