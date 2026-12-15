package meter

import (
	"encoding/binary"
	"errors"
	"os"
	"strconv"
	"strings"
	"time"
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

func stat(line string) (int, time.Duration, bool) {
	// The command name can contain spaces, newlines and closing parentheses.
	i := strings.LastIndexByte(line, ')')
	if i < 0 {
		return 0, 0, false
	}
	fields := strings.Fields(line[i+1:])
	if len(fields) < 15 {
		return 0, 0, false
	}
	sid, err := strconv.Atoi(fields[3])
	if err != nil {
		return 0, 0, false
	}
	var total int64
	for _, s := range fields[11:15] {
		v, err := strconv.ParseInt(s, 10, 64)
		if err != nil || v < 0 {
			return 0, 0, false
		}
		total += v
	}
	return sid, time.Duration(total) * (time.Second / time.Duration(ticks)), true
}

func pressure() (high, unknown bool) {
	data, _ := os.ReadFile("/proc/pressure/memory")
	for _, line := range strings.Split(string(data), "\n") {
		if strings.HasPrefix(line, "some avg10=") {
			v, _, _ := strings.Cut(strings.TrimPrefix(line, "some avg10="), " ")
			pct, err := strconv.ParseFloat(v, 64)
			return err == nil && pct >= 10, err != nil
		}
	}
	return false, true
}

func Read(roots []int) (Reading, error) {
	r := Reading{CPU: make(map[int]time.Duration)}
	r.Pressure, r.PressureUnknown = pressure()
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
	read := func(name string, root int) {
		b, err := os.ReadFile("/proc/" + name + "/stat")
		if err != nil {
			return
		}
		sid, cpu, ok := stat(string(b))
		if !ok {
			return
		}
		if root != 0 {
			if sid == root {
				r.CPU[sid] = cpu
			}
		} else if _, ok := r.CPU[sid]; ok {
			r.CPU[sid] += cpu
		}
	}
	for _, pid := range roots {
		read(strconv.Itoa(pid), pid)
	}
	for _, entry := range entries {
		pid, err := strconv.Atoi(entry.Name())
		if err == nil && !ids[pid] {
			read(entry.Name(), 0)
		}
	}
	return r, nil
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
	return c
}
