package meter

import (
	"math"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

const demandSource = "schedstat"

// Per-thread reads can be expensive for compilers. Only status clients pay
// for them, at most once per 100 ms per attempt. The first read establishes
// a baseline. No extra timer, goroutine or CPU charge is involved.
func NewProbe() Probe {
	var mu sync.Mutex
	var last Observation
	var cached *Demand
	return func(pids []int) *Demand {
		mu.Lock()
		defer mu.Unlock()
		now := time.Now()
		if now.Sub(last.at) < 100*time.Millisecond {
			return cached
		}
		obs := Observation{now, make(map[int]activity)}
		for _, pid := range pids {
			dir := "/proc/" + strconv.Itoa(pid) + "/task"
			entries, err := os.ReadDir(dir)
			if err != nil || len(entries) == 0 {
				obs.live[-pid] = activity{} // absent member makes this interval partial
				continue
			}
			for _, e := range entries {
				tid, err := strconv.Atoi(e.Name())
				if err != nil {
					continue
				}
				obs.live[tid] = threadActivity(dir + "/" + e.Name())
			}
		}
		cached, last = obs.Since(last), obs
		return cached
	}
}

func threadActivity(dir string) activity {
	data, err := os.ReadFile(dir + "/stat")
	if err != nil {
		return activity{}
	}
	// Field 22 is the thread start time, in clock ticks since boot.
	end := strings.LastIndexByte(string(data), ')')
	fields := strings.Fields(string(data[end+1:]))
	if end < 0 || len(fields) < 20 {
		return activity{}
	}
	start, err := strconv.ParseUint(fields[19], 10, 64)
	if err != nil || start == 0 {
		return activity{}
	}
	raw, err := os.ReadFile(dir + "/schedstat")
	if err != nil {
		return activity{}
	}
	return schedstat(string(raw), start)
}

func schedstat(raw string, start uint64) activity {
	v := strings.Fields(raw)
	if len(v) != 3 {
		return activity{}
	}
	cpu, a := strconv.ParseInt(v[0], 10, 64)
	wait, b := strconv.ParseInt(v[1], 10, 64)
	slices, c := strconv.ParseUint(v[2], 10, 64)
	// A kernel with disabled scheduler accounting can report "0 0 0".
	if a != nil || b != nil || c != nil || cpu < 0 || wait < 0 || cpu > math.MaxInt64-wait || (cpu == 0 && wait == 0 && slices == 0) {
		return activity{}
	}
	return activity{start, time.Duration(cpu), time.Duration(cpu + wait)}
}
