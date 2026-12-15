// Package cgroup discovers Linux cgroup v2 constraints. Reading a budget
// needs no delegation. Only a delegated pool may create work groups.
package cgroup

import (
	"errors"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
)

// Tree describes the visible unified mount and the pool's location in it.
// A zero Tree still permits affinity-based sizing and session accounting.
type Tree struct{ root, dir string }

func Discover() Tree {
	if runtime.GOOS != "linux" {
		return Tree{}
	}
	member, _ := os.ReadFile("/proc/self/cgroup")
	mounts, _ := os.ReadFile("/proc/self/mountinfo")
	return locate(string(member), string(mounts))
}

var unescape = strings.NewReplacer(`\040`, " ", `\011`, "\t", `\012`, "\n", `\134`, `\`)

func locate(member, mounts string) Tree {
	var group string
	for _, line := range strings.Split(member, "\n") {
		if v, ok := strings.CutPrefix(line, "0::"); ok {
			group = v
			break
		}
	}
	if !filepath.IsAbs(group) || filepath.Clean(group) != group {
		return Tree{}
	}
	var tree Tree
	shortest := math.MaxInt
	for _, line := range strings.Split(mounts, "\n") {
		a, b, ok := strings.Cut(line, " - cgroup2 ")
		if !ok || b == "" {
			continue
		}
		fields := strings.Fields(a)
		if len(fields) < 5 {
			continue
		}
		root, mount := unescape.Replace(fields[3]), unescape.Replace(fields[4])
		if !filepath.IsAbs(root) || !filepath.IsAbs(mount) || filepath.Clean(root) != root || filepath.Clean(mount) != mount {
			continue
		}
		rel, err := filepath.Rel(root, group)
		if err != nil || (rel != "." && !filepath.IsLocal(rel)) {
			continue
		}
		// Prefer the view with the most visible ancestors.
		if len(root) < shortest {
			shortest = len(root)
			tree = Tree{mount, filepath.Join(mount, rel)}
		}
	}
	return tree
}

// Capacity is the automatic whole-token target and the inputs that set it.
// Quota is in CPU equivalents, distinct from the host's idle CPUs.
type Capacity struct {
	Automatic   int     `json:"automatic_budget"`
	Source      string  `json:"source"`
	Affinity    int     `json:"affinity_cpus,omitempty"`
	CPUSet      int     `json:"cpuset_cpus,omitempty"`
	Quota       float64 `json:"quota_cpus,omitempty"`
	QuotaSource string  `json:"quota_source,omitempty"`
	Incomplete  bool    `json:"incomplete,omitempty"`
}

func (t Tree) Capacity() Capacity {
	n, parallel := runtime.NumCPU(), runtime.GOMAXPROCS(0)
	// NumCPU is a startup snapshot. A default GOMAXPROCS derived from
	// that same snapshot must not strand CPUs added to a Linux cpuset.
	configured, _ := strconv.Atoi(os.Getenv("GOMAXPROCS"))
	if runtime.GOOS == "linux" && parallel == n && configured <= 0 {
		parallel = 0
	}
	return t.capacity(n, parallel, os.ReadFile)
}

func (t Tree) capacity(n, parallel int, read func(string) ([]byte, error)) Capacity {
	c := Capacity{Automatic: n, Source: "logical CPUs"}
	limit := func(x int, source string) {
		if x > 0 && x < c.Automatic {
			c.Automatic, c.Source = x, source
		}
	}
	if runtime.GOOS != "linux" && t.dir == "" {
		limit(parallel, "GOMAXPROCS")
		return c
	}
	status, _ := read("/proc/self/status")
	for _, line := range strings.Split(string(status), "\n") {
		if list, ok := strings.CutPrefix(line, "Cpus_allowed_list:"); ok {
			c.Affinity = cpuCount(strings.TrimSpace(list))
			break
		}
	}
	if c.Affinity > 0 {
		c.Automatic, c.Source = c.Affinity, "affinity"
	} else {
		c.Incomplete = true
	}
	limit(parallel, "GOMAXPROCS")
	for d := t.dir; d != ""; d = filepath.Dir(d) {
		if c.CPUSet == 0 {
			if data, err := read(filepath.Join(d, "cpuset.cpus.effective")); err == nil {
				c.CPUSet = cpuCount(strings.TrimSpace(string(data)))
				limit(c.CPUSet, "cpuset.cpus.effective")
			} else if !errors.Is(err, os.ErrNotExist) {
				c.Incomplete = true
			}
		}
		data, err := read(filepath.Join(d, "cpu.max"))
		if err == nil {
			bw, ok := quota(string(data))
			if !ok {
				c.Incomplete = true
			}
			c.Automatic = QuotaBudget(c.Automatic, bw.us, bw.period)
			q := bw.cpus()
			if q > 0 && (c.Quota == 0 || q < c.Quota) {
				c.Quota = q
				c.QuotaSource = "cpu.max"
				if d != t.dir {
					c.QuotaSource = "ancestor cpu.max"
				}
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			c.Incomplete = true
		}
		if d == t.root || d == "/" {
			break
		}
	}
	if c.Quota > 0 {
		if c.Quota <= float64(c.Automatic) {
			c.Source = c.QuotaSource
		}
		c.Quota = math.Round(c.Quota*1e6) / 1e6
	}
	return c
}

// QuotaBudget uses exact whole-token arithmetic. A 1.5 CPU quota can run
// more than one serial task. A zero quota here represents no finite limit.
func QuotaBudget(slots int, us, period uint64) int {
	if us == 0 || period == 0 {
		return slots
	}
	return int(min(uint64(slots), (us-1)/period+1))
}

type bandwidth struct{ us, period uint64 }

func (b bandwidth) cpus() float64 {
	if b.us == 0 {
		return 0
	}
	return float64(b.us) / float64(b.period)
}

func quota(s string) (bandwidth, bool) {
	parts := strings.Fields(s)
	if len(parts) != 2 {
		return bandwidth{}, false
	}
	period, err := strconv.ParseUint(parts[1], 10, 64)
	if err != nil || period == 0 {
		return bandwidth{}, false
	}
	if parts[0] == "max" {
		return bandwidth{}, true
	}
	us, err := strconv.ParseUint(parts[0], 10, 64)
	if err != nil || us == 0 {
		return bandwidth{}, false
	}
	return bandwidth{us, period}, true
}

// Linux emits sorted, disjoint ranges such as "0-1,3,5-7".
func cpuCount(s string) int {
	prev, n := -1, 0
	for _, part := range strings.Split(s, ",") {
		a, b, pair := strings.Cut(part, "-")
		lo, err := strconv.Atoi(a)
		if err != nil || lo <= prev {
			return 0
		}
		hi := lo
		if pair {
			hi, err = strconv.Atoi(b)
			if err != nil || hi < lo {
				return 0
			}
		}
		if hi == math.MaxInt {
			return 0
		}
		n += hi - lo + 1
		prev = hi
	}
	return n
}
