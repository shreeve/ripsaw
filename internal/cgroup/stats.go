package cgroup

import (
	"math"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// A missing controller or counter is different from an observed zero.
type Stats struct {
	UsageUS      *uint64           `json:"cpu_usage_us,omitempty"`
	Quota        float64           `json:"quota_cpus,omitempty"`
	Throttle     *Throttle         `json:"throttle,omitempty"`
	CPU          *Pressure         `json:"cpu_pressure,omitempty"`
	Memory       *Pressure         `json:"memory_pressure,omitempty"`
	IO           *Pressure         `json:"io_pressure,omitempty"`
	MemoryBytes  *uint64           `json:"memory_bytes,omitempty"`
	MemoryHigh   *uint64           `json:"memory_high_bytes,omitempty"`
	MemoryMax    *uint64           `json:"memory_max_bytes,omitempty"`
	MemoryEvents map[string]uint64 `json:"memory_events,omitempty"`
}

// PSI "some" is the share of time with at least one stalled task.
type Pressure struct {
	Avg10 float64 `json:"some_avg10_pct"`
	Total uint64  `json:"some_total_us"`
}

type Throttle struct {
	Periods   uint64 `json:"periods"`
	Throttled uint64 `json:"throttled_periods"`
	Usec      uint64 `json:"throttled_us"`
}

type Ancestor struct {
	Levels   int       `json:"levels_up"`
	Quota    float64   `json:"quota_cpus"`
	Throttle *Throttle `json:"throttle,omitempty"`
}

func (m *Manager) Accounting() (string, string) {
	if m.Enabled() {
		return "cgroup-v2", ""
	}
	if m != nil && runtime.GOOS == "linux" {
		return "session", m.reason
	}
	return "session", ""
}

func (a *Attempt) Stats() *Stats {
	if a == nil {
		return nil
	}
	return stats(a.dir)
}

func (a *Attempt) PIDs() []int {
	return subtreePIDs(a.dir)
}

func subtreePIDs(dir string) []int {
	raw, _ := read(dir, "cgroup.procs")
	var ids []int
	for _, word := range strings.Fields(raw) {
		if pid, err := strconv.Atoi(word); err == nil && pid > 0 {
			ids = append(ids, pid)
		}
	}
	stat, _ := read(dir, "cgroup.stat")
	if children, _ := counter(stat, "nr_descendants"); children > 0 {
		entries, _ := os.ReadDir(dir)
		for _, child := range entries {
			if child.IsDir() {
				ids = append(ids, subtreePIDs(filepath.Join(dir, child.Name()))...)
			}
		}
	}
	return ids
}

// Read diagnostics outside the admission loop. Ancestor counters include
// unrelated siblings and must not be attributed to a particular task.
func (m *Manager) Diagnostics() (*Stats, []Ancestor) {
	if m == nil || m.dir == "" {
		return nil, nil
	}
	var work *Stats
	var ancestors []Ancestor
	for d, up := m.dir, 0; ; d, up = filepath.Dir(d), up+1 {
		if up == 0 && m.Enabled() {
			work = stats(d)
		} else if q := readQuota(d); q > 0 {
			data, _ := read(d, "cpu.stat")
			ancestors = append(ancestors, Ancestor{up, q, throttle(data)})
		}
		if d == m.root || d == "/" {
			break
		}
	}
	return work, ancestors
}

func stats(dir string) *Stats {
	data, err := read(dir, "cpu.stat")
	if err != nil {
		return nil
	}
	s := &Stats{Throttle: throttle(data), Quota: readQuota(dir)}
	if us, ok := counter(data, "usage_usec"); ok {
		s.UsageUS = &us
	}
	s.CPU = readPressure(dir, "cpu.pressure")
	s.Memory = readPressure(dir, "memory.pressure")
	s.IO = readPressure(dir, "io.pressure")
	s.MemoryBytes = readUint(dir, "memory.current")
	s.MemoryHigh = readUint(dir, "memory.high")
	s.MemoryMax = readUint(dir, "memory.max")
	events, _ := read(dir, "memory.events")
	s.MemoryEvents = make(map[string]uint64)
	for _, name := range []string{"low", "high", "max", "oom", "oom_kill", "oom_group_kill"} {
		if v, ok := counter(events, name); ok {
			s.MemoryEvents[name] = v
		}
	}
	return s
}

func readQuota(dir string) float64 {
	raw, _ := read(dir, "cpu.max")
	v, _ := quota(raw)
	return math.Round(v.cpus()*1e6) / 1e6
}

func readUint(dir, name string) *uint64 {
	raw, _ := read(dir, name)
	v, err := strconv.ParseUint(strings.TrimSpace(raw), 10, 64)
	if err != nil {
		return nil
	}
	return &v
}

func throttle(data string) *Throttle {
	p, pok := counter(data, "nr_periods")
	t, tok := counter(data, "nr_throttled")
	u, uok := counter(data, "throttled_usec")
	if !pok || !tok || !uok {
		return nil
	}
	return &Throttle{p, t, u}
}

func readPressure(dir, name string) *Pressure {
	raw, _ := read(dir, name)
	line, _, _ := strings.Cut(raw, "\n")
	words := strings.Fields(line)
	if len(words) == 0 || words[0] != "some" {
		return nil
	}
	var avg, total string
	for _, f := range words[1:] {
		k, v, _ := strings.Cut(f, "=")
		switch k {
		case "avg10":
			avg = v
		case "total":
			total = v
		}
	}
	a, err1 := strconv.ParseFloat(avg, 64)
	t, err2 := strconv.ParseUint(total, 10, 64)
	if err1 != nil || err2 != nil || !(a >= 0 && a <= 100) {
		return nil
	}
	return &Pressure{math.Round(a*100) / 100, t}
}

func (a *Attempt) CPU() (time.Duration, bool) {
	data, err := read(a.dir, "cpu.stat")
	if err != nil {
		return 0, false
	}
	us, ok := counter(data, "usage_usec")
	if !ok || us > math.MaxInt64/uint64(time.Microsecond) {
		return 0, false
	}
	return time.Duration(us) * time.Microsecond, true
}

func counter(data, key string) (uint64, bool) {
	for len(data) > 0 {
		line, rest, _ := strings.Cut(data, "\n")
		data = rest
		name, v, ok := strings.Cut(line, " ")
		if ok && name == key {
			n, err := strconv.ParseUint(strings.TrimSpace(v), 10, 64)
			return n, err == nil
		}
	}
	return 0, false
}

// Memory is an attempt's memory use, less file cache the kernel can
// reclaim. Shared memory and tmpfs count as used: they cannot be reclaimed.
func (a *Attempt) Memory() (uint64, bool) { return memoryUse(a.dir) }

// Headroom is how much more memory the pool may use before its workers'
// cgroup or any above it reaches memory.max, or memory.high, past which
// the kernel throttles; false when none has a limit.
func (m *Manager) Headroom() (room uint64, limited bool) {
	if !m.Enabled() {
		return 0, false
	}
	for dir := m.dir; ; dir = filepath.Dir(dir) {
		for _, name := range []string{"memory.max", "memory.high"} {
			raw, err := read(dir, name)
			limit, perr := strconv.ParseUint(strings.TrimSpace(raw), 10, 64) // "max" has no limit
			if use, ok := memoryUse(dir); err == nil && perr == nil && ok {
				if left := limit - min(use, limit); !limited || left < room {
					room, limited = left, true
				}
			}
		}
		if dir == m.root || dir == filepath.Dir(dir) {
			return room, limited
		}
	}
}

func memoryUse(dir string) (uint64, bool) {
	current := readUint(dir, "memory.current")
	stat, err := read(dir, "memory.stat")
	if current == nil || err != nil {
		return 0, false
	}
	file, _ := counter(stat, "file")
	shmem, _ := counter(stat, "shmem")
	cache := file - min(shmem, file)
	return *current - min(cache, *current), true
}
