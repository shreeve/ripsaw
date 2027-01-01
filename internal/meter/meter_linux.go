package meter

import (
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/shreeve/ripsaw/internal/pressure"
)

// AT_CLKTCK is the number of accounting ticks per second in /proc/PID/stat.
func ticksPerSecond() int64 {
	data, _ := os.ReadFile("/proc/self/auxv")
	size := strconv.IntSize / 8
	word := func(b []byte) uint64 {
		if size == 8 {
			return binary.NativeEndian.Uint64(b)
		}
		return uint64(binary.NativeEndian.Uint32(b))
	}
	for len(data) >= size*2 {
		if word(data) == 17 && word(data[size:]) > 0 {
			return int64(word(data[size:]))
		}
		data = data[2*size:]
	}
	return 100
}

var ticks = ticksPerSecond()

// CoreClasses reads an Intel hybrid CPU's kinds of core. Other Linux hosts
// have none.
func CoreClasses() []CoreClass { return coreClasses("/sys/devices") }

func coreClasses(root string) []CoreClass {
	text := func(name string) string {
		data, _ := os.ReadFile(filepath.Join(root, name))
		return strings.TrimSpace(string(data))
	}
	fast, small := cpuList(text("cpu_core/cpus")), cpuList(text("cpu_atom/cpus"))
	if fast == nil || small == nil {
		return nil
	}
	// The low-power cores sit outside the L3 cache the other small ones share.
	var efficient, low []int
	for _, cpu := range small {
		if text(fmt.Sprintf("system/cpu/cpu%d/cache/index3/size", cpu)) != "" {
			efficient = append(efficient, cpu)
		} else {
			low = append(low, cpu)
		}
	}
	if efficient == nil {
		efficient, low = low, nil
	}
	var classes []CoreClass
	for _, c := range []CoreClass{{Name: "Performance", CPUs: fast}, {Name: "Efficiency", CPUs: efficient}, {Name: "Low-power", CPUs: low}} {
		if c.CPUs == nil {
			continue
		}
		cores := make(map[string]bool)
		for _, cpu := range c.CPUs {
			cores[text(fmt.Sprintf("system/cpu/cpu%d/topology/thread_siblings_list", cpu))] = true
		}
		c.Physical, c.Logical = len(cores), len(c.CPUs)
		classes = append(classes, c)
	}
	return classes
}

// cpuList reads the kernel's list format, such as 0-11,14. Nil if invalid.
func cpuList(text string) []int {
	var cpus []int
	for part := range strings.SplitSeq(text, ",") {
		from, to, ranged := strings.Cut(part, "-")
		a, err := strconv.Atoi(from)
		b := a
		if err == nil && ranged {
			b, err = strconv.Atoi(to)
		}
		if err != nil || a < 0 || b < a || b >= 4096 {
			return nil
		}
		for ; a <= b; a++ {
			cpus = append(cpus, a)
		}
	}
	return cpus
}

func stat(line string) (int, usage, bool) {
	// The command name can contain spaces, newlines and closing parentheses.
	i := strings.LastIndexByte(line, ')')
	if i < 0 {
		return 0, usage{}, false
	}
	fields := strings.Fields(line[i+1:])
	if len(fields) < 20 {
		return 0, usage{}, false
	}
	sid, err := strconv.Atoi(fields[3])
	if err != nil {
		return 0, usage{}, false
	}
	start, err := strconv.ParseUint(fields[19], 10, 64)
	if err != nil || start == 0 {
		return 0, usage{}, false
	}
	var cpu [4]time.Duration
	for i, s := range fields[11:15] {
		v, err := strconv.ParseInt(s, 10, 64)
		if err != nil || v < 0 {
			return 0, usage{}, false
		}
		cpu[i] = time.Duration(v) * (time.Second / time.Duration(ticks))
	}
	return sid, usage{start: start, self: cpu[0] + cpu[1], children: cpu[2] + cpu[3]}, true
}

// anonymous is a process's resident memory less file-backed and shared
// pages, from /proc/PID/statm, so libraries and file cache that many
// processes share are not counted again for each.
func anonymous(statm string) (uint64, bool) {
	f := strings.Fields(statm)
	if len(f) < 3 {
		return 0, false
	}
	resident, err1 := strconv.ParseUint(f[1], 10, 64)
	shared, err2 := strconv.ParseUint(f[2], 10, 64)
	if err1 != nil || err2 != nil {
		return 0, false
	}
	return (resident - min(shared, resident)) * pageSize, true
}

var pageSize = uint64(os.Getpagesize())

// AvailableMemory is MemAvailable, free memory plus what the kernel can
// reclaim without swapping, plus the part of a ZFS cache (the ARC) above its
// floor. ZFS keeps the ARC outside MemAvailable but shrinks it to c_min when
// memory runs short, so on a ZFS host MemAvailable alone undercounts by
// gigabytes and holds back work that would fit.
func AvailableMemory() (uint64, bool) {
	mem, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return 0, false
	}
	arc, _ := os.ReadFile(arcStats) // absent without ZFS
	return availableFrom(mem, arc)
}

const arcStats = "/proc/spl/kstat/zfs/arcstats"

// HostMemory is MemTotal and AvailableMemory from one read of
// /proc/meminfo, for observers.
func HostMemory() (total, available uint64, ok bool) {
	mem, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return 0, 0, false
	}
	arc, _ := os.ReadFile(arcStats)
	return hostMemoryFrom(mem, arc)
}

func hostMemoryFrom(mem, arc []byte) (total, available uint64, ok bool) {
	available, ok = availableFrom(mem, arc)
	for _, line := range strings.Split(string(mem), "\n") {
		if rest, found := strings.CutPrefix(line, "MemTotal:"); found {
			kb, err := strconv.ParseUint(strings.TrimSuffix(strings.TrimSpace(rest), " kB"), 10, 64)
			if err != nil {
				return 0, 0, false
			}
			total = kb << 10
		}
	}
	// The ARC above its floor can be counted as available beyond MemTotal's
	// share only by error; never report more available than exists.
	return total, min(available, total), ok && total > 0
}

func availableFrom(mem, arc []byte) (uint64, bool) {
	for _, line := range strings.Split(string(mem), "\n") {
		if rest, ok := strings.CutPrefix(line, "MemAvailable:"); ok {
			kb, err := strconv.ParseUint(strings.TrimSuffix(strings.TrimSpace(rest), " kB"), 10, 64)
			return kb<<10 + arcReclaimable(arc), err == nil
		}
	}
	return 0, false
}

// arcReclaimable is how far the ARC can shrink: its size above c_min, in
// bytes. Rows read "name type data".
func arcReclaimable(arc []byte) uint64 {
	var size, floor uint64
	for _, line := range strings.Split(string(arc), "\n") {
		f := strings.Fields(line)
		if len(f) != 3 {
			continue
		}
		v, err := strconv.ParseUint(f[2], 10, 64)
		if err != nil {
			continue
		}
		switch f[0] {
		case "size":
			size = v
		case "c_min":
			floor = v
		}
	}
	return size - min(floor, size)
}

// A missed PID lookup during a process scan is not proof of an exit.
func departed(pid int, start uint64) bool {
	_, err := syscall.Getpgid(pid)
	if err == syscall.ESRCH {
		return true
	}
	data, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return false
	}
	_, u, ok := stat(string(data))
	return ok && u.start != start
}

func ReadPressure() pressure.Reading {
	data, err := os.ReadFile("/proc/pressure/memory")
	if err != nil {
		return pressure.Linux(nil)
	}
	return pressure.LinuxSupply(data, readSupply())
}

// reclaimed holds the reclaim and swap counter total at the start of the
// current window and the verdict from the previous window.
var reclaimed struct {
	sync.Mutex
	total uint64
	at    time.Time
	ok    bool
	known bool
	busy  bool
}

// Reclaim is measured over windows of at least reclaimWindow. A few pages of
// background scanning or swap-in are routine; only a sustained rate at or
// above reclaimPagesPerSecond (about 4 MB/s of 4 KB pages) counts.
const (
	reclaimWindow         = time.Second
	reclaimPagesPerSecond = 1000
)

// readSupply reports available memory (MemAvailable and the shrinkable ARC)
// as a share of MemTotal, and whether reclaim or swap ran at a meaningful rate
// in the latest complete window. Until the first window completes, the supply
// is unknown.
func readSupply() pressure.Supply {
	mem, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return pressure.Supply{}
	}
	vm, err := os.ReadFile("/proc/vmstat")
	if err != nil {
		return pressure.Supply{}
	}
	arc, _ := os.ReadFile(arcStats)
	return supplyFrom(mem, vm, arcReclaimable(arc), time.Now())
}

// arc is the shrinkable ARC in bytes, counted as available like MemAvailable.
func supplyFrom(mem, vm []byte, arc uint64, now time.Time) pressure.Supply {
	fields := func(data []byte, sep string, want map[string]bool) (map[string]uint64, bool) {
		got := make(map[string]uint64, len(want))
		for _, line := range strings.Split(string(data), "\n") {
			name, rest, ok := strings.Cut(line, sep)
			if !ok || !want[name] {
				continue
			}
			raw, _, _ := strings.Cut(strings.TrimSpace(rest), " ")
			v, err := strconv.ParseUint(raw, 10, 64)
			if err != nil {
				return nil, false
			}
			got[name] = v
		}
		return got, len(got) == len(want)
	}
	m, ok := fields(mem, ":", map[string]bool{"MemTotal": true, "MemAvailable": true})
	if !ok || m["MemTotal"] == 0 {
		return pressure.Supply{}
	}
	// Compaction counters are left out on purpose: they stall faults without
	// freeing or swapping anything.
	v, ok := fields(vm, " ", map[string]bool{"pgscan_direct": true, "pgscan_kswapd": true, "pswpin": true, "pswpout": true})
	if !ok {
		return pressure.Supply{}
	}
	total := v["pgscan_direct"] + v["pgscan_kswapd"] + v["pswpin"] + v["pswpout"]
	reclaimed.Lock()
	defer reclaimed.Unlock()
	switch elapsed := now.Sub(reclaimed.at); {
	case !reclaimed.ok || total < reclaimed.total || elapsed < 0:
		reclaimed.total, reclaimed.at, reclaimed.ok, reclaimed.known = total, now, true, false
	case elapsed >= reclaimWindow:
		rate := float64(total-reclaimed.total) / elapsed.Seconds()
		reclaimed.busy, reclaimed.known = rate >= reclaimPagesPerSecond, true
		reclaimed.total, reclaimed.at = total, now
	}
	if !reclaimed.known {
		return pressure.Supply{}
	}
	return pressure.Supply{Known: true, Reclaiming: reclaimed.busy, AvailablePct: 100 * float64(m["MemAvailable"]+(arc>>10)) / float64(m["MemTotal"])}
}

// Linux I/O readings come from delegated attempts outside the CPU scan.
func ReadForIO(roots []int) (Reading, error) { return Read(roots) }

func Read(roots []int) (Reading, error) {
	r := Reading{CPU: make(map[int]time.Duration), Memory: make(map[int]Footprint)}
	if len(roots) == 0 {
		return r, nil
	}
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return r, err
	}
	if len(entries) == 0 {
		return r, errors.New("empty /proc")
	}
	ids := targets(roots)
	r.Members = make(map[int][]int, len(roots))
	r.sessions = make(map[int]family, len(roots))
	read := func(name string, pid int, root bool) {
		b, err := os.ReadFile("/proc/" + name + "/stat")
		if err != nil {
			return
		}
		sid, cpu, ok := stat(string(b))
		if !ok {
			return
		}
		if root {
			if sid != pid {
				return
			}
		} else if _, ok := r.CPU[sid]; !ok {
			return
		}
		r.addCPU(sid, pid, cpu)
		r.Members[sid] = append(r.Members[sid], pid)
		if m, err := os.ReadFile("/proc/" + name + "/statm"); err == nil {
			bytes, _ := anonymous(string(m))
			f := r.Memory[sid]
			f.Bytes += bytes
			f.PIDs = append(f.PIDs, pid)
			r.Memory[sid] = f
		}
	}
	for _, pid := range roots {
		read(strconv.Itoa(pid), pid, true)
	}
	for _, entry := range entries {
		pid, err := strconv.Atoi(entry.Name())
		if err == nil && !ids[pid] {
			read(entry.Name(), pid, false)
		}
	}
	return r, nil
}

// CPUTicks reads each logical CPU's cumulative busy and idle ticks from
// /proc/stat, in CPU order. Idle is idle plus iowait, busy the rest of the
// first eight fields, as in ReadHost. Entries are by CPU number, so a reader
// can pair them by position: an offline CPU, missing from /proc/stat,
// reads 0 and 0.
func CPUTicks() (busy, idle []uint64, err error) {
	data, err := os.ReadFile("/proc/stat")
	if err != nil {
		return nil, nil, err
	}
	return cpuTicks(string(data))
}

func cpuTicks(data string) (busy, idle []uint64, err error) {
	lines := strings.Split(data, "\n")
	for _, line := range lines[min(1, len(lines)):] {
		if !strings.HasPrefix(line, "cpu") {
			break
		}
		fields := strings.Fields(line)
		n, err := strconv.Atoi(strings.TrimPrefix(fields[0], "cpu"))
		if len(fields) < 9 || err != nil || n < len(busy) || n >= 4096 {
			return nil, nil, errors.New("unexpected /proc/stat CPU line " + strconv.Quote(fields[0]))
		}
		for len(busy) < n {
			busy, idle = append(busy, 0), append(idle, 0)
		}
		var b, i uint64
		for k, f := range fields[1:9] {
			v, err := strconv.ParseUint(f, 10, 64)
			if err != nil {
				return nil, nil, err
			}
			if k == 3 || k == 4 {
				i += v
			} else {
				b += v
			}
		}
		busy, idle = append(busy, b), append(idle, i)
	}
	if len(busy) == 0 {
		return nil, nil, errors.New("no CPUs in /proc/stat")
	}
	return busy, idle, nil
}

func ReadHost() Counters {
	data, err := os.ReadFile("/proc/stat")
	if err != nil {
		return Counters{}
	}
	line, _, _ := strings.Cut(string(data), "\n")
	fields := strings.Fields(line)
	if len(fields) < 9 || fields[0] != "cpu" {
		return Counters{}
	}
	var c Counters
	for i, f := range fields[1:9] {
		v, err := strconv.ParseUint(f, 10, 64)
		if err != nil {
			return Counters{}
		}
		if i == 3 || i == 4 {
			c.idle += v
		} else {
			c.busy += v
		}
	}
	c.cpus = strings.Count(string(data), "\ncpu")
	c.at, c.runnable = time.Now(), runnable(string(data))
	return c
}

// runnable is procs_running, less the thread reading it, or -1.
func runnable(stat string) float64 {
	_, rest, ok := strings.Cut(stat, "\nprocs_running ")
	line, _, _ := strings.Cut(rest, "\n")
	n, err := strconv.ParseUint(line, 10, 32)
	if !ok || err != nil {
		return -1
	}
	return max(0, float64(n)-1)
}

// OOMKills is the host's count of processes the kernel killed for lack of
// memory, from /proc/vmstat. It serves pools without a cgroup of their own;
// such pools cannot set --memory-max, so no kill here is a task's own limit.
// PhysicalMemory is unused on Linux: cgroups enforce --memory-max there.
func PhysicalMemory() uint64 { return 0 }

func OOMKills() (uint64, bool) {
	data, err := os.ReadFile("/proc/vmstat")
	if err != nil {
		return 0, false
	}
	for _, line := range strings.Split(string(data), "\n") {
		if raw, ok := strings.CutPrefix(line, "oom_kill "); ok {
			v, err := strconv.ParseUint(strings.TrimSpace(raw), 10, 64)
			return v, err == nil
		}
	}
	return 0, false
}
