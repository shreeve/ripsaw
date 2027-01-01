package meter

import (
	"fmt"
	"os"
)

// LoadAverage is the kernel's load average over 1, 5 and 15 minutes, or nil.
func LoadAverage() *[3]float64 {
	raw, err := os.ReadFile("/proc/loadavg")
	if err != nil {
		return nil
	}
	return parseLoad(string(raw))
}

func parseLoad(s string) *[3]float64 {
	var load [3]float64
	if n, _ := fmt.Sscan(s, &load[0], &load[1], &load[2]); n != 3 {
		return nil
	}
	return &load
}
