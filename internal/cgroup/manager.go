package cgroup

import (
	"errors"
	"fmt"
	"io/fs"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
)

// These options belong to the pool, never to individual submissions.
type Options struct {
	Mode       string
	CPUMax     float64
	MemoryHigh int64
}

func (o Options) Validate() error {
	switch o.Mode {
	case "", "auto", "required", "off":
	default:
		return errors.New("--cgroup must be auto, required or off")
	}
	if o.Mode == "off" && (o.CPUMax != 0 || o.MemoryHigh != 0) {
		return errors.New("Linux resource limits require cgroups")
	}
	if math.IsNaN(o.CPUMax) || math.IsInf(o.CPUMax, 0) || o.CPUMax < 0 || (o.CPUMax > 0 && o.CPUMax < 0.01) || o.CPUMax > 1e6 {
		return errors.New("--cpu-max must be a finite CPU count of at least 0.01")
	}
	if o.MemoryHigh < 0 {
		return errors.New("--memory-high must be positive")
	}
	return nil
}

// Manager owns only the work subtree created for this pool. The event loop
// serializes project membership, while a waiter can drain its own attempt.
type Manager struct {
	Tree
	reason   string
	memory   bool
	projects map[string]*project
	// Attempt groups that still held a process after cgroup.kill, typically
	// one in uninterruptible I/O. Sweep removes each once it empties.
	lingering []string
}
type project struct {
	name, dir string
	live      int
}
type Attempt struct {
	dir     string
	project *project
	poolOOM uint64 // the pool cgroup's OutOfMemory count at the start
}

func (t Tree) Open(o Options) (*Manager, error) {
	if err := o.Validate(); err != nil {
		return nil, err
	}
	m := &Manager{Tree: t}
	var err error
	switch {
	case o.Mode == "off":
		m.reason = "disabled by operator"
	case runtime.GOOS != "linux":
		err = errors.New("cgroup v2 requires Linux")
	case t.dir == "":
		err = errors.New("no visible cgroup v2 hierarchy")
	case filepath.Base(t.dir) != "ripsaw-manager" || t.dir == t.root || filepath.Dir(t.dir) == t.root:
		err = errors.New("no dedicated ripsaw-manager subgroup")
	default:
		err = m.setup(o)
	}
	if err != nil {
		if o.Mode == "required" || o.CPUMax != 0 || o.MemoryHigh != 0 {
			return nil, fmt.Errorf("cgroup v2 required: %w", err)
		}
		m = &Manager{Tree: t, reason: err.Error()}
	}
	return m, nil
}

func (m *Manager) Enabled() bool { return m != nil && m.projects != nil }

func (m *Manager) CanLimitMemory() bool { return m.Enabled() && m.memory }

// OutOfMemory counts the times the pool's delegated cgroup (the parent of
// ripsaw-manager, such as ripsaw.service) hit its memory limit and the kernel
// had to kill a process: that group's local "oom" event. A task that only
// exceeded its own --memory-max is counted in its own group, not here.
func (m *Manager) OutOfMemory() (uint64, bool) {
	if !m.Enabled() {
		return 0, false
	}
	data, err := read(filepath.Dir(m.dir), "memory.events.local")
	if err != nil {
		return 0, false
	}
	return counter(data, "oom")
}

// Kill is why the kernel's OOM killer took a process of an attempt.
type Kill int

const (
	NoKill    Kill = iota
	LimitKill      // the attempt reached its own memory.max
	PoolKill       // the pool's cgroup reached its memory.max
	HostKill       // the host, or a group above the pool, ran out
)

// Killed reads an attempt's memory.events before its group is removed.
// Both counters are hierarchical: "oom" counts the times this group or one
// below it reached its own memory.max, and "oom_kill" counts processes in it
// killed by any OOM killer. A kill with no "oom" of its own came from above:
// the pool's limit if the pool's local count rose during the attempt, else
// the host. Without the memory controller nothing is known.
func (m *Manager) Killed(a *Attempt) Kill {
	if a == nil || !m.CanLimitMemory() {
		return NoKill
	}
	data, err := read(a.dir, "memory.events")
	if err != nil {
		return NoKill
	}
	kills, _ := counter(data, "oom_kill")
	own, _ := counter(data, "oom")
	switch {
	case kills == 0:
		return NoKill
	case own > 0:
		return LimitKill
	}
	if n, ok := m.OutOfMemory(); ok && n > a.poolOOM {
		return PoolKill
	}
	return HostKill
}

// SetWeight changes a project's cpu.weight while its attempts run. A
// project without live attempts gets its weight at its next start.
func (m *Manager) SetWeight(name string, weight int) {
	if p := m.projects[name]; m.Enabled() && p != nil {
		write(p.dir, "cpu.weight", strconv.Itoa(weight))
	}
}

// Only write existing kernel control files. Missing facilities must stay missing.
func write(dir, name, value string) error {
	f, err := os.OpenFile(filepath.Join(dir, name), os.O_WRONLY, 0)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = f.WriteString(value)
	return err
}

func read(dir, name string) (string, error) {
	b, err := os.ReadFile(filepath.Join(dir, name))
	return string(b), err
}

func enable(dir string, memory bool) error {
	control := "+cpu"
	if memory {
		control += " +memory"
	}
	return write(dir, "cgroup.subtree_control", control)
}

func (m *Manager) setup(o Options) error {
	// The manager must live in a dedicated leaf, never in a node that
	// distributes CPU. Do not move anything from an arbitrary shell scope.
	pids, err := read(m.dir, "cgroup.procs")
	if err != nil || !slices.Contains(strings.Fields(pids), strconv.Itoa(os.Getpid())) {
		return errors.New("cannot verify manager membership")
	}
	parent := filepath.Dir(m.dir)
	controllers, err := read(parent, "cgroup.controllers")
	if err != nil {
		return err
	}
	has := strings.Fields(controllers)
	if !slices.Contains(has, "cpu") {
		return errors.New("CPU controller unavailable")
	}
	m.memory = slices.Contains(has, "memory")
	if o.MemoryHigh != 0 && !m.memory {
		return errors.New("memory controller unavailable")
	}
	dir, err := os.MkdirTemp(parent, "ripsaw-work-")
	if err != nil {
		return err
	}
	m.dir = dir
	defer func() {
		if !m.Enabled() {
			os.Remove(dir)
		}
	}()
	if err := enable(parent, m.memory); err != nil {
		return err
	}
	if err := enable(dir, m.memory); err != nil {
		return err
	}

	// Try atomic placement and subtree kill on an expendable group before
	// accepting real work. A failed user command must never be run twice.
	probe, err := os.MkdirTemp(dir, "probe-")
	if err != nil {
		return err
	}
	defer os.Remove(probe)
	cmd := exec.Command("/proc/self/exe", "--help")
	cmd.Env = []string{}
	if err := startIn(cmd, probe); err != nil {
		return fmt.Errorf("cannot launch into cgroup: %w", err)
	}
	if err := cmd.Wait(); err != nil {
		return fmt.Errorf("cgroup launch check: %w", err)
	}
	a := &Attempt{dir: probe}
	if _, ok := a.CPU(); !ok {
		return errors.New("cgroup CPU usage unavailable")
	}
	if err := a.Kill(); err != nil {
		return err
	}
	if err := a.Drain(); err != nil {
		return err
	}
	if o.CPUMax != 0 {
		if err := write(dir, "cpu.max", fmt.Sprintf("%d 100000", int64(math.Round(o.CPUMax*100000)))); err != nil {
			return err
		}
	}
	if o.MemoryHigh != 0 {
		if err := write(dir, "memory.high", strconv.FormatInt(o.MemoryHigh, 10)); err != nil {
			return err
		}
	}
	m.projects = make(map[string]*project)
	return nil
}

// Names are map keys only. No user-controlled text goes into a kernel path.
func (m *Manager) Start(cmd *exec.Cmd, name string, weight int, memoryMax int64) (*Attempt, error) {
	if memoryMax < 0 || (memoryMax > 0 && !m.CanLimitMemory()) {
		return nil, errors.New("cannot enforce attempt memory limit")
	}
	if !m.Enabled() {
		return nil, cmd.Start()
	}
	p := m.projects[name]
	if p != nil && p.live == 0 {
		// Kept only for a lingering group. Apply the new batch's weight
		// as a fresh project would.
		if err := write(p.dir, "cpu.weight", strconv.Itoa(weight)); err != nil {
			return nil, err
		}
	}
	if p == nil {
		dir, err := os.MkdirTemp(m.dir, "project-")
		if err != nil {
			return nil, err
		}
		if err = write(dir, "cpu.weight", strconv.Itoa(weight)); err == nil {
			err = enable(dir, m.memory)
		}
		if err != nil {
			os.Remove(dir)
			return nil, err
		}
		p = &project{name: name, dir: dir}
		m.projects[name] = p
	}
	p.live++
	// A killed cgroup must never be reused for a retry.
	dir, err := os.MkdirTemp(p.dir, "attempt-")
	a := &Attempt{dir: dir, project: p}
	if m.memory {
		a.poolOOM, _ = m.OutOfMemory()
	}
	// Apply a requested ceiling before any code runs, including on retries.
	// Fail the whole attempt if only one child runs out of memory. Without
	// swap the ceiling stops the attempt instead of paging it out; a kernel
	// without swap accounting has no memory.swap.max.
	if err == nil && memoryMax > 0 {
		if err = write(dir, "memory.max", strconv.FormatInt(memoryMax, 10)); err == nil {
			err = write(dir, "memory.oom.group", "1")
		}
		if swap := write(dir, "memory.swap.max", "0"); err == nil && !errors.Is(swap, fs.ErrNotExist) {
			err = swap
		}
	}
	if err == nil {
		err = startIn(cmd, dir)
	}
	if err != nil {
		return nil, errors.Join(err, m.Release(a))
	}
	return a, nil
}

func (a *Attempt) Kill() error { return write(a.dir, "cgroup.kill", "1") }

func (a *Attempt) populated() (bool, error) {
	data, err := read(a.dir, "cgroup.events")
	if err != nil {
		return false, err
	}
	v, ok := counter(data, "populated")
	if !ok || v > 1 {
		return false, errors.New("invalid cgroup.events")
	}
	return v == 1, nil
}

// Drain completes before the event loop refunds tokens or starts a retry.
func (a *Attempt) Drain() error {
	if live, err := a.populated(); err != nil || !live {
		return err
	}
	if err := a.Kill(); err != nil {
		return err
	}
	return a.waitEmpty()
}

// Release frees the attempt's place in its project. An attempt group that
// cannot be removed yet is kept for Sweep and reported, but it is the
// attempt's failure only. A busy project directory is never an error.
func (m *Manager) Release(a *Attempt) error {
	var err error
	if a.dir != "" {
		if err = removeAttempt(a.dir); err != nil {
			m.lingering = append(m.lingering, a.dir)
		}
	}
	p := a.project
	p.live--
	m.tidy(p)
	return err
}

// A project directory goes once it has no live attempt and nothing lingers.
func (m *Manager) tidy(p *project) {
	if p.live > 0 || m.projects[p.name] != p {
		return
	}
	for _, dir := range m.lingering {
		if filepath.Dir(dir) == p.dir {
			return
		}
	}
	if os.Remove(p.dir) == nil || missing(p.dir) {
		delete(m.projects, p.name)
	}
}

func missing(dir string) bool {
	_, err := os.Stat(dir)
	return errors.Is(err, os.ErrNotExist)
}

// Sweep retries lingering groups and returns how many remain.
func (m *Manager) Sweep() int {
	if m == nil || len(m.lingering) == 0 {
		return 0
	}
	kept := m.lingering[:0]
	for _, dir := range m.lingering {
		if removeAttempt(dir) != nil && !missing(dir) {
			kept = append(kept, dir)
		}
	}
	m.lingering = kept
	for _, p := range m.projects {
		m.tidy(p)
	}
	return len(m.lingering)
}

// Lingering counts attempt groups that outlived their attempt.
func (m *Manager) Lingering() int {
	if m == nil {
		return 0
	}
	return len(m.lingering)
}

// cgroup.kill empties a subtree but leaves any directories created by
// workers. Remove only cgroup directories within this fresh attempt.
// The common case costs one rmdir. Never unlink kernel control files.
func removeAttempt(dir string) error {
	err := os.Remove(dir)
	if !errors.Is(err, syscall.EBUSY) && !errors.Is(err, syscall.ENOTEMPTY) {
		return err
	}
	children, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, entry := range children {
		if entry.IsDir() {
			if err := removeAttempt(filepath.Join(dir, entry.Name())); err != nil {
				return err
			}
		}
	}
	return os.Remove(dir)
}

func (m *Manager) Close() error {
	if !m.Enabled() {
		return nil
	}
	return os.Remove(m.dir)
}

// Saved names the work tree for an update handover. The kernel keeps the
// groups and their processes across exec. The next image needs only their
// paths, and adopts them instead of creating a second tree.
type Saved struct {
	Work      string         `json:"work"`
	Memory    bool           `json:"memory,omitempty"`
	Projects  []SavedProject `json:"projects,omitempty"`
	Lingering []string       `json:"lingering,omitempty"`
}

type SavedProject struct {
	Name string `json:"name"`
	Dir  string `json:"dir"`
	Live int    `json:"live"`
}

// Save returns nil for session accounting.
func (m *Manager) Save() *Saved {
	if !m.Enabled() {
		return nil
	}
	s := &Saved{Work: m.dir, Memory: m.memory, Lingering: slices.Clone(m.lingering)}
	for _, p := range m.projects {
		s.Projects = append(s.Projects, SavedProject{p.name, p.dir, p.live})
	}
	return s
}

// Dir identifies a running attempt in a handover.
func (a *Attempt) Dir() string {
	if a == nil {
		return ""
	}
	return a.dir
}

func within(dir, parent, prefix string) bool {
	return filepath.IsAbs(dir) && filepath.Clean(dir) == dir && filepath.Dir(dir) == parent &&
		strings.HasPrefix(filepath.Base(dir), prefix)
}

// Adopt takes over the work tree a previous image of this process created.
// It applies the same manager checks as Open and accepts only paths of the
// shape Open creates. Limits written to the tree stay as they are.
func (t Tree) Adopt(o Options, s *Saved) (*Manager, error) {
	if err := o.Validate(); err != nil {
		return nil, err
	}
	switch {
	case o.Mode == "off":
		return nil, errors.New("cannot adopt a cgroup tree with cgroups off")
	case runtime.GOOS != "linux":
		return nil, errors.New("cgroup v2 requires Linux")
	case filepath.Base(t.dir) != "ripsaw-manager" || t.dir == t.root || filepath.Dir(t.dir) == t.root:
		return nil, errors.New("no dedicated ripsaw-manager subgroup")
	}
	pids, err := read(t.dir, "cgroup.procs")
	if err != nil || !slices.Contains(strings.Fields(pids), strconv.Itoa(os.Getpid())) {
		return nil, errors.New("cannot verify manager membership")
	}
	if !within(s.Work, filepath.Dir(t.dir), "ripsaw-work-") {
		return nil, fmt.Errorf("unexpected work tree %q", s.Work)
	}
	if st, err := os.Stat(s.Work); err != nil || !st.IsDir() {
		return nil, fmt.Errorf("work tree %q: %w", s.Work, err)
	}
	m := &Manager{Tree: t, memory: s.Memory, projects: make(map[string]*project)}
	m.dir = s.Work
	for _, v := range s.Projects {
		if !within(v.Dir, s.Work, "project-") || v.Live < 0 || m.projects[v.Name] != nil {
			return nil, fmt.Errorf("unexpected project group %q", v.Dir)
		}
		m.projects[v.Name] = &project{name: v.Name, dir: v.Dir, live: v.Live}
	}
	for _, dir := range s.Lingering {
		if !within(dir, filepath.Dir(dir), "attempt-") || !within(filepath.Dir(dir), s.Work, "project-") {
			return nil, fmt.Errorf("unexpected attempt group %q", dir)
		}
		m.lingering = append(m.lingering, dir)
	}
	return m, nil
}

// Resume returns the handle of a running attempt in an adopted tree.
func (m *Manager) Resume(dir, name string) (*Attempt, error) {
	p := m.projects[name]
	if !m.Enabled() || p == nil || !within(dir, p.dir, "attempt-") {
		return nil, fmt.Errorf("unexpected attempt group %q", dir)
	}
	// A kill during the handover itself would be counted as the host's.
	a := &Attempt{dir: dir, project: p}
	if m.memory {
		a.poolOOM, _ = m.OutOfMemory()
	}
	return a, nil
}
