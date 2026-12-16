package meter

import (
	"encoding/binary"
	"errors"
	"os"
	"strconv"
	"strings"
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

func CoreClasses() []CoreClass { return nil }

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
	return pressure.Linux(data)
}

// Linux I/O readings come from delegated attempts outside the CPU scan.
func ReadForIO(roots []int) (Reading, error) { return Read(roots) }

func Read(roots []int) (Reading, error) {
	r := Reading{CPU: make(map[int]time.Duration)}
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
