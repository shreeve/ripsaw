package meter

import (
	"reflect"
	"testing"
)

func TestPlaceCores(t *testing.T) {
	levels := func(sizes ...int) []CoreClass {
		var l []CoreClass
		for i, n := range sizes {
			l = append(l, CoreClass{Name: string(rune('a' + i)), Physical: n, Logical: n})
		}
		return l
	}
	for _, c := range []struct {
		name  string
		sizes []int
		kinds string
		want  [][]int
	}{
		{"M5 Pro numbers its fastest cores last", []int{2, 4}, "MMMMPP", [][]int{{4, 5}, {0, 1, 2, 3}}},
		{"M1 to M4", []int{4, 2}, "EEPPPP", [][]int{{2, 3, 4, 5}, {0, 1}}},
		{"three kinds", []int{1, 2, 1}, "EMMP", [][]int{{3}, {1, 2}, {0}}},
		{"one kind", []int{2}, "PP", [][]int{{0, 1}}},
		{"sizes that disagree", []int{4, 2}, "MMMMPP", [][]int{nil, nil}},
		{"a letter not known", []int{2, 4}, "XXXXPP", [][]int{nil, nil}},
		{"one letter for two levels", []int{2, 4}, "PPPPPP", [][]int{nil, nil}},
		{"no letters", []int{2, 4}, "", [][]int{nil, nil}},
	} {
		var got [][]int
		for _, l := range placeCores(levels(c.sizes...), []byte(c.kinds)) {
			got = append(got, l.CPUs)
		}
		if !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}
