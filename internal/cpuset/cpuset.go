// Package cpuset parses and compares Linux CPU lists such as "0-3,6".
// It is plain data: nothing here reads or changes a process's affinity.
package cpuset

import (
	"fmt"
	"strconv"
	"strings"
)

// Limit is one more than the highest CPU number accepted.
const Limit = 8192

// Set holds CPU numbers in ascending order without repeats.
type Set []int

// Parse accepts increasing, disjoint ranges such as "0-2,6".
func Parse(list string) (Set, error) {
	var s Set
	prev := -1
	for _, part := range strings.Split(list, ",") {
		first, last, pair := strings.Cut(part, "-")
		if !pair {
			last = first
		}
		lo, e1 := strconv.ParseUint(first, 10, 13)
		hi, e2 := strconv.ParseUint(last, 10, 13)
		if e1 != nil || e2 != nil || int(lo) <= prev || hi < lo {
			return nil, fmt.Errorf("invalid CPU list %q, use increasing disjoint ranges such as 0-2,6", list)
		}
		for i := lo; i <= hi; i++ {
			s = append(s, int(i))
		}
		prev = int(hi)
	}
	return s, nil
}

// String writes the shortest list in ranges, "" for an empty set.
func (s Set) String() string {
	var b strings.Builder
	for i := 0; i < len(s); {
		j := i
		for j+1 < len(s) && s[j+1] == s[j]+1 {
			j++
		}
		if b.Len() > 0 {
			b.WriteByte(',')
		}
		b.WriteString(strconv.Itoa(s[i]))
		if j > i {
			b.WriteByte('-')
			b.WriteString(strconv.Itoa(s[j]))
		}
		i = j + 1
	}
	return b.String()
}

// Overlaps reports whether any CPU is in both sets.
func (s Set) Overlaps(o Set) bool {
	for i, j := 0, 0; i < len(s) && j < len(o); {
		switch {
		case s[i] == o[j]:
			return true
		case s[i] < o[j]:
			i++
		default:
			j++
		}
	}
	return false
}

// Contains reports whether every CPU in o is also in s.
func (s Set) Contains(o Set) bool { return len(o.Minus(s)) == 0 }

// Minus returns the CPUs of s that are not in o.
func (s Set) Minus(o Set) Set {
	var out Set
	j := 0
	for _, c := range s {
		for j < len(o) && o[j] < c {
			j++
		}
		if j == len(o) || o[j] != c {
			out = append(out, c)
		}
	}
	return out
}

// Equal compares two sets.
func (s Set) Equal(o Set) bool {
	if len(s) != len(o) {
		return false
	}
	for i := range s {
		if s[i] != o[i] {
			return false
		}
	}
	return true
}
