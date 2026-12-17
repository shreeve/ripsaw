package cpuset

import "testing"

func TestParseAndCompare(t *testing.T) {
	s, err := Parse("0-1,3,63-65,8191")
	if err != nil || s.String() != "0-1,3,63-65,8191" || len(s) != 7 {
		t.Fatal(s, err)
	}
	for _, bad := range []string{"", "-1", "1-0", "0,0", "2-4,4", "0,", "1-2-3", "+5", "8192", "1-99999999"} {
		if _, err := Parse(bad); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
	all, _ := Parse("0-7")
	low, _ := Parse("0-3")
	high, _ := Parse("4-7")
	mid, _ := Parse("3-4")
	if !low.Overlaps(mid) || low.Overlaps(high) || !all.Contains(low) || low.Contains(all) {
		t.Fatal("overlap or containment")
	}
	if got := all.Minus(mid).String(); got != "0-2,5-7" {
		t.Fatal(got)
	}
	if !all.Minus(low).Equal(high) || all.Minus(all) != nil || Set(nil).String() != "" {
		t.Fatal("minus")
	}
}
