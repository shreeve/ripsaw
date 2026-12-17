package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/shreeve/ripsaw/internal/cgroup"
	"github.com/shreeve/ripsaw/internal/cpuset"
	"github.com/shreeve/ripsaw/internal/meter"
	"github.com/shreeve/ripsaw/internal/pool"
	"github.com/shreeve/ripsaw/internal/pressure"
)

type config struct {
	priorJobs     int
	priorStarts   uint64
	budget, limit int
	period, idle  time.Duration
	trace         bool
	autoCPUs      bool
	hostIdle      bool // cap available CPU by measured host idle
	disk          string
	groups        cgroup.Options
}

type server struct {
	executable    string
	upgrade       handoff
	reloading     bool
	upgradeClient *client
	watch         watchHub
	pool          *pool.Pool
	jobs          map[*pool.Job]*batch
	procs         map[*pool.Task]*process
	events        chan any
	closed        chan struct{}
	cfg           config
	groups        *cgroup.Manager
	capacity      cgroup.Capacity
	lastLimits    time.Time
	disk          diskMonitor
	scanErr       error
	host          *meter.Host
	coreClasses   []meter.CoreClass
	memory        pressure.Reading
	memorySince   time.Time
	starts        uint64
	done, failed  uint64 // terminal outcomes since this process started
	part          partition
	history       map[int]string // outcomes of recently finished jobs
}
type batch struct {
	submittedMS  int64
	firstStartMS int64
	diskNotified bool
	sums         finishedSums
	solo         *soloView
	client       *client
	result       reply
	after        []afterResult // prerequisites as they finished
	hostWide     string        // why a solo given --on still has the whole pool
}
type process struct {
	pid     int
	group   *cgroup.Attempt
	session meter.Session
	last    meter.Observation
	demand  *meter.Demand
	probe   meter.Probe
	members []int
	timer   *time.Timer
	stopped int
	moved   map[int]cpuset.Set // reserved CPUs taken from each thread
}
type exit struct {
	task           *pool.Task
	code           int
	cpu            time.Duration
	cleanup        error
	ended          time.Time
	waited, posted time.Time
}
type gone struct{ c *client }
type deadline struct {
	task *pool.Task
	hard bool
}

func startBackground(path string) error {
	service, err := systemdAutostart()
	if err != nil {
		return err
	}
	if service {
		return startUserService("/usr/bin/systemctl")
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	cmd := exec.Command(exe, "serve", "--idle", "1m", "--disk", startupDiskMode())
	cmd.Dir = "/"
	cmd.Env = []string{"RIPSAW_HOME=" + strings.TrimSuffix(path, "/pool.sock")}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return err
	}
	return cmd.Process.Release()
}

func (s *server) post(event any) bool {
	select {
	case s.events <- event:
		return true
	case <-s.closed:
		return false
	}
}

func (s *server) handle(conn *net.UnixConn, trace bool) {
	defer conn.Close()
	c := &client{conn: conn, out: make(chan reply, 8)}
	if trace {
		c.accepted = time.Now()
	}
	defer c.closeFiles()
	enc := json.NewEncoder(conn)
	if err := c.receive(); err != nil {
		enc.Encode(reply{Error: err.Error(), Code: 2})
		return
	}
	if c.Op == watchOp {
		s.watchConn(conn, c.IntervalMS)
		return
	}
	if c.Op == "upgrade-v1" && c.Release != releaseTag {
		if hash, err := binaryHash(s.executable); err != nil || hash != c.Digest {
			enc.Encode(reply{Code: 1, Error: "pool executable does not match the installed update"})
			return
		}
	}
	// Controller availability is fixed at startup. Refuse before a detached
	// request creates any output files, and before the job enters the queue.
	if c.Op == "run" && c.MemoryMax != 0 && !s.groups.CanLimitMemory() {
		enc.Encode(reply{Error: "--memory-max requires a delegated Linux pool with the memory controller", Code: 2})
		return
	}
	if trace {
		c.received = time.Now()
	}
	if c.Detach {
		s.detached(c, enc)
		return
	}
	if !s.post(c) {
		s.refuseDuringHandoff(conn, enc)
		return
	}
	go func() {
		// A JSON request's trailing newline may arrive after Decode returns.
		// Wait for EOF or a read error before treating the client as gone.
		io.Copy(io.Discard, conn)
		s.post(gone{c})
	}()
	for msg := range c.out {
		if msg.Status != nil {
			msg.Status.diagnostics(s.groups)
		}
		conn.SetWriteDeadline(time.Now().Add(2 * time.Second))
		if err := enc.Encode(msg); err != nil {
			conn.Close()
			// The loop still owns the file descriptors until it sends a final reply.
			for range c.out {
			}
			return
		}
	}
}

func (c *client) finish(r reply) { c.out <- r; close(c.out) }

func serve(path string, cfg config) error {
	return servePool(path, cfg, meter.ReadPressure)
}

func servePool(path string, cfg config, readPressure func() pressure.Reading) error {
	return serveWithMeters(path, cfg, readPressure, diskSample)
}

func serveWithMeters(path string, cfg config, readPressure func() pressure.Reading, readDisk diskReader) error {
	l, lock, err := listen(path)
	if err != nil {
		return err
	}
	return serveListener(l, lock, cfg, readPressure, readDisk)
}

func serveListener(l *net.UnixListener, lock *os.File, cfg config, readPressure func() pressure.Reading, readDisk diskReader) error {
	defer lock.Close()
	var err error
	s := &server{pool: pool.New(cfg.budget, cfg.limit, cfg.period), jobs: make(map[*pool.Job]*batch), procs: make(map[*pool.Task]*process), events: make(chan any), closed: make(chan struct{}), cfg: cfg}
	s.executable, _ = executablePath()
	s.starts = cfg.priorStarts
	s.pool.ResumeAfter(cfg.priorJobs)
	s.disk.read = readDisk
	s.groups, err = cgroup.Discover().Open(cfg.groups)
	if err != nil {
		l.Close()
		return err
	}
	s.refreshLimits()
	s.coreClasses = meter.CoreClasses()
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			conn, err := l.AcceptUnix()
			if err != nil {
				s.post(err)
				return
			}
			wg.Add(1)
			go func() { defer wg.Done(); s.handle(conn, cfg.trace) }()
		}
	}()
	err = s.loop(readPressure)
	var socket *os.File
	if s.reloading {
		socket, err = l.File()
		if err == nil {
			defer socket.Close()
			l.SetUnlinkOnClose(false)
		}
	}
	l.Close()
	close(s.closed)
	if c := s.upgradeClient; c != nil {
		// Only acknowledge after the old accept loop has stopped. The
		// client's verification request now queues on the inherited socket.
		if socket == nil {
			c.finish(reply{Code: 1, Error: "could not retain the pool socket"})
		} else {
			c.finish(reply{Reload: true})
		}
	}
	wg.Wait()
	err = errors.Join(err, s.groups.Close())
	if socket != nil {
		if err == nil {
			err = s.replaceProcess(socket, lock)
		}
		// A replaced file or an exec error must not strand the backlog.
		// The old image is still resident. Reopen it with the same settings.
		syscall.CloseOnExec(int(socket.Fd()))
		syscall.CloseOnExec(int(lock.Fd()))
		fmt.Fprintln(os.Stderr, "ripsaw: keeping previous pool after failed update:", err)
		raw, openErr := net.FileListener(socket)
		if openErr != nil {
			os.Remove(l.Addr().String())
			return errors.Join(err, openErr)
		}
		socket.Close()
		next := raw.(*net.UnixListener)
		next.SetUnlinkOnClose(true)
		s.cfg.priorJobs, s.cfg.priorStarts = s.pool.JobSequence(), s.starts
		return serveListener(next, lock, s.cfg, readPressure, readDisk)
	}
	return err
}

func (s *server) loop(readPressure func() pressure.Reading) error {
	defer s.watch.stop()
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer signal.Stop(signals)
	ticker := time.NewTicker(s.pool.Period)
	defer ticker.Stop()
	last := time.Now()
	// Read once before the first dispatch, then independently of the CPU
	// scan. A failed or empty process scan must not mask memory pressure.
	s.observeMemory(readPressure())
	counters := meter.ReadHost()
	stopping := false
	var failure error
	// A closed channel is always ready. A nil one disables the case.
	// After each launch give pending events a turn without forcing a wait.
	ready := make(chan struct{})
	close(ready)
	var refill <-chan struct{}
	for {
		select {
		case <-s.watch.tick:
			s.publish()
			continue
		case <-refill:
			refill = nil
		case <-signals:
			stopping = true
		case <-ticker.C:
			if time.Since(s.lastLimits) >= time.Second {
				s.refreshLimits()
			}
			s.observeMemory(readPressure())
			next := meter.ReadHost()
			s.host = next.Since(counters)
			counters = next
			if s.cfg.hostIdle && s.host != nil {
				s.pool.SetHostIdle(s.host.Idle, true)
			} else {
				s.pool.SetHostIdle(0, false)
			}
			if len(s.procs) > 0 {
				s.sample()
			}
			if now := time.Now(); s.part.cpus != nil {
				s.sweep(now, now.Sub(s.part.swept) >= time.Second)
			}
			s.trackShares(time.Now())
			if s.cfg.idle > 0 && len(s.jobs) == 0 && time.Since(last) >= s.cfg.idle {
				return nil
			}
		case event := <-s.events:
			// Observers neither reset idle expiry nor trigger a dispatch.
			switch v := event.(type) {
			case *watcher:
				if stopping {
					close(v.initial)
				} else {
					s.subscribe(v)
				}
				continue
			case watchGone:
				s.watch.leave(v.w)
				continue
			}
			last = time.Now()
			switch v := event.(type) {
			case error:
				failure = v
				stopping = true
			case *client:
				if stopping {
					v.finish(reply{Error: "pool shutting down", Code: 1})
					continue
				}
				period := s.pool.Period
				if s.request(v) {
					return nil
				}
				if period != s.pool.Period {
					ticker.Reset(s.pool.Period)
				}
			case gone:
				for j, b := range s.jobs {
					if b.client == v.c {
						s.cancel(j)
						break
					}
				}
			case exit:
				s.finished(v)
			case diskResult:
				s.acceptDisk(v, last)
			case deadline:
				s.stopTask(v.task, 124, v.hard)
			}
		}
		if !stopping && s.upgrade.Release != "" && len(s.jobs) == 0 {
			s.reloading = true
			return nil
		}
		if stopping {
			for j := range s.jobs {
				s.cancel(j)
			}
			if len(s.jobs) == 0 {
				return failure
			}
			continue
		}
		s.expireDisk(time.Now())
		s.syncPartition(time.Now())
		turns := s.pool.Turns()
		if t := s.pool.Next(time.Now()); t != nil {
			s.start(t)
			if turns == 1 && s.pool.Turns() == 0 {
				s.notifySolo()
			} else if turns > 1 && len(s.watch.clients) > 0 {
				s.watch.solo(s.soloStatus())
			}
			refill = ready
		} else {
			refill = nil
			s.trackDisk(time.Now())
		}
	}
}

func (s *server) request(c *client) (stop bool) {
	switch c.Op {
	case "upgrade-v1":
		result := s.scheduleUpgrade(c.request)
		if result.Reload {
			s.upgradeClient = c
		} else {
			c.finish(result)
		}
	case "run":
		dequeued := time.Now()
		notes, err := s.checkAfter(c.Spec.After)
		var hostWide string
		if err == nil && c.Affinity != "" {
			c.Spec.Pinned, err = cpuset.Parse(c.Affinity)
		}
		if err == nil && c.Reserve != "" {
			hostWide, err = reserveCPUs(&c.Spec, c.Reserve)
		}
		if err != nil {
			c.finish(reply{Error: err.Error(), Code: 2})
			return false
		}
		j := s.pool.Add(c.Spec)
		if s.watch.labels != nil {
			s.watch.labels[j.Label]++
		}
		if s.cfg.trace {
			fmt.Fprintf(os.Stderr, "%d recv job=%d received_ms=%d read_us=%d post_us=%d\n",
				dequeued.UnixMilli(), j.ID, c.received.UnixMilli(), c.received.Sub(c.accepted).Microseconds(), dequeued.Sub(c.received).Microseconds())
		}
		s.jobs[j] = &batch{client: c, submittedMS: dequeued.UnixMilli(), hostWide: hostWide}
		s.syncPartition(dequeued)
		if note := afterNote(j); note != "" {
			notes = append(notes, note)
		}
		if note := s.soloWarning(j, dequeued); note != "" {
			notes = append(notes, note)
		}
		if c.Detach {
			c.out <- reply{Detached: &receipt{ID: j.ID, Dir: c.outputDir, Notices: notes}}
		} else if c.Notices {
			for _, note := range notes {
				c.out <- reply{More: true, Notice: note}
			}
		}
		if s.pool.Solo() != nil {
			s.notifySolo()
		}
	case "status":
		c.finish(reply{Status: s.status()})
	case "set":
		if c.Changes == (changes{}) {
			c.finish(reply{Error: "no settings supplied", Code: 2})
			return false
		}
		cfg, err := s.cfg.apply(c.Changes, s.capacity.Affinity)
		if err != nil {
			c.finish(reply{Error: err.Error(), Code: 2})
			return false
		}
		if c.Changes.AutoCPUs {
			cfg.budget = s.capacity.Automatic
		}
		s.pool.Configure(cfg.budget, cfg.limit, cfg.period)
		if cfg.disk != s.cfg.disk {
			s.resetDisk()
		}
		s.cfg = cfg
		c.finish(reply{Status: s.status()})
	case "set-job":
		s.setJob(c)
	case "cancel-waiting":
		s.cancelWaiting(c)
	case "cancel":
		for j := range s.jobs {
			if j.ID == c.ID {
				s.cancel(j)
				c.finish(reply{})
				return false
			}
		}
		c.finish(reply{Error: "unknown job", Code: 1})
	case "stop":
		if len(s.jobs) > 0 {
			c.finish(reply{Error: "pool busy", Code: 1})
			return false
		}
		c.finish(reply{})
		return true
	default:
		c.finish(reply{Error: "unknown operation", Code: 2})
	}
	return false
}

func (s *server) cancel(j *pool.Job) {
	if j.Cancelled {
		return
	}
	b := s.jobs[j]
	b.result = reply{Code: 130, Error: "cancelled"}
	s.pool.Cancel(j)
	for t := range s.procs {
		if t.Job == j {
			s.stopTask(t, 130, false)
		}
	}
	s.complete(j)
}

func (s *server) stopTask(t *pool.Task, code int, hard bool) {
	r := s.procs[t]
	if r == nil {
		return
	}
	if hard {
		if r.group == nil || r.group.Kill() != nil {
			syscall.Kill(-r.pid, syscall.SIGKILL)
		}
		return
	}
	if r.stopped != 0 {
		return
	}
	r.stopped = code
	if r.timer != nil {
		r.timer.Stop()
	}
	syscall.Kill(-r.pid, syscall.SIGTERM)
	r.timer = time.AfterFunc(500*time.Millisecond, func() { s.post(deadline{t, true}) })
}

func (s *server) start(t *pool.Task) {
	s.endDiskWait(t.Job, t.Started)
	b := s.jobs[t.Job]
	c := b.client
	cmd := &exec.Cmd{Dir: c.Dir, Stdout: c.files[1], Stderr: c.files[2], SysProcAttr: &syscall.SysProcAttr{Setsid: true}}
	// Next marked a start under a reservation as away. Launch it so.
	cmd.Path, cmd.Args = s.awayArgs(t, c.Path, c.Args)
	if c.Spec.Count == 1 {
		cmd.Stdin = c.files[0]
	}
	cmd.Env = append(slices.Clip(c.Env),
		"RIPSAW_INDEX="+strconv.Itoa(t.Index),
		"RIPSAW_COUNT="+strconv.Itoa(c.Spec.Count),
		"RIPSAW_TRY="+strconv.Itoa(t.Try),
		"RIPSAW_JOB="+strconv.Itoa(t.Job.ID),
		"RIPSAW_ACTIVE=1")
	var launching time.Time
	if s.cfg.trace {
		launching = time.Now()
	}
	group, err := s.groups.Start(cmd, t.Job.Project, t.Job.Weight, c.MemoryMax)
	if err != nil {
		b.result = reply{Error: err.Error(), Code: 126}
		s.pool.Cancel(t.Job)
		s.finish(t, 126, 0)
		s.complete(t.Job)
		return
	}
	pid := cmd.Process.Pid
	if b.firstStartMS == 0 {
		b.firstStartMS = time.Now().UnixMilli()
	}
	s.starts++
	r := &process{pid: pid, group: group, probe: meter.NewProbe()}
	s.procs[t] = r
	if c.Timeout > 0 {
		r.timer = time.AfterFunc(c.Timeout, func() { s.post(deadline{t, false}) })
	}
	if s.cfg.trace {
		s.record("start", t, 0, fmt.Sprintf(" launch_us=%d", time.Since(launching).Microseconds()))
	}
	go func() {
		cmd.Wait()
		e := exit{task: t, code: 125, ended: time.Now()}
		if !launching.IsZero() {
			e.waited = time.Now()
		}
		if group != nil {
			e.cleanup = group.Drain()
		} else {
			syscall.Kill(-pid, syscall.SIGKILL)
		}
		state := cmd.ProcessState
		if state != nil {
			e.code = state.ExitCode()
			e.cpu = state.UserTime() + state.SystemTime()
			if status, ok := state.Sys().(syscall.WaitStatus); ok && status.Signaled() {
				e.code = 128 + int(status.Signal())
			}
		}
		if !launching.IsZero() {
			e.posted = time.Now()
		}
		s.post(e)
	}()
}

func (s *server) finished(e exit) {
	var postDelay time.Duration
	if s.cfg.trace {
		postDelay = time.Since(e.posted)
	}
	t := e.task
	r := s.procs[t]
	if r == nil {
		return
	}
	if r.timer != nil {
		r.timer.Stop()
	}
	if r.stopped != 0 {
		e.code = r.stopped
	}
	j := t.Job
	b := s.jobs[j]
	if r.group != nil {
		if total, ok := r.group.CPU(); ok {
			// The group already includes CPU time reported by Wait.
			e.cpu = max(e.cpu, total)
		}
		if err := errors.Join(e.cleanup, s.groups.Release(r.group)); err != nil {
			s.pool.Cancel(j)
			e.code = 125
			b.result = reply{Error: "cgroup cleanup failed: " + err.Error(), Code: e.code}
		}
	} else {
		e.cpu = r.session.Final(e.cpu)
	}
	delete(s.procs, t)
	measured := max(t.CPU, e.cpu)
	b.sums.add(e.ended.Sub(t.Started), measured, e.code)
	s.finish(t, e.code, e.cpu)
	delete(s.disk.evidence, t)
	if len(s.procs) == 0 {
		s.resetDisk()
	}
	if s.cfg.trace {
		// Finish applies a service floor to sub-millisecond commands. Keep
		// that fairness charge separate from actual CPU in the trace.
		s.record("exit", t, e.code, fmt.Sprintf(" cpu_us=%d service_us=%d drain_us=%d exit_post_us=%d",
			measured.Microseconds(), t.CPU.Microseconds(), e.posted.Sub(e.waited).Microseconds(), postDelay.Microseconds()))
	}
	if !j.Cancelled && e.code != 0 && t.Try > j.Retries {
		b.result.Code = 1
		if j.Count == 1 {
			b.result.Code = e.code
			// A program can itself exit 124. Only the pool's final
			// deadline should produce a timeout diagnostic.
			if r.stopped == 124 {
				b.result.Error = "timeout"
			}
		}
	}
	s.complete(j)
}

// finish counts terminal outcomes for the whole pool. A requeued retry is neither.
func (s *server) finish(t *pool.Task, code int, cpu time.Duration) {
	j := t.Job
	done, failed := j.Done, j.Failed
	s.pool.Finish(t, code, cpu)
	s.done += uint64(j.Done - done)
	s.failed += uint64(j.Failed - failed)
}

func (s *server) complete(j *pool.Job) {
	if b := s.jobs[j]; b != nil && j.Complete() {
		if j.Dropped > 0 {
			// cancel --waiting: a job with no failure ends as cancelled.
			if b.result.Code == 0 {
				b.result.Code = 130
			}
			b.result.Error = fmt.Sprintf("cancelled: %d done, %d failed, %d cancelled", j.Done, j.Failed, withdrawn(j))
		}
		b.result.Max, b.result.MaxLabel, b.result.Cancelled = j.Max, j.MaxLabel, withdrawn(j)
		s.watch.finished(j, b)
	}
	if j.Solo || s.pool.Solo() != nil {
		s.notifySolo()
	}
	if !j.Complete() {
		return
	}
	b := s.jobs[j]
	delete(s.jobs, j)
	s.released(j, b)
	b.result.After = b.after
	if b.solo != nil && b.solo.ID == j.ID {
		b.result.Notice = b.solo.title() + " ended."
	}
	if b.client.Progress {
		v := view(j)
		b.result.Update = &v
	}
	b.client.finish(b.result)
}

func (s *server) observeMemory(reading pressure.Reading) {
	s.pool.SetPressure(reading.State)
	if s.memory.State != reading.State {
		s.memorySince = time.Now()
		if s.cfg.trace {
			fmt.Fprintf(os.Stderr, "%d memory state=%s guarded=%t\n", s.memorySince.UnixMilli(), reading.State, s.pool.Guarded())
		}
	}
	s.memory = reading
}

func (s *server) sample() {
	ids := make([]int, 0, len(s.procs))
	for _, r := range s.procs {
		if r.group == nil {
			ids = append(ids, r.pid)
		}
	}
	now := time.Now()
	read := meter.Read
	due := s.disk.read != nil && s.diskDue(now)
	if due {
		read = meter.ReadForIO
	}
	reading, err := read(ids)
	if err != nil {
		reading = meter.Reading{}
	}
	if due {
		s.startDisk(now, reading.IO)
	}
	s.scanErr = err
	totals := make(map[*pool.Task]time.Duration, len(s.procs))
	for t, r := range s.procs {
		var cpu time.Duration
		var ok bool
		if r.group != nil {
			cpu, ok = r.group.CPU()
		} else {
			past := r.session.Rebases
			cpu, ok = r.session.Read(reading, r.pid)
			if s.cfg.trace && r.session.Rebases != past {
				s.record("rebase", t, 0, fmt.Sprintf(" count=%d", r.session.Rebases))
			}
		}
		if ok {
			totals[t] = cpu
		}
	}
	s.pool.Sample(now, totals)
	for t, r := range s.procs {
		r.members = reading.Members[r.pid]
		if t.Misses > 0 {
			r.demand, r.last = nil, meter.Observation{}
		} else if r.group == nil && t.SampledAt(now) {
			obs := reading.Observe(r.pid, now)
			r.demand, r.last = obs.Since(r.last), obs
		}
		if s.cfg.trace && t.Misses > 0 {
			reason := "missing"
			if err != nil && r.group == nil {
				reason = "scan"
			} else if _, ok := totals[t]; ok || r.session.Confirming() {
				reason = "decrease"
			}
			s.record("miss", t, 0, fmt.Sprintf(" misses=%d reason=%s", t.Misses, reason))
			if t.Misses == 3 {
				s.record("fallback", t, 0)
			}
		}
	}
	s.record("sample", nil, 0)
	for j, b := range s.jobs {
		if b.client.Progress && len(b.client.out) == 0 {
			v := s.jobView(j, now)
			b.client.out <- reply{Update: &v, More: true}
		}
	}
}

func (s *server) record(event string, t *pool.Task, code int, details ...string) {
	if !s.cfg.trace {
		return
	}
	id, index, attempt := 0, 0, 0
	if t != nil {
		id, index, attempt = t.Job.ID, t.Index, t.Try
	}
	fmt.Fprintf(os.Stderr, "%d %s job=%d index=%d try=%d code=%d balance=%s live=%d%s\n", time.Now().UnixMilli(), event, id, index, attempt, code, number(balanceValue(s.pool.Free())), len(s.procs), strings.Join(details, ""))
}
