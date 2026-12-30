package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"syscall"
	"time"

	"github.com/shreeve/ripsaw/internal/cgroup"
	"github.com/shreeve/ripsaw/internal/cpuset"
	"github.com/shreeve/ripsaw/internal/meter"
	"github.com/shreeve/ripsaw/internal/pool"
	"github.com/shreeve/ripsaw/internal/pressure"
)

type handoff struct {
	Release, Digest string
}

// Pools of every version say this, and update looks for it.
const otherExecutable = "the pool uses a different executable"

// The pool can only re-exec its own installed path. Never use an executable
// supplied by a socket request. A busy pool hands over at once.
func (s *server) scheduleUpgrade(r request) reply {
	if s.executable == "" || s.executable != r.Path {
		return reply{Code: 1, Error: otherExecutable}
	}
	if r.Revision == buildVersion() && r.Release == releaseTag && releaseTag != "" {
		return reply{}
	}
	change, err := newer(releaseTag, r.Release)
	if err != nil || !change || len(r.Digest) != 64 {
		return reply{Code: 1, Error: "invalid pool update"}
	}
	s.upgrade = handoff{r.Release, r.Digest}
	return reply{Reload: true}
}

func (s *server) retainListener() (*os.File, error) {
	if s.listener == nil {
		return nil, errors.New("no listener")
	}
	return s.listener.File()
}

// After close(s.closed), an unposted request is known never to have been
// accepted by the scheduler. Tell its client explicitly, including --detach.
func (s *server) refuseDuringHandoff(c net.Conn, enc *json.Encoder) {
	if s.reloading {
		c.SetWriteDeadline(time.Now().Add(2 * time.Second))
		enc.Encode(reply{Retry: true, Code: 1, Error: "pool updating, request not submitted"})
	}
}

func (cfg config) resumeArgs() []string {
	args := []string{"--max", strconv.Itoa(cfg.limit), "--sample", cfg.period.String(), "--idle", cfg.idle.String(), "--disk", cfg.disk,
		"--cgroup", cfg.groups.Mode, "--cpu-max", strconv.FormatFloat(cfg.groups.CPUMax, 'g', -1, 64), "--memory-high", strconv.FormatInt(cfg.groups.MemoryHigh, 10)}
	if !cfg.autoCPUs {
		args = append(args, "--cpus", strconv.Itoa(cfg.budget))
	}
	// Always, zero too: without it the next image would read the saved file.
	args = append(args, "--disk-reserve", strconv.FormatUint(cfg.diskReserve, 10))
	if cfg.trace {
		args = append(args, "--trace")
	}
	if !cfg.hostIdle {
		args = append(args, "--host-idle=false")
	}
	return args
}

// handoverVersion names the state format. An image refuses any other in
// its check, before the old image commits to exec.
const handoverVersion = 1

// The whole pool between two events: settings, queue, live tasks, clients
// and the cgroup tree. File descriptors travel by number across exec.
type handoverState struct {
	Version     int           `json:"version"`
	Release     string        `json:"release"`
	Revision    string        `json:"revision"`
	Settings    []string      `json:"settings"`
	Listener    int           `json:"listener"`
	Lock        int           `json:"lock"`
	Starts      uint64        `json:"starts"`
	Done        uint64        `json:"done"`
	Failed      uint64        `json:"failed"`
	Began       int64         `json:"began_ms,omitempty"` // when the first pool of this line started
	Pool        pool.Saved    `json:"pool"`
	Jobs        []savedJob    `json:"jobs"`
	Tasks       []savedTask   `json:"tasks"` // in the order of Pool.Tasks
	Groups      *cgroup.Saved `json:"groups,omitempty"`
	UpdateError string        `json:"update_error,omitempty"`
	Stop        bool          `json:"stop,omitempty"` // a stop signal arrived during the handover
	// A partitioned solo's reservation in force, and outcomes of recently
	// finished jobs for a late --after.
	Reserved cpuset.Set     `json:"reserved,omitempty"`
	BaseCPUs cpuset.Set     `json:"base_cpus,omitempty"`
	History  map[int]string `json:"history,omitempty"`
	// Each job's outcomes so far, for its progress in the watch feed.
	Tallies map[string]savedTally `json:"tallies,omitempty"`
	clients map[int]*client       // the old image's clients by job, to settle their connections
	byFD    map[int]*os.File      // the old image's files, for a rollback in place
}

type savedJob struct {
	ID             int                      `json:"id"`
	Request        request                  `json:"request"`
	OutputDir      string                   `json:"output_dir,omitempty"`
	Conn           int                      `json:"conn"` // -1 for detached, or a connection lost in transit
	Files          []int                    `json:"files"`
	SubmittedMS    int64                    `json:"submitted_ms"`
	FirstStartMS   int64                    `json:"first_start_ms,omitempty"`
	DiskNotified   bool                     `json:"disk_notified,omitempty"`
	MemoryNotified bool                     `json:"memory_notified,omitempty"` // told it waits for memory
	SpaceNotified  bool                     `json:"space_notified,omitempty"`  // told it waits for disk space
	Sums           savedSums                `json:"sums"`
	Solo           *soloView                `json:"solo,omitempty"`
	Code           int                      `json:"code,omitempty"`
	Error          string                   `json:"error,omitempty"`
	Cleanup        string                   `json:"cleanup,omitempty"`
	Failures       []failure                `json:"failures,omitempty"`  // latest tasks that failed for good
	After          []afterResult            `json:"after,omitempty"`     // prerequisites as they finished
	HostWide       string                   `json:"host_wide,omitempty"` // why a solo given --on has the whole pool
	PID            int                      `json:"pid,omitempty"`       // the submitting client
	CancelledBy    *jobActor                `json:"cancelled_by,omitempty"`
	OkExits        map[int]int              `json:"ok_exits,omitempty"` // tasks that ended with a run --ok-exit code
	OkCode         int                      `json:"ok_code,omitempty"`  // a single task's ok exit code
	Waits          map[string]time.Duration `json:"waits,omitempty"`    // time with tasks waiting, by reason
}

type savedSums struct {
	N          int           `json:"n"`
	Fast       int           `json:"fast"`
	Wall       time.Duration `json:"wall"`
	CPU        time.Duration `json:"cpu"`
	BelowSince time.Time     `json:"below_since"`
}

type savedTask struct {
	PID       int        `json:"pid"`
	Group     string     `json:"group,omitempty"`
	Deadline  time.Time  `json:"deadline"`
	Stopped   int        `json:"stopped,omitempty"`
	StoppedAt time.Time  `json:"stopped_at"`
	Reaped    *savedExit `json:"reaped,omitempty"`
	// Reserved CPUs taken from each thread, to give back when the
	// partition ends.
	Moved map[int]cpuset.Set `json:"moved,omitempty"`
}

type savedExit struct {
	Code    int           `json:"code"`
	CPU     time.Duration `json:"cpu"`
	Ended   time.Time     `json:"ended"`
	Unknown bool          `json:"unknown,omitempty"` // no exit status, so code is the pool's 125
}

// save stops every client goroutine's use of its connection and files and
// records the pool. The loop has stopped, so nothing changes underneath.
// Exits that arrive now stay unreaped for the next image.
func (s *server) save(lock *os.File) (*handoverState, []*os.File) {
	st := &handoverState{Version: handoverVersion, Release: releaseTag, Revision: buildVersion(), Settings: s.cfg.resumeArgs(),
		Listener: int(s.socket.Fd()), Lock: int(lock.Fd()), Starts: s.starts, Done: s.done, Failed: s.failed, Began: s.began.UnixMilli(),
		Groups: s.groups.Save(), UpdateError: s.updateError, clients: map[int]*client{},
		Reserved: s.part.cpus, BaseCPUs: s.part.base, History: s.history, Tallies: s.tallies.save()}
	files := []*os.File{s.socket, lock}
	tasks := make([]*pool.Task, 0, len(s.procs))
	for t := range s.procs {
		tasks = append(tasks, t)
	}
	slices.SortFunc(tasks, func(a, b *pool.Task) int {
		if a.Job.ID != b.Job.ID {
			return a.Job.ID - b.Job.ID
		}
		return a.Index - b.Index
	})
	st.Pool = s.pool.Save(tasks)
	for _, t := range tasks {
		r := s.procs[t]
		if r.timer != nil {
			r.timer.Stop()
		}
		v := savedTask{PID: r.pid, Group: r.group.Dir(), Deadline: r.deadline, Stopped: r.stopped, StoppedAt: r.stoppedAt, Moved: r.moved}
		if e := r.reaped; e != nil {
			v.Reaped = &savedExit{e.code, e.cpu, e.ended, e.unknown}
		}
		st.Tasks = append(st.Tasks, v)
	}
	for _, j := range s.pool.Jobs {
		b := s.jobs[j]
		if b == nil {
			continue
		}
		c := b.client
		v := savedJob{ID: j.ID, Request: c.request, OutputDir: c.outputDir, Conn: -1, SubmittedMS: b.submittedMS,
			FirstStartMS: b.firstStartMS, DiskNotified: b.diskNotified, MemoryNotified: b.memoryNotified, SpaceNotified: b.spaceNotified, Solo: b.solo, Code: b.result.Code,
			Error: b.result.Error, Cleanup: b.cleanup, Failures: b.failures, After: b.after, HostWide: b.hostWide, Files: []int{},
			PID: b.pid, CancelledBy: b.cancelledBy, OkExits: b.okExits, OkCode: b.okCode, Waits: b.waits,
			Sums: savedSums{b.sums.n, b.sums.fast, b.sums.wall, b.sums.cpu, b.sums.belowSince}}
		if !c.Detach && c.conn != nil {
			if f, err := c.conn.File(); err == nil {
				if v.Conn = rawFD(f); v.Conn >= 0 {
					files = append(files, f)
				} else {
					f.Close()
				}
			}
		}
		for _, f := range c.files {
			v.Files = append(v.Files, int(f.Fd()))
			files = append(files, f)
		}
		c.files = nil
		st.clients[j.ID] = c
		close(c.out)
		st.Jobs = append(st.Jobs, v)
	}
	return st, files
}

// rawFD is f's descriptor, or -1. File.Fd would also make it blocking, and
// with it the connection it was copied from: a handler still reading that
// connection could then never be interrupted, and the handover would wait
// for it forever.
func rawFD(f *os.File) int {
	fd := -1
	if raw, err := f.SyscallConn(); err == nil {
		raw.Control(func(v uintptr) { fd = int(v) })
	}
	return fd
}

// settle runs after every old writer has returned. A connection whose
// queued messages could not be written is not handed on: the next image
// treats that job as disconnected.
func (st *handoverState) settle(files []*os.File) []*os.File {
	for i := range st.Jobs {
		v := &st.Jobs[i]
		if c := st.clients[v.ID]; v.Conn >= 0 && c.broken.Load() {
			files = slices.DeleteFunc(files, func(f *os.File) bool {
				if int(f.Fd()) == v.Conn {
					f.Close()
					return true
				}
				return false
			})
			v.Conn = -1
		}
	}
	st.byFD = make(map[int]*os.File, len(files))
	for _, f := range files {
		st.byFD[int(f.Fd())] = f
	}
	return files
}

// execHandover replaces the program image. Tests make it fail.
var execHandover = syscall.Exec

// handover checks the state with the new executable and replaces the
// image. It returns only if the new image never started.
func (s *server) handover(st *handoverState, files []*os.File, signals <-chan os.Signal) error {
	digest, err := binaryHash(s.executable)
	if err != nil {
		return err
	}
	if digest != s.upgrade.Digest {
		return errors.New("installed binary changed before the handover")
	}
	f, err := os.CreateTemp(filepath.Dir(s.listener.Addr().String()), ".handover-")
	if err != nil {
		return err
	}
	defer f.Close()
	os.Remove(f.Name())
	if err = json.NewEncoder(f).Encode(st); err != nil {
		return err
	}
	if err = checkWith(s.executable, f); err != nil {
		return fmt.Errorf("the new pool failed its handover check: %w", err)
	}
	select {
	case <-signals:
		// Stop in the new image, after its clients learn why.
		st.Stop = true
		if err = f.Truncate(0); err == nil {
			_, err = f.Seek(0, io.SeekStart)
		}
		if err == nil {
			err = json.NewEncoder(f).Encode(st)
		}
		if err != nil {
			return err
		}
	default:
	}
	if _, err = f.Seek(0, io.SeekStart); err != nil {
		return err
	}
	inherit := append(slices.Clip(files), f)
	for _, x := range inherit {
		if _, _, errno := syscall.Syscall(syscall.SYS_FCNTL, x.Fd(), syscall.F_SETFD, 0); errno != 0 {
			err = errno
			break
		}
	}
	if err == nil {
		args := []string{s.executable, "_handover", strconv.Itoa(int(f.Fd()))}
		err = execHandover(s.executable, args, os.Environ())
	}
	for _, x := range inherit {
		syscall.CloseOnExec(int(x.Fd()))
	}
	return err
}

// checkWith runs the new executable on the saved state, before anything
// is committed. It reads the state exactly as the new image will.
func checkWith(exe string, state *os.File) error {
	if _, err := state.Seek(0, io.SeekStart); err != nil {
		return err
	}
	var out bytes.Buffer
	cmd := exec.Command(exe, "_handover-check")
	cmd.Stdin, cmd.Stdout, cmd.Stderr = state, &out, &out
	if err := cmd.Start(); err != nil {
		return err
	}
	timer := time.AfterFunc(10*time.Second, func() { cmd.Process.Kill() })
	err := cmd.Wait()
	timer.Stop()
	if err != nil {
		return fmt.Errorf("%v: %s", err, bytes.TrimSpace(out.Bytes()))
	}
	return nil
}

func readHandover(r io.Reader) (*handoverState, config, error) {
	st := &handoverState{}
	if err := json.NewDecoder(io.LimitReader(r, 1<<30)).Decode(st); err != nil {
		return nil, config{}, err
	}
	if st.Version != handoverVersion {
		return nil, config{}, fmt.Errorf("unsupported handover state version %d", st.Version)
	}
	var jsonOutput bool
	cfg, code := settings(flag.NewFlagSet("serve", flag.ContinueOnError), st.Settings, &request{Op: "serve"}, &jsonOutput)
	if code >= 0 {
		return nil, config{}, errors.New("cannot recover server configuration")
	}
	return st, cfg, nil
}

// validate applies every check a restore makes that needs no descriptor.
func (st *handoverState) validate(cfg config) error {
	p := pool.New(max(1, cfg.budget), cfg.limit, cfg.period)
	jobs, tasks, err := p.Restore(st.Pool)
	if err != nil {
		return err
	}
	if len(tasks) != len(st.Tasks) || len(st.Jobs) != len(st.Pool.Jobs) {
		return errors.New("saved tasks or runs do not match the queue")
	}
	for _, v := range st.Jobs {
		if jobs[v.ID] == nil || v.Request.Op != "run" || len(v.Files) != 3 || validate(v.Request) != nil {
			return fmt.Errorf("invalid saved run %d", v.ID)
		}
	}
	var groups *cgroup.Manager
	if st.Groups != nil {
		if groups, err = cgroup.Discover().Adopt(cfg.groups, st.Groups); err != nil {
			return err
		}
	}
	for i, v := range st.Tasks {
		if v.PID <= 0 || (v.Group != "") != (st.Groups != nil) {
			return errors.New("invalid saved task")
		}
		if v.Group != "" {
			if _, err := groups.Resume(v.Group, tasks[i].Job.Project); err != nil {
				return err
			}
		}
	}
	return nil
}

// checkHandover is the new image's health check: run by the old image as
// a child, on the exact state it is about to hand over.
func checkHandover() error {
	st, cfg, err := readHandover(os.Stdin)
	if err != nil {
		return err
	}
	if err = st.validate(cfg); err != nil {
		return err
	}
	fmt.Println("handover state accepted by", buildVersion(), releaseTag)
	return nil
}

// restore rebuilds clients, jobs and live tasks. open turns a saved
// descriptor number into a file: a new one after exec, the original in a
// rollback.
func (s *server) restore(st *handoverState, open func(int) *os.File) error {
	jobs, tasks, err := s.pool.Restore(st.Pool)
	if err != nil {
		return err
	}
	if len(tasks) != len(st.Tasks) {
		return errors.New("saved tasks do not match the queue")
	}
	s.starts, s.done, s.failed, s.updateError = st.Starts, st.Done, st.Failed, st.UpdateError
	if st.Began > 0 {
		s.began = time.UnixMilli(st.Began)
	}
	s.stopRequested = st.Stop
	s.history = st.History
	// The reservation is already in force on the running tasks. Without
	// this, the first dispatch would sweep them again and lose the base.
	s.part = partition{cpus: st.Reserved, base: st.BaseCPUs}
	for _, v := range st.Jobs {
		j := jobs[v.ID]
		if j == nil {
			return fmt.Errorf("saved run %d not in the queue", v.ID)
		}
		c := &client{request: v.Request, outputDir: v.OutputDir, out: make(chan reply, 8)}
		j.MemoryCap = c.memoryCap() // a pool before v0.4.0 saved none
		for _, fd := range v.Files {
			c.files = append(c.files, open(fd))
		}
		s.jobs[j] = &batch{client: c, submittedMS: v.SubmittedMS, firstStartMS: v.FirstStartMS, diskNotified: v.DiskNotified, memoryNotified: v.MemoryNotified, spaceNotified: v.SpaceNotified,
			solo: v.Solo, result: reply{Code: v.Code, Error: v.Error}, cleanup: v.Cleanup, failures: v.Failures,
			after: v.After, hostWide: v.HostWide, pid: v.PID, cancelledBy: v.CancelledBy, okExits: v.OkExits, okCode: v.OkCode, waits: v.Waits,
			sums: finishedSums{v.Sums.N, v.Sums.Fast, v.Sums.Wall, v.Sums.CPU, v.Sums.BelowSince}}
		var conn *net.UnixConn
		if v.Conn >= 0 {
			f := open(v.Conn)
			raw, err := net.FileConn(f)
			f.Close()
			if err == nil {
				conn, _ = raw.(*net.UnixConn)
			}
		}
		s.handlers.Add(1)
		switch {
		case c.Detach:
			go func() {
				defer s.handlers.Done()
				s.awaitDetached(c, receipt{ID: j.ID, Dir: c.outputDir})
			}()
		case conn != nil:
			c.conn = conn
			go func() {
				defer s.handlers.Done()
				defer conn.Close()
				defer c.closeFiles()
				s.reply(c, json.NewEncoder(conn))
			}()
		default:
			// The connection did not survive. Treat it as a disconnect.
			go func() {
				defer s.handlers.Done()
				for range c.out {
				}
				c.closeFiles()
			}()
			go s.post(gone{c})
		}
	}
	outstanding := make([]string, 0, len(s.pool.Jobs))
	for _, j := range s.pool.Jobs {
		outstanding = append(outstanding, j.Label)
	}
	s.tallies.restore(st.Tallies, outstanding, time.Now())
	for i, v := range st.Tasks {
		t := tasks[i]
		r := &process{pid: v.PID, probe: meter.NewProbe(), deadline: v.Deadline, stopped: v.Stopped, stoppedAt: v.StoppedAt, moved: v.Moved}
		if v.Group != "" {
			if r.group, err = s.groups.Resume(v.Group, t.Job.Project); err != nil {
				return err
			}
		}
		s.procs[t] = r
		switch {
		case r.stopped != 0 && !r.stoppedAt.IsZero():
			r.timer = time.AfterFunc(time.Until(r.stoppedAt.Add(500*time.Millisecond)), func() { s.post(deadline{t, true}) })
		case !r.deadline.IsZero():
			r.timer = time.AfterFunc(time.Until(r.deadline), func() { s.post(deadline{t, false}) })
		}
		if e := v.Reaped; e != nil {
			x := exit{task: t, code: e.Code, cpu: e.CPU, ended: e.Ended, unknown: e.Unknown}
			r.reaped = &x
			if r.group != nil {
				group := r.group
				go func() {
					x.cleanup = group.Drain()
					s.post(x)
				}()
			} else {
				go s.post(x)
			}
			continue
		}
		s.watchExit(t, r.pid)
	}
	s.reweighGroups() // Restore applied --max-weight to busy projects
	return nil
}

// rollback serves the saved state in this image after a failed check or
// exec. Every descriptor is still open here.
func rollback(st *handoverState, lock *os.File, cfg config, readPressure func() pressure.Reading, readDisk diskReader) error {
	raw, err := net.FileListener(st.byFD[st.Listener])
	if err != nil {
		return err
	}
	st.byFD[st.Listener].Close()
	l := raw.(*net.UnixListener)
	l.SetUnlinkOnClose(true)
	return serveState(l, lock, cfg, st, func(fd int) *os.File { return st.byFD[fd] }, readPressure, readDisk)
}

// resumeHandover is the new image's entry point.
func resumeHandover(args []string) error {
	if len(args) != 1 {
		return errors.New("missing handover state")
	}
	fd, err := strconv.Atoi(args[0])
	if err != nil || fd < 3 {
		return errors.New("invalid handover state descriptor")
	}
	syscall.CloseOnExec(fd)
	f := os.NewFile(uintptr(fd), "handover")
	st, cfg, err := readHandover(f)
	f.Close()
	if err != nil {
		return err
	}
	open := func(fd int) *os.File {
		syscall.CloseOnExec(fd)
		return os.NewFile(uintptr(fd), "inherited")
	}
	lock := open(st.Lock)
	l, err := inheritListener(open(st.Listener), lock, st.Lock)
	if err != nil {
		return err
	}
	return serveState(l, lock, cfg, st, open, meter.ReadPressure, diskSample)
}

// inheritListener checks that the descriptors are this pool's socket and
// lock before serving on them.
func inheritListener(f, lock *os.File, lockFD int) (*net.UnixListener, error) {
	path, err := poolEndpoint(false)
	if err != nil {
		return nil, err
	}
	info, err := lock.Stat()
	if err != nil {
		return nil, err
	}
	original, err := os.Lstat(path + ".lock")
	if err != nil || !original.Mode().IsRegular() || !os.SameFile(info, original) {
		return nil, errors.New("pool lock changed")
	}
	if err = syscall.Flock(lockFD, syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return nil, err
	}
	raw, err := net.FileListener(f)
	f.Close()
	if err != nil {
		return nil, err
	}
	l, ok := raw.(*net.UnixListener)
	if !ok || l.Addr().String() != path {
		return nil, errors.New("unexpected inherited listener")
	}
	l.SetUnlinkOnClose(true)
	return l, nil
}

// resumePool accepts the idle handoff of pools before v0.2.2.
func resumePool(args []string) error {
	if len(args) < 4 {
		return errors.New("missing inherited pool descriptors")
	}
	a, e1 := strconv.Atoi(args[0])
	b, e2 := strconv.Atoi(args[1])
	if e1 != nil || e2 != nil || a < 3 || b < 3 || a == b {
		return errors.New("invalid inherited descriptors")
	}
	syscall.CloseOnExec(a)
	syscall.CloseOnExec(b)
	lock := os.NewFile(uintptr(b), "lock")
	l, err := inheritListener(os.NewFile(uintptr(a), "listener"), lock, b)
	if err != nil {
		return err
	}
	var jsonOutput bool
	cfg, code := settings(flag.NewFlagSet("serve", flag.ContinueOnError), args[4:], &request{Op: "serve"}, &jsonOutput)
	cfg.priorJobs, e1 = strconv.Atoi(args[2])
	cfg.priorStarts, e2 = strconv.ParseUint(args[3], 10, 64)
	if code >= 0 || e1 != nil || e2 != nil || cfg.priorJobs < 0 {
		l.Close()
		return fmt.Errorf("cannot recover server configuration")
	}
	return serveListener(l, lock, cfg, meter.ReadPressure, diskSample)
}
