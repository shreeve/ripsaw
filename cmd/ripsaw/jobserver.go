package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

// A GNU make jobserver for one `ripsaw run --jobserver` client. The task
// gets MAKEFLAGS with a FIFO (make 4.4's named-pipe style). Each token in the
// FIFO lets make, ninja or cargo run one more job beside its free one. The
// client tops the FIFO up while the pool has spare CPUs and nothing waits for
// them, and takes tokens back while the pool is over budget or other work
// waits. One FIFO per client, so a token a killed build leaks dies with it.

const jobserverTick = 500 * time.Millisecond

// cpuReading is what a jobserver asks the pool for, cheap enough to ask twice
// a second, unlike a full status.
type cpuReading struct {
	Available float64 `json:"available"` // the pool's available CPUs, as status reports them
	Contended bool    `json:"contended"` // a queued task waits for a CPU
	Running   int     `json:"running"`   // live tasks of the asking process's jobs
}

func (s *server) cpuReading(pid int) *cpuReading {
	p := s.pool
	r := &cpuReading{Available: balanceValue(p.Available()), Contended: p.Blocked() == "cpu" && p.NextUp() != nil}
	for j, b := range s.jobs {
		if pid != 0 && b.pid == pid {
			r.Running += j.Running
		}
	}
	return r
}

// tokenStep is the change in tokens out: positive to add, negative to take
// back. slots counts make's free job, so at most slots-1 tokens are out.
// Growth takes half the spare CPUs, so builds reading the same spare CPUs
// at once overshoot less; the next reading corrects the rest.
func tokenStep(r cpuReading, issued, slots int) int {
	owe := 0.0
	if r.Contended {
		owe = 1 - r.Available // enough for the waiting task to start
	} else if r.Available < 0 {
		owe = -r.Available
	}
	if owe > 0 {
		return -min(int(math.Ceil(owe)), issued)
	}
	if r.Contended || r.Running == 0 || r.Available < 1 {
		return 0
	}
	return min(max(1, int(r.Available/2)), slots-1-issued)
}

var errOldPool = errors.New("the running pool does not report CPUs to a jobserver, so the build runs one job at a time. Check ripsaw version")

type jobserver struct {
	dir, path string
	fd        int // the FIFO, read and write, nonblocking
	slots     int
	read      func() (cpuReading, error)
	issued    atomic.Int64
	started   atomic.Bool
	done      chan struct{}
	stopped   chan struct{}
	once      sync.Once
}

func openJobserver(slots int, read func() (cpuReading, error)) (*jobserver, error) {
	sweepJobservers()
	base := os.TempDir()
	if strings.ContainsAny(base, " \t\n\\") { // MAKEFLAGS splits on spaces
		base = "/tmp"
	}
	dir, err := os.MkdirTemp(base, fmt.Sprintf("ripsaw-jobserver-%d-", os.Getpid()))
	if err != nil {
		return nil, err
	}
	js := &jobserver{dir: dir, path: filepath.Join(dir, "fifo"), slots: slots, read: read,
		done: make(chan struct{}), stopped: make(chan struct{})}
	if err = syscall.Mkfifo(js.path, 0600); err == nil {
		js.fd, err = syscall.Open(js.path, syscall.O_RDWR|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0)
	}
	if err != nil {
		os.RemoveAll(dir)
		return nil, fmt.Errorf("jobserver: %w", err)
	}
	return js, nil
}

func (js *jobserver) Issued() int { return int(js.issued.Load()) }

// env gives the task the jobserver. Cargo reads CARGO_MAKEFLAGS first.
func (js *jobserver) env(env []string) []string {
	var out []string
	flags := ""
	for _, kv := range env {
		if v, ok := strings.CutPrefix(kv, "MAKEFLAGS="); ok {
			flags = v
		} else if !strings.HasPrefix(kv, "CARGO_MAKEFLAGS=") {
			out = append(out, kv)
		}
	}
	flags = makeflags(flags, js.path)
	return append(out, "MAKEFLAGS="+flags, "CARGO_MAKEFLAGS="+flags)
}

// makeflags keeps the caller's make options and variables but replaces any
// job count or jobserver with this one. A -jN on make's own command line
// still wins over MAKEFLAGS: make then warns and runs its own jobserver.
func makeflags(old, fifo string) string {
	var flags, vars []string
	words := strings.Fields(old)
	for i, w := range words {
		if w == "--" {
			vars = words[i:]
			break
		}
		if n, ok := strings.CutPrefix(w, "-j"); ok && (n == "" || isDigits(n)) ||
			w == "--jobs" || strings.HasPrefix(w, "--jobs=") || strings.HasPrefix(w, "--jobserver-") {
			continue
		}
		flags = append(flags, w)
	}
	// Make reads single-letter options from the first word, dash or not.
	at := 0
	if len(flags) > 0 && !strings.HasPrefix(flags[0], "--") && !strings.Contains(flags[0], "=") {
		at = 1
	}
	// No bare -j: make 3.81 ignores the FIFO but would take -j as no limit.
	ours := []string{"--jobserver-auth=fifo:" + fifo}
	out := append(append(append([]string{}, flags[:at]...), ours...), flags[at:]...)
	return strings.Join(append(out, vars...), " ")
}

func isDigits(s string) bool {
	_, err := strconv.ParseUint(s, 10, 32)
	return err == nil
}

func (js *jobserver) start(tick time.Duration) {
	js.started.Store(true)
	go js.loop(tick)
}

func (js *jobserver) loop(tick time.Duration) {
	defer close(js.stopped)
	for {
		select {
		case <-js.done:
			return
		default:
		}
		r, err := js.read()
		if errors.Is(err, errOldPool) {
			note(err.Error())
			return
		}
		if err == nil {
			step := tokenStep(r, js.Issued(), js.slots)
			if step > 0 && js.take() {
				syscall.Write(js.fd, []byte{'+'}) // a token sits unused: the build needs no more yet
				step = 0
			}
			if step > 0 {
				js.give(step)
			}
			if step < 0 && js.absorb(-step, time.Now().Add(tick)) {
				continue
			}
		}
		select {
		case <-js.done:
			return
		case <-time.After(tick):
		}
	}
}

// take reads one token if one is free.
func (js *jobserver) take() bool {
	var b [1]byte
	n, _ := syscall.Read(js.fd, b[:])
	return n == 1
}

func (js *jobserver) give(n int) {
	if w, _ := syscall.Write(js.fd, []byte(strings.Repeat("+", n))); w > 0 {
		js.issued.Add(int64(w))
	}
}

// absorb takes back up to n tokens as the build returns them, competing with
// its waiting jobs, until the deadline. It reports whether that took the whole
// tick, or the jobserver is closing.
func (js *jobserver) absorb(n int, deadline time.Time) bool {
	for n > 0 {
		if js.take() {
			js.issued.Add(-1)
			n--
			continue
		}
		select {
		case <-js.done:
			return true
		default:
		}
		left := time.Until(deadline)
		if left <= 0 {
			return true
		}
		waitReadable(js.fd, min(left, 50*time.Millisecond))
	}
	return false
}

// Close stops the controller and removes the FIFO. Tokens still in it go too.
func (js *jobserver) Close() {
	js.once.Do(func() {
		close(js.done)
		if js.started.Load() {
			<-js.stopped
		}
		syscall.Close(js.fd)
		os.RemoveAll(js.dir)
	})
}

// sweepJobservers removes FIFOs left by clients that died without cleaning
// up, such as by SIGKILL. The directory name carries the client's PID.
func sweepJobservers() {
	dirs, _ := filepath.Glob(filepath.Join(os.TempDir(), "ripsaw-jobserver-*"))
	for _, dir := range dirs {
		var pid int
		if _, err := fmt.Sscanf(filepath.Base(dir), "ripsaw-jobserver-%d-", &pid); err != nil || pid <= 0 {
			continue
		}
		st, err := os.Lstat(dir)
		if err != nil || !st.IsDir() || st.Sys().(*syscall.Stat_t).Uid != uint32(os.Geteuid()) {
			continue
		}
		if syscall.Kill(pid, 0) == syscall.ESRCH {
			os.RemoveAll(dir)
		}
	}
}

// The client's jobserver, closed before the client dies by a signal.
var openedJobserver atomic.Pointer[jobserver]

func closeJobserver() {
	if js := openedJobserver.Load(); js != nil {
		js.Close()
	}
}

type jobserverFlags struct {
	on    bool
	slots int
}

func addJobserverFlags(f *flag.FlagSet) *jobserverFlags {
	o := &jobserverFlags{slots: runtime.NumCPU()}
	f.BoolVar(&o.on, "jobserver", false, "give the command a GNU make jobserver (make 4.4+, ninja 1.13+, cargo) that follows the pool's spare CPUs")
	f.Func("jobserver-max", "most jobs the jobserver allows at once, the build's free job included (default: host CPUs; implies --jobserver)", func(v string) error {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 {
			return errors.New("expected a positive count")
		}
		o.on, o.slots = true, n
		return nil
	})
	return o
}

// start opens the jobserver for r and returns how to close it.
func (o *jobserverFlags) start(r *request) (func(), error) {
	if !o.on {
		return func() {}, nil
	}
	if os.Getenv("RIPSAW_ACTIVE") == "1" {
		return nil, errors.New("request --jobserver on the outermost run")
	}
	if r.Detach {
		return nil, errors.New("--jobserver needs the client attached, so it cannot be combined with --detach")
	}
	js, err := openJobserver(o.slots, askPool)
	if err != nil {
		return nil, err
	}
	r.Env = js.env(r.Env)
	js.start(jobserverTick)
	openedJobserver.Store(js)
	return js.Close, nil
}

// askPool asks the pool for one reading. The pool knows this client by its PID.
func askPool() (cpuReading, error) {
	path, err := poolEndpoint(false)
	if err != nil {
		return cpuReading{}, err
	}
	c, err := connect(path, false)
	if err != nil {
		return cpuReading{}, err
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(2 * time.Second))
	if err = send(c, request{Op: "cpu"}); err != nil {
		return cpuReading{}, err
	}
	var msg reply
	if err = json.NewDecoder(c).Decode(&msg); err != nil {
		return cpuReading{}, err
	}
	switch {
	case msg.CPU != nil:
		return *msg.CPU, nil
	case msg.Code == 2 && msg.Error == "unknown operation":
		return cpuReading{}, errOldPool
	}
	return cpuReading{}, errors.New("no reading") // e.g. a pool handing over
}
