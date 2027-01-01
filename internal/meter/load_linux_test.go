package meter

import "testing"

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
