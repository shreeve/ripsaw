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
