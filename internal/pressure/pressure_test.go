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
		{"some avg10=9.99 avg60=20.00\nfull avg10=5.12", Normal},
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
