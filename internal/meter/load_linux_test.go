package meter

import "testing"

func TestRunnable(t *testing.T) {
	for text, want := range map[string]float64{
		"cpu 1 2\ncpu0 1 2\nprocs_running 332\nprocs_blocked 4\n": 331,
		"cpu 1 2\nprocs_running 0\n":                              0,
		"cpu 1 2\nprocs_running x\n":                              -1,
		"cpu 1 2\n":                                               -1,
	} {
		if got := runnable(text); got != want {
			t.Errorf("%q gave %v, want %v", text, got, want)
		}
	}
}

func TestParseLoad(t *testing.T) {
	if got := parseLoad("626.93 875.18 745.60 96/7524 362026\n"); got == nil || *got != [3]float64{626.93, 875.18, 745.6} {
		t.Fatal(got)
	}
	for _, bad := range []string{"", "1.5 2", "1.5 x 3"} {
		if got := parseLoad(bad); got != nil {
			t.Fatalf("%q gave %v", bad, *got)
		}
	}
}
