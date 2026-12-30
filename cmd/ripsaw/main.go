// Command ripsaw runs parallel command batches in a shared, per-user CPU budget.
package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/shreeve/ripsaw/internal/pool"
)

const usage = `Ripsaw • run commands against a shared CPU budget

  ripsaw run [-j project:name] [--name text] [-n count] [--max live] [--max-job live]
             [-r retries] [--ok-exit codes] [-t duration] [--weight n]
             [--memory-max size] [--memory-need size[!]] [--disk-need size] [--on cpus]
             [--solo [--why reason]] [--after RUN]... [--jobserver [--jobserver-max n]]
             [--progress | --detach] -- command [args...]
  ripsaw run --host NAME|auto [--tag T]... [--dir D] [run options] -- command [args...]
  ripsaw hosts [--json]
  ripsaw status [--json]
  ripsaw watch --jsonl [--interval 250ms|1s]
  ripsaw version
  ripsaw update [--app | --cli-only] [--drain DURATION]
  ripsaw cancel [--waiting] RUN [JOB]
  ripsaw history [-n N] [--json] [RUN]
  ripsaw set [--cpus n|auto] [--max n] [--sample 100ms] [--idle 1m] [--disk auto|observe|off]
             [--disk-reserve size|none] [--max-weight n] [--solo-gap pct] [--json]
  ripsaw set --run RUN [--max n|none] [--memory-need size[!]|none]
  ripsaw set --run RUN --last K [--json]
  ripsaw set --job project:name --max-job n|none
  ripsaw set --project name --weight n|none
  ripsaw serve [--cpus n|auto] [--max n] [--sample 100ms] [--idle 0] [--disk auto|observe|off] [--trace]
               [--host-idle=false] [--cgroup auto|required|off] [--cpu-max CPUs]
               [--memory-high bytes] [--disk-reserve size]
  ripsaw stop

A job is a project:name such as rig:views; each ripsaw run of it is a run
with its own ID, and a run has one or more tasks. Bare ripsaw, run and set
start a private pool if necessary. The command gets RIPSAW_INDEX (1-based),
RIPSAW_COUNT, RIPSAW_TRY and RIPSAW_RUN (also RIPSAW_JOB, the same run ID).
Names before v0.5 (-l, --label, --max-label, set --job RUN) still work.
Run a subcommand with -h to list its options.`

func main() { os.Exit(cli(os.Args[1:])) }
func fail(code int, err any) int {
	fmt.Fprintln(os.Stderr, "ripsaw:", err)
	return code
}

// note prints a pool notice, marked so a script can tell it from a failure.
// SOLO state lines keep their documented form, which harnesses match.
func note(text string) {
	if strings.HasPrefix(text, "SOLO job ") {
		fmt.Fprintln(os.Stderr, "ripsaw:", text)
		return
	}
	fmt.Fprintln(os.Stderr, "ripsaw: note:", text)
}

// hideAliases leaves flags kept for older scripts out of -h, which starts
// with header if given. They parse as before.
func hideAliases(f *flag.FlagSet, header string, hidden ...string) {
	f.Usage = func() {
		shown := flag.NewFlagSet(f.Name(), flag.ContinueOnError)
		shown.SetOutput(f.Output())
		f.VisitAll(func(fl *flag.Flag) {
			if !slices.Contains(hidden, fl.Name) {
				shown.Var(fl.Value, fl.Name, fl.Usage)
				shown.Lookup(fl.Name).DefValue = fl.DefValue
			}
		})
		if header == "" {
			header = "Usage of " + f.Name() + ":"
		}
		fmt.Fprintln(f.Output(), header)
		shown.PrintDefaults()
	}
}

func parse(f *flag.FlagSet, args []string) int {
	if err := f.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	return -1
}
func cli(args []string) int {
	bare := len(args) == 0
	if bare {
		args = []string{"status"}
	}
	if args[0] == "help" || args[0] == "-h" || args[0] == "--help" {
		fmt.Println(usage)
		return 0
	}
	r := request{Op: args[0]}
	f := flag.NewFlagSet(r.Op, flag.ContinueOnError)
	var asJSON bool
	switch r.Op {
	case "update":
		const updateUsage = "usage: ripsaw update [--app | --cli-only] [--drain DURATION]"
		drain := f.Duration("drain", 0, "for a pool before v0.2.2: wait this long for it to empty while new callers defer submission (e.g. 2m)")
		app := f.Bool("app", false, "install Ripsaw.app on macOS even if absent")
		cliOnly := f.Bool("cli-only", false, "skip the Mac app; a command inside the app only moves the pool to its version")
		f.Usage = func() {
			fmt.Fprintln(f.Output(), updateUsage)
			f.PrintDefaults()
		}
		if code := parse(f, args[1:]); code >= 0 {
			return code
		}
		if f.NArg() != 0 || (*app && *cliOnly) || *drain < 0 {
			return fail(2, updateUsage)
		}
		if err := update(*app, *cliOnly, *drain); err != nil {
			return fail(1, err)
		}
		return 0
	case "_resume":
		if err := resumePool(args[1:]); err != nil {
			return fail(1, err)
		}
		return 0
	case "_handover":
		if err := resumeHandover(args[1:]); err != nil {
			return fail(1, err)
		}
		return 0
	case "_handover-check":
		if err := checkHandover(); err != nil {
			return fail(1, err)
		}
		return 0
	case "watch":
		return watchCLI(f, args[1:])
	case "history":
		return historyCLI(f, args[1:])
	case "hosts":
		return hostsCLI(f, args[1:])
	case "_jobserver-fds":
		if len(args) < 4 || os.Getenv("RIPSAW_ACTIVE") != "1" {
			return fail(2, "use ripsaw run --jobserver")
		}
		return fail(126, execJobserverFDs(args[1], args[2], args[3:]))
	case "_exec-on", "_exec-away":
		if len(args) < 4 || os.Getenv("RIPSAW_ACTIVE") != "1" {
			return fail(2, "use ripsaw run --on")
		}
		return fail(126, execOn(args[1], args[2], args[3:], r.Op == "_exec-on"))
	case "serve", "set":
		cfg, code := settings(f, args[1:], &r, &asJSON)
		if code >= 0 {
			return code
		}
		if r.Op == "serve" {
			path, err := endpoint()
			if err != nil {
				return fail(1, err)
			}
			if err := serve(path, cfg); err != nil {
				return fail(1, err)
			}
			return 0
		}
	case "run":
		s := &r.Spec
		var on string
		var placed placement
		placed.flags(f)
		f.Func("after", "start only once run ID has finished, whatever its outcome (repeatable)", func(value string) error {
			id, err := strconv.Atoi(value)
			if err != nil || id <= 0 {
				return errors.New("expected a positive run ID")
			}
			s.After = append(s.After, id)
			return nil
		})
		f.Func("on", "Linux CPU list or named group for this command, e.g. 6 or 0-3; with --solo, reserve those CPUs", func(value string) error {
			if strings.TrimSpace(value) == "" {
				return errors.New("expected a CPU list or group name")
			}
			on = value
			return nil
		})
		// -l, --label and --max-label are the names before v0.5.
		for _, name := range []string{"j", "job", "l", "label"} {
			f.StringVar(&s.Label, name, "", "job name, project:name (default: the git project and the command's name)")
		}
		f.StringVar(&s.Name, "name", "", fmt.Sprintf("this run's own name in status and history, such as a test case, up to %d bytes; the job stays the same", pool.MaxName))
		f.Func("ok-exit", "exit codes that count as success for this run, e.g. 1,2,134: done, not failed, not retried, and a sample for learned memory (the client still exits with a single task's own code)", func(value string) (err error) {
			r.OkExit, err = okCodes(value)
			return err
		})
		f.IntVar(&s.Count, "n", 1, "number of tasks")
		f.IntVar(&s.Max, "max", 0, "at most this many live tasks for this run (zero for no limit)")
		for _, name := range []string{"max-job", "max-label"} {
			f.IntVar(&s.MaxLabel, name, 0, "limit live tasks across all runs of this job")
		}
		f.Func("memory-max", "hard memory limit per attempt, e.g. 512M or 8G (delegated Linux cgroup; checked every sample on macOS)", func(value string) (err error) {
			r.MemoryMax, err = memorySize(value)
			return err
		})
		f.Func("memory-need", "memory one task is expected to use, e.g. 6G: each start waits until that much is free (default: no check); learned from the job's tasks once five have run, unless pinned with a trailing ! (6G!)", func(value string) error {
			n, pinned, err := needSize(value)
			s.MemoryNeed, s.MemoryPinned = n, pinned
			return err
		})
		f.Func("disk-need", "most one task is expected to write to the working directory's filesystem, e.g. 5G: each start waits until that much is free (default: no check)", func(value string) error {
			n, err := memorySize(value)
			s.DiskNeed = uint64(n)
			return err
		})
		f.IntVar(&s.Weight, "weight", 1, "relative project weight, at most the pool's --max-weight (default 4) unless set --project sets one")
		f.IntVar(&s.Retries, "r", 0, "retry each failed task up to this many times")
		f.DurationVar(&r.Timeout, "t", 0, "per-attempt timeout, e.g. 30s or 5m")
		f.BoolVar(&s.Solo, "solo", false, "wait for running tasks to finish, then give this run the pool")
		f.StringVar(&r.Why, "why", "", "explain a solo request to everyone waiting")
		f.BoolVar(&r.Detach, "detach", false, "return the output directory once the pool accepts the run")
		f.BoolVar(&r.Progress, "progress", false, "show batch progress and throughput on stderr")
		f.IntVar(&r.IndexBase, "index-base", 0, "number this batch's tasks from B+1 in RIPSAW_INDEX, as one slice of a larger batch")
		f.IntVar(&r.CountTotal, "count-total", 0, "RIPSAW_COUNT for a slice: the size of the whole batch (default --index-base plus -n)")
		f.IntVar(&r.JobTotal, "job-total", 0, "tasks in the whole job, when it is submitted as several runs: gives the job a progress bar in the app")
		f.BoolVar(&r.chunk, "chunk", false, "internal: mark the pool's admission on stderr for a fan-out")
		jobserver := addJobserverFlags(f)
		hideAliases(f, "", "job", "l", "label", "max-label", "chunk")
		if code := parse(f, args[1:]); code >= 0 {
			return code
		}
		r.Args = f.Args()
		if len(r.Args) == 0 {
			return fail(2, "expected a command")
		}
		var err error
		r.Dir, err = os.Getwd()
		if err != nil {
			return fail(1, err)
		}
		if s.Label == "" {
			s.Label = projectName(r.Dir) + ":" + filepath.Base(r.Args[0])
		}
		s.Project, _, _ = strings.Cut(s.Label, ":")
		if err = validate(r); err != nil {
			return fail(2, err)
		}
		if code := placed.run(&r, on, f, args[1:]); code >= 0 {
			return code
		}
		r.Path, err = exec.LookPath(r.Args[0])
		if err != nil {
			return fail(127, err)
		}
		r.Path, err = filepath.Abs(r.Path)
		if err != nil {
			return fail(1, err)
		}
		r.Env = os.Environ()
		stop, err := jobserver.start(&r)
		if err != nil {
			return fail(2, err)
		}
		defer stop()
		if os.Getenv("RIPSAW_ACTIVE") == "1" {
			if on != "" {
				return fail(2, "request --on on the outermost run")
			}
			return nested(r)
		}
		if on != "" {
			cpus, err := resolveCPUs(on)
			if err != nil {
				return fail(2, err)
			}
			// A solo reserves the CPUs it runs on. Without pinning (macOS)
			// it stays host-wide, and the pool's notice says so.
			if s.Solo {
				r.Reserve = cpus
			}
			if err := place(&r, cpus); err != nil && !(s.Solo && errors.Is(err, errAffinity)) {
				return fail(2, err)
			}
		}
	case "version", "--version":
		if len(args) != 1 {
			return fail(2, "usage: ripsaw version")
		}
		fmt.Println("Client", buildVersion())
		if releaseTag != "" {
			defer fmt.Println("Release", releaseTag)
		}
		r.Op = "version"
	case "status":
		f.BoolVar(&asJSON, "json", false, "print machine-readable status")
		if code := parse(f, args[1:]); code >= 0 {
			return code
		}
		if f.NArg() != 0 {
			return fail(2, "unexpected arguments")
		}
	case "stop":
		if len(args) != 1 {
			return fail(2, "usage: ripsaw stop")
		}
	case "cancel":
		const cancelUsage = "usage: ripsaw cancel [--waiting] RUN [JOB]"
		rest := args[1:]
		if len(rest) > 0 && rest[0] == "--waiting" {
			// Running tasks continue.
			r.Op, rest = "cancel-waiting", rest[1:]
		}
		// With a job name, cancel only if the ID still names a run of that
		// job. IDs restart with the pool, so a viewer's ID can outlive its run.
		if len(rest) == 2 {
			r.Spec.Label, rest = rest[1], rest[:1]
		}
		if len(rest) != 1 {
			return fail(2, cancelUsage)
		}
		r.ID, _ = strconv.Atoi(rest[0])
		if r.ID <= 0 {
			return fail(2, "expected a positive run ID")
		}
		// The pool records who cancelled a run: this pid and directory.
		r.Dir, _ = os.Getwd()
	default:
		return fail(2, usage)
	}
	path, err := endpoint()
	if err != nil {
		return fail(1, err)
	}
	if r.Op == "run" {
		waitForDrain(path)
	}
	auto := bare || r.Op == "run" || r.Op == "set"
	c, err := connect(path, auto)
	if err != nil {
		if !auto && (errors.Is(err, syscall.ENOENT) || errors.Is(err, syscall.ECONNREFUSED)) {
			if r.Op == "version" {
				fmt.Println("Pool   not running")
				return 0
			}
			if r.Op == "status" {
				return noPool(asJSON)
			}
			return fail(1, "no running pool")
		}
		return fail(1, err)
	}
	code := call(c, r, asJSON)
	c.Close()
	if code != retryHandoff {
		return saved(r, code)
	}
	// Only an explicit refusal before admission is safe to replay. In
	// particular, a broken connection may mean a detached run already ran.
	if !auto {
		return fail(1, "pool updated, retry the command")
	}
	c, err = connect(path, true)
	if err != nil {
		return fail(1, err)
	}
	defer c.Close()
	if code = call(c, r, asJSON); code == retryHandoff {
		return fail(1, "pool updating, retry the command")
	}
	return saved(r, code)
}

// noPool answers status when no pool runs. That is normal: an idle pool
// exits, and none runs after a reboot until the first run starts one.
func noPool(asJSON bool) int {
	if !asJSON {
		fmt.Println("No pool running; the next ripsaw run starts one.")
		return 0
	}
	cpus := min(runtime.NumCPU(), runtime.GOMAXPROCS(0)) // the budget a pool started now would have
	v := idleStatus{ClientVersion: buildVersion(), ClientRelease: releaseTag, PoolVersion: buildVersion(), PoolRelease: releaseTag,
		Budget: cpus, Available: float64(cpus)}
	if err := json.NewEncoder(os.Stdout).Encode(v); err != nil {
		return fail(1, err)
	}
	return 0
}

// idleStatus is status --json without a pool. running tells it from a
// pool's status, which always has "running": true. A reader before v0.5.1
// (hosts, run --host auto) decodes it as a pool's status, so it also reads
// as an empty pool of this client's build with every CPU available.
type idleStatus struct {
	Running       bool    `json:"running"`
	Budget        int     `json:"budget"`
	Available     float64 `json:"available"`
	PoolVersion   string  `json:"pool_version"`
	PoolRelease   string  `json:"pool_release,omitempty"`
	ClientVersion string  `json:"client_version"`
	ClientRelease string  `json:"client_release,omitempty"`
}

// saved keeps a reserve the pool accepted for later pools. The client
// saves it: a pool it starts runs without HOME and cannot find the file.
func saved(r request, code int) int {
	if code != 0 || r.Op != "set" || r.Changes.DiskReserve == nil {
		return code
	}
	if err := saveDiskReserve(*r.Changes.DiskReserve); err != nil {
		return fail(1, fmt.Errorf("--disk-reserve applies until this pool exits, but was not saved: %w", err))
	}
	return code
}

func validate(r request) error {
	j := r.Spec
	if r.Detach && r.Progress {
		return errors.New("--detach and --progress cannot be combined")
	}
	if r.Why != "" && (!j.Solo || strings.TrimSpace(r.Why) == "" || len(r.Why) > 256 || strings.IndexFunc(r.Why, unicode.IsControl) >= 0) {
		return errors.New("--why needs --solo and a single line of text up to 256 bytes")
	}
	if len(j.Name) > pool.MaxName || strings.IndexFunc(j.Name, func(r rune) bool { return unicode.IsControl(r) || unicode.Is(unicode.Cf, r) }) >= 0 ||
		!utf8.ValidString(j.Name) {
		return fmt.Errorf("--name is one line of text up to %d bytes", pool.MaxName)
	}
	if len(r.OkExit) > 256 || slices.ContainsFunc(r.OkExit, func(code int) bool { return code < 1 || code > 255 }) {
		return errors.New("--ok-exit takes exit codes from 0 to 255")
	}
	if len(j.After) > 64 {
		return errors.New("at most 64 --after runs")
	}
	for _, id := range j.After {
		if id <= 0 {
			return errors.New("--after needs a positive run ID")
		}
	}
	if j.MemoryNeed > pool.MaxMemoryNeed {
		return errors.New("--memory-need is at most 1024T")
	}
	if r.MemoryMax > 0 && j.MemoryNeed > uint64(r.MemoryMax) {
		return errors.New("--memory-need cannot exceed --memory-max")
	}
	if j.DiskNeed > pool.MaxDiskNeed {
		return errors.New("--disk-need is at most 1024T")
	}
	if r.IndexBase < 0 || r.CountTotal != 0 && r.CountTotal < r.IndexBase+j.Count {
		return errors.New("--index-base must be at least 0, and --count-total at least --index-base plus -n")
	}
	if r.JobTotal < 0 || r.JobTotal != 0 && r.JobTotal < j.Count {
		return errors.New("--job-total must be at least -n")
	}
	if r.Reserve != "" && !j.Solo {
		return errors.New("only --solo reserves CPUs")
	}
	if j.Count < 1 || j.Max < 0 || j.MaxLabel < 0 || r.MemoryMax < 0 || j.Retries < 0 || j.Retries > 1000 || j.Weight < 1 || j.Weight > 10000 || r.Timeout < 0 {
		return errors.New("invalid count, limit, retries, weight or timeout")
	}
	if project, _, _ := strings.Cut(j.Label, ":"); !validJob(j.Label) || project != j.Project {
		return errors.New("expected a project:name job name")
	}
	return nil
}

// okCodes reads run --ok-exit: exit codes from 0 to 255, separated by
// commas. 0 always counts as success and is left out.
func okCodes(value string) ([]int, error) {
	var codes []int
	for _, field := range strings.Split(value, ",") {
		code, err := strconv.Atoi(strings.TrimSpace(field))
		if err != nil || code < 0 || code > 255 {
			return nil, errors.New("expected exit codes from 0 to 255, such as 1,2,134")
		}
		if code != 0 && !slices.Contains(codes, code) {
			codes = append(codes, code)
		}
	}
	slices.Sort(codes)
	return codes, nil
}

// validJob reports whether label is a job name: project:name, one line of
// at most 256 bytes.
func validJob(label string) bool {
	project, name, ok := strings.Cut(label, ":")
	return ok && project != "" && name != "" && len(label) <= 256 && strings.IndexFunc(label, unicode.IsControl) < 0
}

func projectName(dir string) string {
	for d := dir; d != filepath.Dir(d); d = filepath.Dir(d) {
		if _, err := os.Stat(filepath.Join(d, ".git")); err == nil {
			return filepath.Base(d)
		}
	}
	if dir == "/" {
		return "root"
	}
	return filepath.Base(dir)
}

const retryHandoff = -2

func runName(id int64) string {
	if id == 0 {
		return "the run"
	}
	return fmt.Sprintf("run %d", id)
}

func call(c *net.UnixConn, r request, asJSON bool) int {
	start := time.Now()
	version := r.Op == "version"
	if version {
		r.Op = "status" // Also understood by older pools.
	}
	if err := send(c, r); err != nil {
		return fail(1, err)
	}
	attached := r.Op == "run" && !r.Detach
	var job atomic.Int64
	if attached {
		// Say why the client is leaving before its job finished, then die
		// by the same signal as before so callers see the same status.
		signals := make(chan os.Signal, 1)
		signal.Notify(signals, syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP)
		defer signal.Stop(signals)
		go func() {
			sig, ok := <-signals
			if !ok {
				return
			}
			fmt.Fprintf(os.Stderr, "\nripsaw: %v received, leaving %s. The pool cancels a run whose client disconnects.\n", sig, runName(job.Load()))
			closeJobserver()
			signal.Reset(sig)
			syscall.Kill(os.Getpid(), sig.(syscall.Signal))
		}()
	}
	dec := json.NewDecoder(c)
	for first := true; ; first = false {
		var msg reply
		if err := dec.Decode(&msg); err != nil {
			if attached {
				return fail(1, fmt.Sprintf("lost the pool connection before %s finished (%v). The pool cancels a run whose client disconnects. Check ripsaw status", runName(job.Load()), err))
			}
			return fail(1, fmt.Errorf("lost pool: %w", err))
		}
		if first && msg.Retry {
			return retryHandoff
		}
		if msg.Accepted != 0 && msg.More {
			job.Store(int64(msg.Accepted))
			if r.chunk {
				os.Stderr.WriteString(admittedMarker)
			}
			continue
		}
		if msg.Handoff != nil && asJSON {
			if err := json.NewEncoder(os.Stdout).Encode(msg.Handoff); err != nil {
				return fail(1, err)
			}
			return msg.Code
		}
		if msg.Notice != "" {
			if r.Progress {
				fmt.Fprintln(os.Stderr)
			}
			if !msg.More { // a command's own answer, such as cancel's
				fmt.Fprintln(os.Stderr, "ripsaw:", msg.Notice)
			} else {
				note(msg.Notice)
				continue
			}
		}
		if j := msg.Update; j != nil {
			fmt.Fprintf(os.Stderr, "\r%s   %d/%d finished   %d live   %d failed   ", j.Label, j.Done+j.Failed, j.Total, j.Running, j.Failed)
			if j.Cancelled > 0 {
				fmt.Fprintf(os.Stderr, "%d cancelled   ", j.Cancelled)
			}
			fmt.Fprintf(os.Stderr, "%s tasks/s   ", number(roundAt(float64(j.Done+j.Failed)/time.Since(start).Seconds(), 10)))
			if j.DiskWaitMS != nil {
				fmt.Fprintf(os.Stderr, "waiting for disk I/O (%dms)   ", *j.DiskWaitMS)
			}
			if msg.More {
				continue
			}
		}
		if r.Progress {
			fmt.Fprintln(os.Stderr)
		}
		if msg.Error != "" {
			if len(r.OkExit) > 0 && msg.Code == 2 && (msg.Error == "unknown operation" || msg.Error == "unexpected file descriptors") {
				return fail(2, "the running pool does not support --ok-exit. Check ripsaw version")
			}
			if r.Changes.JobLast != nil && msg.Code == 2 && msg.Error == "unknown operation" {
				return fail(2, "the running pool does not support --last. Check ripsaw version")
			}
			// First: these send the request as set-weights, which an older
			// pool refuses whatever else it carries.
			if r.Changes.weights() && msg.Code == 2 && msg.Error == "unknown operation" {
				return fail(2, "the running pool does not support --project, --max-weight, --solo-gap or a pinned need. Check ripsaw version")
			}
			if r.Changes.DiskReserve != nil && msg.Code == 2 && msg.Error == "unknown operation" {
				return fail(2, "the running pool does not support --disk-reserve. Check ripsaw version")
			}
			if r.Changes.Disk != nil && msg.Code == 2 && msg.Error == "unknown operation" {
				return fail(2, "the running pool does not support --disk. Check ripsaw version")
			}
			if (r.Detach || r.Why != "") && msg.Code == 2 && (msg.Error == "unknown operation" || msg.Error == "unexpected file descriptors") {
				return fail(2, "the running pool does not support this request. Check ripsaw version")
			}
			if r.Spec.DiskNeed != 0 && msg.Code == 2 && (msg.Error == "unknown operation" || msg.Error == "unexpected file descriptors") {
				return fail(2, "the running pool does not support --disk-need. Check ripsaw version")
			}
			if r.Spec.MemoryNeed != 0 && msg.Code == 2 && (msg.Error == "unknown operation" || msg.Error == "unexpected file descriptors") {
				return fail(2, "the running pool does not support --memory-need. Check ripsaw version")
			}
			if r.limited() && msg.Code == 2 && msg.Error == "unexpected file descriptors" {
				return fail(2, "the running pool does not support these limits. Check ripsaw version")
			}
			if (r.Op == "cancel-waiting" || r.Changes.JobMax != nil || r.Changes.JobNeed != nil || r.Changes.LabelMax != nil) && msg.Code == 2 && msg.Error == "unknown operation" {
				return fail(2, "the running pool does not support this request. Check ripsaw version")
			}
			if (r.IndexBase != 0 || r.CountTotal != 0) && msg.Code == 2 && (msg.Error == "unknown operation" || msg.Error == "unexpected file descriptors") {
				return fail(2, "the running pool does not support --index-base or --count-total. Check ripsaw version")
			}
			if len(r.Spec.After) > 0 && msg.Code == 2 && msg.Error == "unknown operation" {
				return fail(2, "the running pool does not support --after. Check ripsaw version")
			}
			if r.Spec.Solo && msg.Code == 2 {
				return fail(2, fmt.Errorf("pool rejected --solo (%s). Check that the running pool supports --solo", msg.Error))
			}
			if msg.Unstarted > 0 {
				return fail(msg.Code, fmt.Sprintf("run %d ended early, %s. %d of %d tasks never started", msg.Job, msg.Error, msg.Unstarted, r.Spec.Count))
			}
			return fail(msg.Code, msg.Error)
		}
		if d := msg.Detached; d != nil {
			// "SOLO job N" and "detached job N" keep their v0.4 form
			// through v0.5.x: harnesses match them.
			if r.Spec.Solo {
				fmt.Fprintf(os.Stderr, "ripsaw: SOLO job %d requested for %s\n", d.ID, r.Spec.Label)
			}
			for _, notice := range d.Notices {
				note(notice)
			}
			fmt.Fprintln(os.Stderr, "ripsaw: detached job", d.ID)
			fmt.Println(d.Dir)
			return 0
		}
		if v := msg.Status; v != nil {
			v.fillOlder()
			if v.PendingRelease != "" {
				v.Draining = activeDrain(c.RemoteAddr().String())
			}
			if version {
				fmt.Println(v.versionLine())
				return msg.Code
			}
			if asJSON {
				v.Running = true // a pool before v0.5.1 sends no running field
				v.ClientVersion = buildVersion()
				v.ClientRelease = releaseTag
				if err := json.NewEncoder(os.Stdout).Encode(v); err != nil {
					return fail(1, err)
				}
			} else {
				v.write(os.Stdout)
			}
		}
		return msg.Code
	}
}

// A nested wrapper keeps the existing session. Waiting on a second queue
// while holding the last live slot would deadlock.
func nested(r request) int {
	if r.Spec.Solo {
		return fail(2, "request --solo on the outermost run")
	}
	if len(r.Spec.After) > 0 {
		return fail(2, "request --after on the outermost run")
	}
	if r.Spec.MemoryNeed != 0 || r.Spec.DiskNeed != 0 {
		return fail(2, "--memory-need and --disk-need apply only to the outermost run, which already admitted this task. Drop them inside a Ripsaw task")
	}
	if r.Spec.Count != 1 || r.Spec.Retries != 0 || r.Timeout != 0 || r.limited() || r.Detach || r.IndexBase != 0 || r.CountTotal != 0 {
		return fail(2, "nested runs support one direct command. Submit batches from outside the pool")
	}
	if err := syscall.Exec(r.Path, r.Args, r.Env); err != nil {
		return fail(126, err)
	}
	return 0
}
