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
	"path/filepath"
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
	diskReserve   uint64 // set --disk-reserve, or zero for the default margin
	groups        cgroup.Options
}

type server struct {
	physical      uint64    // macOS: physical memory, the default per-task ceiling
	began         time.Time // when this pool started, kept across in-place updates
	executable    string
	upgrade       handoff
	reloading     bool
	upgradeClient *client
	listener      *net.UnixListener
	socket        *os.File       // listener copy kept for the next image
	handlers      sync.WaitGroup // connection goroutines, including restored clients
	updateError   string         // why the last handover was rolled back
	stopRequested bool           // a stop signal arrived during the handover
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
	waitsAt       time.Time // trackWaits' last call
	disk          diskMonitor
	scanErr       error
	host          *meter.Host
	coreClasses   []meter.CoreClass
	memory        pressure.Reading
	memorySince   time.Time
	memoryAt      time.Time // the latest free memory reading
	spaceAt       time.Time // the latest free disk space reading
	lowDisk       lowDisk   // filesystems below the warning level (disk_low.go)
	// The last out-of-memory count, when a kill last held new work and
	// what ran out then: pressure.OOMPool or OOMHost.
	oomCount     uint64
	oomKnown     bool
	oomAt        time.Time
	oomScope     string
	starts       uint64
	done, failed uint64  // terminal outcomes since this process started
	tallies      tallies // each job's outcomes, finished runs included
	part         partition
	history      map[int]string // outcomes of recently finished jobs
	records      *jobLog        // durable record of ended jobs, for ripsaw history
	standing     *standingStore // weights and learned memory, kept beside the socket
	idleSet      *time.Duration // set --idle as kept in the state file, if ever set
}
type batch struct {
	submittedMS    int64
	firstStartMS   int64
	diskNotified   bool
	memoryNotified bool        // told its submitter that it waits for memory
	spaceNotified  bool        // told its submitter that it waits for disk space
	okExits        map[int]int // tasks that ended with a run --ok-exit code, by code
	okCode         int         // a single task's ok exit code, the client's exit status
	sums           finishedSums
	failures       []failure // latest tasks that failed for good
	solo           *soloView
	client         *client
	result         reply
	cleanup        string                   // the latest attempt cleanup failure, if any
	after          []afterResult            // prerequisites as they finished
	hostWide       string                   // why a solo given --on still has the whole pool
	pid            int                      // the submitting client, if the kernel said
	cancelledBy    *jobActor                // the client that cancelled it, if any
	waits          map[string]time.Duration // time with tasks waiting, by reason, for history
}
type process struct {
	pid        int
	group      *cgroup.Attempt
	session    meter.Session
	last       meter.Observation
	demand     *meter.Demand
	probe      meter.Probe
	members    []int
	timer      *time.Timer
	deadline   time.Time // the attempt's timeout, zero without -t
	stopped    int
	stoppedAt  time.Time          // SIGTERM sent, the hard kill follows 500 ms later
	reaped     *exit              // collected by the loop, group still draining
	overMemory bool               // macOS: stopped by the memory watchdog
	moved      map[int]cpuset.Set // reserved CPUs taken from each thread
}
type exit struct {
	task           *pool.Task
	code           int
	cpu            time.Duration
	peak           uint64 // the largest resident set the kernel saw, in bytes
	unknown        bool   // no exit status: code is the pool's 125
	cleanup        error
	ended          time.Time
	waited, posted time.Time
}

// exited means a child is waitable. The loop reaps it, so a handover can
// never discard an exit status held by a goroutine.
type exited struct{ task *pool.Task }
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
	// The pool runs without HOME, so the client reads the host's choices.
	// Idle exit is 1m unless set --idle kept another in the state file.
	idle := time.Minute
	if d := savedIdle(filepath.Join(filepath.Dir(path), standingFile)); d != nil {
		idle = *d
	}
	cmd := exec.Command(exe, "serve", "--idle", idle.String(), "--disk", startupDiskMode(),
		"--disk-reserve", strconv.FormatUint(startupDiskReserve(), 10))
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
	if c.Op == "run" && c.MemoryMax != 0 && !s.groups.CanLimitMemory() && !macWatchdog() {
		enc.Encode(reply{Error: "--memory-max requires a delegated Linux pool with the memory controller, or macOS", Code: 2})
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
	s.reply(c, enc)
}

// reply writes a client's messages until the loop closes its channel: after
// the final reply, or at a handover, which takes a copy of the connection.
func (s *server) reply(c *client, enc *json.Encoder) {
	conn := c.conn
	go func() {
		// A JSON request's trailing newline may arrive after Decode returns.
		// Wait for EOF or a read error before treating the client as gone.
		io.Copy(io.Discard, conn)
		s.post(gone{c})
	}()
	// Messages already queued are written before a handover. A client that
	// reads nothing for two seconds, suspended say, loses its connection
	// instead of stalling the switch, even if its run has already ended.
	written := make(chan struct{})
	defer close(written)
	go func() {
		select {
		case <-s.closed:
			if s.reloading {
				conn.SetWriteDeadline(time.Now().Add(2 * time.Second))
			}
		case <-written:
		}
	}()
	for msg := range c.out {
		if msg.Status != nil {
			msg.Status.diagnostics(s.groups)
		}
		// A run client that stops reading for a while, suspended or with
		// a full stderr pipe, keeps its job. The loop never blocks on it:
		// progress waits for an empty queue and notices leave the last
		// slot for the result. Only a closed connection cancels.
		if c.Op != "run" {
			conn.SetWriteDeadline(time.Now().Add(2 * time.Second))
		}
		if err := enc.Encode(msg); err != nil {
			c.broken.Store(true)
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
	return serveState(l, lock, cfg, nil, nil, readPressure, readDisk)
}

// serveState runs a pool, new or restored from a handover state. At an
// update it saves the state and replaces the program image. If the new
// image never starts, it restores the same state here and keeps serving.
func serveState(l *net.UnixListener, lock *os.File, cfg config, st *handoverState, open func(int) *os.File, readPressure func() pressure.Reading, readDisk diskReader) error {
	defer lock.Close()
	var err error
	s := &server{pool: pool.New(cfg.budget, cfg.limit, cfg.period), jobs: make(map[*pool.Job]*batch), procs: make(map[*pool.Task]*process), events: make(chan any), closed: make(chan struct{}), cfg: cfg, physical: meter.PhysicalMemory(), began: time.Now()}
	s.executable, _ = executablePath()
	s.listener = l
	s.records = openJobLog(filepath.Join(filepath.Dir(l.Addr().String()), historyFile), cfg.trace)
	s.standing = openStanding(standingPath(l))
	s.idleSet = savedIdle(s.standing.path) // kept as it is until set --idle
	s.starts = cfg.priorStarts
	s.pool.SetSpaceReserve(cfg.diskReserve)
	s.pool.ResumeAfter(cfg.priorJobs)
	s.disk.read = readDisk
	if st != nil && st.Groups != nil {
		// The kernel kept the work tree and its running attempts.
		s.groups, err = cgroup.Discover().Adopt(cfg.groups, st.Groups)
	} else {
		s.groups, err = cgroup.Discover().Open(cfg.groups)
	}
	if err != nil {
		l.Close()
		s.records.close()
		s.standing.close()
		return err
	}
	s.refreshLimits()
	s.coreClasses = meter.CoreClasses()
	if st == nil || st.Pool.Standing == nil {
		s.loadStanding() // a handover from a pool before v0.5.0 carries none
	}
	if st != nil {
		if err := s.restore(st, open); err != nil {
			l.Close()
			s.records.close()
			s.standing.close()
			return fmt.Errorf("restoring the handed over pool: %w", err)
		}
		// A pool before v0.5.5 handed over its set --job limits but left
		// them out of the file, so a crash before the next save lost them.
		s.saveStanding()
	}
	// The loop stops listening for signals when it returns. A stop signal
	// during a handover must still stop the pool, in whichever image serves.
	held := make(chan os.Signal, 1)
	signal.Notify(held, os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer signal.Stop(held)
	s.handlers.Add(1)
	go func() {
		defer s.handlers.Done()
		for {
			conn, err := l.AcceptUnix()
			if err != nil {
				s.post(err)
				return
			}
			s.handlers.Add(1)
			go func() { defer s.handlers.Done(); s.handle(conn, cfg.trace) }()
		}
	}()
	err = s.loop(readPressure)
	s.records.close() // no job ends in this image after the loop
	s.saveStanding()
	s.standing.close()
	if s.reloading {
		// The copy taken when the update was accepted keeps the socket
		// and its backlog. Connections queue there for the next image.
		l.SetUnlinkOnClose(false)
	}
	l.Close()
	close(s.closed)
	var next *handoverState
	var files []*os.File
	if s.reloading {
		next, files = s.save(lock)
	}
	if c := s.upgradeClient; c != nil {
		// Only acknowledge after the old accept loop has stopped. The
		// client's verification request now queues on the inherited socket.
		if s.reloading {
			c.finish(reply{Reload: true})
		} else {
			s.socket.Close()
			c.finish(reply{Code: 1, Error: "pool shutting down"})
		}
	}
	s.handlers.Wait()
	if next == nil {
		return errors.Join(err, s.groups.Close())
	}
	files = next.settle(files)
	err = s.handover(next, files, held)
	// The new image never started. Every descriptor and process is still
	// ours. Serve the saved state with this image and report why.
	fmt.Fprintln(os.Stderr, "ripsaw: keeping the previous pool after a failed update:", err)
	next.UpdateError = err.Error()
	select {
	case <-held:
		next.Stop = true
	default:
	}
	return rollback(next, lock, s.cfg, readPressure, readDisk)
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
	lowRequests := make(chan lowRequest, 1)
	go s.lowDisk.sample(lowRequests)
	defer close(lowRequests)
	stopping := s.stopRequested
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
				s.groups.Sweep()
				s.trackWaits(time.Now())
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
			s.learned(time.Now())
			s.checkDisk(time.Now(), lowRequests)
			// A standing job limit keeps an idle pool, so status still shows it.
			if s.cfg.idle > 0 && len(s.jobs) == 0 && time.Since(last) >= s.cfg.idle && len(s.pool.StandingLimits()) == 0 {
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
						s.cancel(j, "its client disconnected")
						break
					}
				}
			case exited:
				s.reap(v.task)
			case exit:
				s.finished(v)
			case diskResult:
				s.acceptDisk(v, last)
			case deadline:
				s.stopTask(v.task, 124, v.hard)
			}
		}
		if !stopping && s.upgradeClient != nil {
			// Hand over at once, busy or not. Nothing waits for idle.
			s.reloading = true
			return nil
		}
		if stopping {
			for j := range s.jobs {
				s.cancel(j, "the pool is shutting down")
			}
			if len(s.jobs) == 0 {
				return failure
			}
			continue
		}
		s.expireDisk(time.Now())
		s.syncPartition(time.Now())
		turns, interlude := s.pool.Turns(), !s.pool.InterludeEnds(time.Now()).IsZero()
		s.freshMemory(time.Now())
		s.freshSpace(time.Now())
		t := s.pool.Next(time.Now())
		if interlude && s.pool.InterludeEnds(time.Now()).IsZero() {
			s.notifySolo() // the next solo may take the pool now
		}
		if t != nil {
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
			// Keep a copy of the listener now. Without one there is no
			// handover, and the pool keeps serving as it is.
			sock, err := s.retainListener()
			if err == nil {
				s.socket, s.upgradeClient = sock, c
				return false
			}
			s.upgrade = handoff{}
			result = reply{Code: 1, Error: "could not retain the pool socket: " + err.Error()}
		}
		c.finish(result)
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
		if err == nil {
			err = c.diskDevice()
		}
		if err != nil {
			c.finish(reply{Error: err.Error(), Code: 2})
			return false
		}
		c.Spec.MemoryCap = c.memoryCap()
		j := s.pool.Add(c.Spec)
		s.tallies.submitted(j.Label, c.JobTotal, dequeued)
		if s.watch.labels != nil {
			s.watch.labels[j.Label]++
		}
		if s.cfg.trace {
			fmt.Fprintf(os.Stderr, "%d recv job=%d received_ms=%d read_us=%d post_us=%d\n",
				dequeued.UnixMilli(), j.ID, c.received.UnixMilli(), c.received.Sub(c.accepted).Microseconds(), dequeued.Sub(c.received).Microseconds())
		}
		s.jobs[j] = &batch{client: c, submittedMS: dequeued.UnixMilli(), hostWide: hostWide, pid: c.pid()}
		if j.DiskNeed > 0 {
			s.measureSpace(dequeued) // its filesystem may have no reading yet
		}
		s.syncPartition(dequeued)
		if note := afterNote(j); note != "" {
			notes = append(notes, note)
		}
		if note := s.soloWarning(j, dequeued); note != "" {
			notes = append(notes, note)
		}
		if c.Detach {
			c.out <- reply{Detached: &receipt{ID: j.ID, Dir: c.outputDir, Notices: notes}}
		} else {
			if c.Receipt {
				c.out <- reply{Accepted: j.ID, More: true}
			}
			if c.Notices {
				for _, note := range notes {
					c.out <- reply{More: true, Notice: note}
				}
			}
		}
		if s.pool.Solo() != nil {
			s.notifySolo()
		}
	case "status":
		c.finish(reply{Status: s.status()})
	case "cpu":
		c.finish(reply{CPU: s.cpuReading(c.pid())})
	case "set":
		d := c.Changes
		if d.ProjectWeight != nil {
			s.setProject(c)
			return false
		}
		if d == (changes{}) {
			c.finish(reply{Error: "no settings supplied", Code: 2})
			return false
		}
		// The pool keeps these itself, so they need no configuration check.
		rest := d
		rest.MaxWeight, rest.SoloGap = nil, nil
		cfg, err := s.cfg, error(nil)
		if rest != (changes{}) {
			cfg, err = s.cfg.apply(rest, s.capacity.Affinity)
		}
		switch {
		case err != nil:
		case d.MaxWeight != nil && (*d.MaxWeight < 1 || *d.MaxWeight > pool.WeightLimit):
			err = fmt.Errorf("--max-weight must be between 1 and %d", pool.WeightLimit)
		case d.SoloGap != nil && (*d.SoloGap < 0 || *d.SoloGap > pool.MaxSoloGap):
			err = fmt.Errorf("--solo-gap must be between 0 and %d", pool.MaxSoloGap)
		}
		if err != nil {
			c.finish(reply{Error: err.Error(), Code: 2})
			return false
		}
		if d.MaxWeight != nil {
			s.pool.SetMaxWeight(*d.MaxWeight)
			s.reweighGroups()
		}
		if d.SoloGap != nil {
			s.pool.SetSoloGap(*d.SoloGap)
			if s.pool.Solo() != nil {
				s.notifySolo()
			}
		}
		if d.Idle != nil {
			idle := cfg.idle
			s.idleSet = &idle // kept for the pools clients start later
		}
		if d.MaxWeight != nil || d.SoloGap != nil || d.Idle != nil {
			s.saveStanding()
		}
		if c.Changes.AutoCPUs {
			cfg.budget = s.capacity.Automatic
		}
		s.pool.Configure(cfg.budget, cfg.limit, cfg.period)
		if cfg.disk != s.cfg.disk {
			s.resetDisk()
		}
		if c.Changes.DiskReserve != nil {
			s.pool.SetSpaceReserve(cfg.diskReserve)
		}
		s.cfg = cfg
		c.finish(reply{Status: s.status()})
	case "set-job", "set-need":
		s.setJob(c)
	case "set-last":
		s.setLast(c)
	case "cancel-waiting":
		s.cancelWaiting(c)
	case "cancel":
		for j := range s.jobs {
			if j.ID == c.ID {
				if c.Spec.Label != "" && c.Spec.Label != j.Label {
					c.finish(reply{Error: fmt.Sprintf("run %d is now %s, not %s", j.ID, j.Label, c.Spec.Label), Code: 1})
					return false
				}
				s.jobs[j].cancelBy(c)
				s.cancel(j, "ripsaw cancel"+c.peer())
				c.finish(reply{})
				return false
			}
		}
		c.finish(reply{Error: "unknown run", Code: 1})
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

// Every early end names its cause, here and in the pool's log, so a caller
// whose stderr was lost can still be explained from the journal.
func (s *server) cancel(j *pool.Job, why string) {
	if j.Cancelled {
		return
	}
	b := s.jobs[j]
	b.result = reply{Code: 130, Error: "cancelled: " + why}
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
	if hard && r.reaped != nil {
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
	r.stopped, r.stoppedAt = code, time.Now()
	if r.timer != nil {
		r.timer.Stop()
	}
	if r.reaped != nil {
		return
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
		"RIPSAW_INDEX="+strconv.Itoa(c.IndexBase+t.Index),
		"RIPSAW_COUNT="+strconv.Itoa(c.countTotal()),
		"RIPSAW_TRY="+strconv.Itoa(t.Try),
		"RIPSAW_RUN="+strconv.Itoa(t.Job.ID),
		"RIPSAW_JOB="+strconv.Itoa(t.Job.ID), // the run ID, as before v0.5
		"RIPSAW_ACTIVE=1")
	var launching time.Time
	if s.cfg.trace {
		launching = time.Now()
	}
	hardMax := c.MemoryMax
	if !s.groups.CanLimitMemory() {
		hardMax = 0 // macOS: the memory watchdog enforces it while sampling
	}
	group, err := s.groups.Start(cmd, t.Job.Project, t.Job.Weight, hardMax)
	if err != nil {
		b.result = reply{Error: fmt.Sprintf("cannot launch task %d: %v", t.Index, err), Code: 126}
		s.pool.Cancel(t.Job)
		s.finish(t, 126, 0, time.Time{})
		s.complete(t.Job)
		return
	}
	pid := cmd.Process.Pid
	// The loop reaps with wait4. Drop the os package's handle without waiting.
	cmd.Process.Release()
	if b.firstStartMS == 0 {
		now := time.Now()
		b.firstStartMS = now.UnixMilli()
		s.tallies.started(t.Job.Label, now)
	}
	s.starts++
	r := &process{pid: pid, group: group, probe: meter.NewProbe()}
	s.procs[t] = r
	if c.Timeout > 0 {
		r.deadline = time.Now().Add(c.Timeout)
		r.timer = time.AfterFunc(c.Timeout, func() { s.post(deadline{t, false}) })
	}
	if s.cfg.trace {
		s.record("start", t, 0, fmt.Sprintf(" launch_us=%d", time.Since(launching).Microseconds()))
	}
	s.watchExit(t, pid)
}

func (s *server) watchExit(t *pool.Task, pid int) {
	go func() {
		awaitExit(pid)
		s.post(exited{t})
	}()
}

// reap collects a waitable child. Only the loop reaps, so at a handover
// every exit is either processed or still waiting for the next image.
func (s *server) reap(t *pool.Task) {
	r := s.procs[t]
	if r == nil || r.reaped != nil {
		return
	}
	var ws syscall.WaitStatus
	var ru syscall.Rusage
	pid, err := syscall.Wait4(r.pid, &ws, syscall.WNOHANG, &ru)
	for err == syscall.EINTR {
		pid, err = syscall.Wait4(r.pid, &ws, syscall.WNOHANG, &ru)
	}
	if err == nil && pid == 0 {
		s.watchExit(t, r.pid) // still running after a backstop wake-up
		return
	}
	e := exit{task: t, code: 125, ended: time.Now()}
	e.waited = e.ended
	if err != nil {
		e.unknown = true
		fmt.Fprintf(os.Stderr, "ripsaw: run %d task %d try %d: exit status unavailable: %v\n", t.Job.ID, t.Index, t.Try, err)
	} else {
		e.code = ws.ExitStatus()
		if ws.Signaled() {
			e.code = 128 + int(ws.Signal())
		}
		e.cpu = time.Duration(ru.Utime.Nano() + ru.Stime.Nano())
		e.peak = maxRSS(&ru)
	}
	r.reaped = &e
	s.drain(r, e)
}

// drain kills what the attempt left behind. A cgroup can take up to five
// seconds, so it waits off the loop. A session's group signal cannot block.
func (s *server) drain(r *process, e exit) {
	if r.group == nil {
		syscall.Kill(-r.pid, syscall.SIGKILL)
		e.posted = time.Now()
		s.finished(e)
		return
	}
	group := r.group
	go func() {
		e.cleanup = group.Drain()
		e.posted = time.Now()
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
	cleanup := e.cleanup
	memory := "" // why the attempt was killed for memory, if it was
	if r.overMemory {
		memory = memoryLimit
	}
	if r.group != nil {
		// The group's counts cover its whole life: only an attempt that
		// itself ended by SIGKILL, and not at the pool's own hand, died of
		// a kill there. A child killed hours earlier explains nothing.
		if e.code == codeMemory && r.stopped == 0 {
			memory = s.memoryKill(t, s.groups.Killed(r.group))
		}
		if total, ok := r.group.CPU(); ok {
			// The group already includes CPU time reported by Wait.
			e.cpu = max(e.cpu, total)
		}
		cleanup = errors.Join(cleanup, s.groups.Release(r.group))
	} else {
		e.cpu = r.session.Final(e.cpu)
	}
	if cleanup != nil {
		// A process stuck in uninterruptible I/O can outlive cgroup.kill.
		// Fail this attempt only. Its group lingers until Sweep removes it.
		// Cancelling here once ended 24962 with 19,654 tasks never started.
		e.code = 125
		b.cleanup = "cgroup cleanup failed: " + cleanup.Error()
		fmt.Fprintf(os.Stderr, "ripsaw: run %d (%s) task %d try %d: %s\n", j.ID, j.Label, t.Index, t.Try, b.cleanup)
	}
	delete(s.procs, t)
	t.Saw(e.peak) // a short task may exit before any sample
	// The pool counts a run --ok-exit code as success, unless the pool
	// itself produced the code: a timeout, a cancel, a memory kill, a
	// failed cleanup or a lost exit status stays a failure.
	code := e.code
	if code != 0 && r.stopped == 0 && memory == "" && cleanup == nil && !e.unknown && slices.Contains(b.client.OkExit, code) &&
		!(code == codeMemory && s.oomDuring(t.Started)) {
		code = 0
		if b.okExits == nil {
			b.okExits = make(map[int]int)
		}
		b.okExits[e.code]++
		if b.client.single() && !j.Cancelled {
			// The client still exits with the task's own code.
			b.result.Code, b.okCode = e.code, e.code
		}
	}
	measured := max(t.CPU, e.cpu)
	b.sums.add(e.ended.Sub(t.Started), measured, code)
	s.finish(t, code, e.cpu, e.ended)
	delete(s.disk.evidence, t)
	if len(s.procs) == 0 {
		s.resetDisk()
	}
	if s.cfg.trace {
		// Finish applies a service floor to sub-millisecond commands. Keep
		// that fairness charge separate from actual CPU in the trace.
		killed := ""
		if memory != "" {
			killed = " killed=" + strconv.Quote(memory)
		}
		s.record("exit", t, e.code, fmt.Sprintf(" cpu_us=%d service_us=%d drain_us=%d exit_post_us=%d%s",
			measured.Microseconds(), t.CPU.Microseconds(), e.posted.Sub(e.waited).Microseconds(), postDelay.Microseconds(), killed))
	}
	final := !j.Cancelled && code != 0 && t.Try > j.Retries
	if final {
		// A program can itself exit 124. Only the pool's final
		// deadline should produce a timeout diagnostic.
		why := memory
		if cleanup != nil {
			why = b.cleanup
		} else if why == "" && r.stopped == 124 {
			why = "timeout"
		}
		b.fail(t.Index, e.code, why)
		b.result.Code = 1
		if b.client.single() {
			b.result.Code, b.result.Error = e.code, why
		}
	}
	if memory != "" && !(final && b.client.single()) {
		s.tell(j, fmt.Sprintf("run %d task %d try %d killed: %s", j.ID, t.Index, t.Try, memory))
	}
	s.complete(j)
}

// finish counts terminal outcomes for the whole pool. A requeued retry is neither.
func (s *server) finish(t *pool.Task, code int, cpu time.Duration, ended time.Time) {
	j := t.Job
	done, failed := j.Done, j.Failed
	s.pool.FinishAt(t, code, cpu, ended)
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
		b.result.Max, b.result.MaxLabel, b.result.MemoryNeed, b.result.Cancelled = j.Max, s.pool.JobLabelLimit(j), j.Need(), withdrawn(j)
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
	s.tallies.ended(j.Label, j.Done, j.Failed, withdrawn(j), j.Cancelled, time.Now())
	if b.cleanup != "" && b.failed() && b.result.Error == "" {
		b.result.Error = "failed tasks include " + b.cleanup
	}
	if n := j.Unstarted(); n > 0 && j.Cancelled {
		b.result.Job, b.result.Unstarted = j.ID, n
		fmt.Fprintf(os.Stderr, "ripsaw: run %d (%s) ended early, %s. %d of %d tasks never started.\n", j.ID, j.Label, b.result.Error, n, j.Count)
	}
	s.released(j, b)
	s.recordJob(j, b)
	b.result.After = b.after
	if b.solo != nil && b.solo.ID == j.ID {
		b.result.Notice = b.solo.named(b.solo.title() + " ended.")
	}
	if b.client.Progress {
		v := view(j)
		b.result.Update = &v
	}
	b.client.finish(b.result)
}

// oomDuring says the pool saw an out-of-memory kill since start, so a
// SIGKILL may be the kernel's, not the command's own choice: run --ok-exit
// 137 never makes that a success. A pool with no kill count (macOS) cannot
// tell.
func (s *server) oomDuring(start time.Time) bool {
	if !s.oomAt.IsZero() && !s.oomAt.Before(start) {
		return true
	}
	n, _, ok := s.outOfMemory()
	return ok && s.oomKnown && n > s.oomCount
}

// outOfMemory reads the pool cgroup's own limit kills, or the host's kills
// when the pool has no cgroup that can carry a memory limit.
func (s *server) outOfMemory() (uint64, string, bool) {
	if n, ok := s.groups.OutOfMemory(); ok {
		return n, pressure.OOMPool, true
	}
	n, ok := meter.OOMKills()
	return n, pressure.OOMHost, ok
}

// Hold new work for a minute after an out-of-memory kill. The first reading
// only sets the baseline: kills before the pool started are history.
func (s *server) afterKills(reading pressure.Reading, now time.Time, n uint64, scope string, ok bool) pressure.Reading {
	if ok {
		if s.oomKnown && n > s.oomCount {
			s.oomAt, s.oomScope = now, scope
		}
		s.oomCount, s.oomKnown = n, true
	}
	if !s.oomAt.IsZero() && now.Sub(s.oomAt) < pressure.OOMHold {
		return reading.AfterOOM(s.oomScope)
	}
	return reading
}

// memoryLimit is the error of an attempt killed at its own --memory-max.
const memoryLimit = "memory limit"

// memoryKill names a Linux attempt's memory kill and logs it. A kill from
// above its own limit also holds new work, as the pool's out-of-memory
// count does: that count misses the host's kills, and a pool kill can
// reach the attempt's exit before the next sample.
func (s *server) memoryKill(t *pool.Task, k cgroup.Kill) string {
	var why, scope string
	switch k {
	case cgroup.LimitKill:
		why = memoryLimit
	case cgroup.PoolKill:
		why, scope = "pool out of memory", pressure.OOMPool
	case cgroup.HostKill:
		why, scope = "host out of memory", pressure.OOMHost
	default:
		return ""
	}
	if scope != "" {
		s.oomAt, s.oomScope = time.Now(), scope
	}
	fmt.Fprintf(os.Stderr, "ripsaw: run %d (%s) task %d try %d: killed by the kernel, %s\n", t.Job.ID, t.Job.Label, t.Index, t.Try, why)
	return why
}

func (s *server) observeMemory(reading pressure.Reading) {
	n, scope, ok := s.outOfMemory()
	reading = s.afterKills(reading, time.Now(), n, scope, ok)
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
		// Without the memory controller, the process scan measures memory.
		if r.group == nil || !s.groups.CanLimitMemory() {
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
	s.enforceMemory(reading, now)
	s.measureMemory(reading, now)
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
