package main

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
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
)

// Placement chooses a host at submission. Each pool stays the authority
// over its own host; there is no central scheduler.
type placement struct {
	host string // a name from the host list, or auto
	tags []string
	dir  string
}

func (p *placement) flags(f *flag.FlagSet) {
	f.StringVar(&p.host, "host", "", "run on this host from ~/.config/ripsaw/config.json, or auto: the host with the most CPUs to spare")
	f.Func("tag", "with --host auto, only hosts with this tag (repeatable)", func(v string) error {
		p.tags = append(p.tags, strings.ToLower(strings.TrimSpace(v)))
		return nil
	})
	f.StringVar(&p.dir, "dir", "", "with --host, run in this directory there")
}

var placementFlags = map[string]bool{"host": true, "tag": true, "dir": true}

// The job name always travels as -l, which every version understands.
var jobFlags = map[string]bool{"j": true, "job": true, "l": true, "label": true}

const (
	localBonus = 1 // CPUs a remote host must beat the local one by
	inFlight   = 2 // chunks a host runs at once, so it never idles through one's tail
)

// run places a parsed run. It returns -1 when the run belongs here.
func (p *placement) run(r *request, on string, f *flag.FlagSet, raw []string) int {
	if p.host == "" {
		if len(p.tags) > 0 || p.dir != "" {
			return fail(2, "--tag and --dir need --host")
		}
		return -1
	}
	if os.Getenv("RIPSAW_ACTIVE") == "1" {
		return fail(2, "request --host on the outermost run")
	}
	auto := p.host == "auto"
	if len(p.tags) > 0 && !auto {
		return fail(2, "--tag needs --host auto")
	}
	if auto && (r.Spec.Solo || len(r.Spec.After) > 0 || on != "" || r.IndexBase != 0 || r.CountTotal != 0 || r.JobTotal != 0) {
		return fail(2, "--host auto does not choose for --solo, --after, --on, --index-base, --count-total or --job-total, which name one host's CPUs, runs or tasks. Name the host")
	}
	hosts, err := loadHosts()
	if err != nil {
		return fail(1, err)
	}
	var chosen []hostView
	if auto {
		need := cmp.Or(r.Spec.MemoryNeed, uint64(r.MemoryMax))
		ranked, msg, err := rankHosts(queryHosts(hosts, hostsTimeout), need, p.tags)
		if err != nil {
			return fail(1, err)
		}
		if msg != "" {
			note(msg)
		}
		var old []string
		chosen, old = participants(ranked, r.Spec.Count)
		if len(old) > 0 {
			note(fmt.Sprintf("left out of the fan-out, since a share needs v0.5.0 or later: %s", strings.Join(old, ", ")))
		}
	} else {
		i := slices.IndexFunc(hosts, func(h host) bool { return strings.EqualFold(h.Name, p.host) || strings.EqualFold(h.SSH, p.host) })
		if i < 0 {
			return fail(2, fmt.Sprintf("unknown host %q. See ripsaw hosts", p.host))
		}
		chosen = []hostView{{Name: hosts[i].Name, Local: hosts[i].Local, host: hosts[i]}}
	}
	if len(chosen) > 1 && (r.Detach || r.Progress || r.Spec.Max > 0) {
		return fail(2, "--detach, --progress and --max apply to one host. Name the host, or drop them to fan out")
	}
	args := append(append([]string{"run"}, forwarded(f, raw)...), "-l", r.Spec.Label)
	if len(chosen) > 1 {
		return p.fanOut(chosen, r, args)
	}
	h := chosen[0]
	if auto {
		fmt.Fprintf(os.Stderr, "ripsaw: --host auto chose %s: %s CPUs available, %d tasks waiting\n", h.Name, decimal(h.Available), h.Waiting)
	}
	if h.Local {
		if p.dir != "" {
			r.Dir = localDir(p.dir)
		}
		return -1
	}
	ctx, done := leaveOnSignal()
	code, err := runOn(ctx, hostShell, h.host, runScript(h.host, r.Dir, home(), p.dir, append(append(args, "--"), r.Args...), true), os.Stdout, os.Stderr)
	done()
	if err != nil {
		return fail(code, err)
	}
	return code
}

// forwarded is the run's own flags as given, less the placement flags, the
// job name (the caller adds -l) and the terminator, in names an older
// ripsaw on the host understands.
func forwarded(f *flag.FlagSet, raw []string) []string {
	raw = raw[:len(raw)-f.NArg()]
	var out []string
	for i := 0; i < len(raw) && raw[i] != "--"; i++ {
		name, _, inline := strings.Cut(strings.TrimLeft(raw[i], "-"), "=")
		fl := f.Lookup(name)
		b, isBool := fl.Value.(interface{ IsBoolFlag() bool })
		takes := !inline && !(isBool && b.IsBoolFlag())
		switch {
		case placementFlags[name] || jobFlags[name]:
		case name == "max-job":
			// The v0.4 name, so an older ripsaw on the host understands it.
			out = append(out, strings.Replace(raw[i], "max-job", "max-label", 1))
			if takes {
				out = append(out, raw[i+1])
			}
		default:
			out = append(out, raw[i])
			if takes {
				out = append(out, raw[i+1])
			}
		}
		if takes {
			i++
		}
	}
	return out
}

// rankHosts orders the hosts that can take a job, best first: available
// CPUs less waiting tasks, with a bonus for the local host. A host must be
// reachable, not paused, not held by a host-wide solo, carry every tag and
// have memory for the need. If memory alone rules out every host, the job
// queues on the one with the most to spare, and note says so.
func rankHosts(views []hostView, need uint64, tags []string) ([]hostView, string, error) {
	var fit, short []hostView
	var why []string
	for _, v := range views {
		reason := v.unfit(tags)
		if reason == "" && need > 0 && v.Headroom != nil && *v.Headroom < need {
			short = append(short, v)
			reason = fmt.Sprintf("has %s of memory to spare", bytesText(*v.Headroom))
		}
		if reason != "" {
			why = append(why, v.Name+" "+reason)
			continue
		}
		fit = append(fit, v)
	}
	rank := func(v hostView) float64 {
		if v.Local {
			return v.Score + localBonus
		}
		return v.Score
	}
	slices.SortStableFunc(fit, func(a, b hostView) int { return cmp.Compare(rank(b), rank(a)) })
	if len(fit) > 0 {
		return fit, "", nil
	}
	if len(short) > 0 {
		best := slices.MaxFunc(short, func(a, b hostView) int { return cmp.Compare(*a.Headroom, *b.Headroom) })
		return []hostView{best}, fmt.Sprintf("no host has %s of memory to spare now. Queuing on %s, which has the most (%s)",
			bytesText(need), best.Name, bytesText(*best.Headroom)), nil
	}
	return nil, "", fmt.Errorf("no host fits: %s", strings.Join(why, "; "))
}

func (v hostView) unfit(tags []string) string {
	switch {
	case v.State == "paused":
		return "is paused"
	case v.State != "ok" && v.State != "idle":
		return "is " + v.State + ": " + v.Error
	case v.soloWide:
		return "is held by solo " + v.Solo
	}
	for _, t := range tags {
		if !slices.Contains(v.Tags, t) {
			return "lacks tag " + t
		}
	}
	return ""
}

// participants are the ranked hosts a batch of count tasks spreads over:
// every host with CPUs to spare, or else the best one. A host whose pool
// predates v0.5.0 cannot number a share of a batch (--index-base), so a
// fan-out leaves it out and names it in old. A batch that would then have
// one host left runs on the best host alone, as a single placement.
func participants(ranked []hostView, count int) (chosen []hostView, old []string) {
	n := 1
	for count > 1 && n < len(ranked) && ranked[n].Score > 0 {
		n++
	}
	if n == 1 {
		return ranked[:1], nil
	}
	for _, v := range ranked[:n] {
		if v.predates(fanOutRelease) {
			old = append(old, v.Name+" ("+v.Version+")")
		} else {
			chosen = append(chosen, v)
		}
	}
	if len(chosen) < 2 {
		return ranked[:1], nil
	}
	return chosen, old
}

// fanOutRelease is the first release that takes a share of a batch.
const fanOutRelease = "v0.5.0"

// predates reports whether the host's pool is a tagged release before
// release. An unknown version (no pool, or an untagged build) does not; a
// chunk it cannot run comes back unstarted and goes to another host.
func (v hostView) predates(release string) bool {
	older, err := newer(v.Version, release)
	return err == nil && older
}

type chunk struct{ base, n int } // tasks base+1 to base+n
type chunkResult struct {
	host    int
	chunk   chunk
	code    int
	took    time.Duration
	refused bool // nothing of it started; it went back to the queue
	lost    bool // the connection broke after it may have started
	rerun   bool // lost, and another host took it
}

// How a chunk ended, for the hosts still to run chunks.
type chunkEnd int

const (
	ran     chunkEnd = iota
	lost             // the connection broke once the chunk may have started: the host takes no more
	refused          // the host failed before its pool admitted the chunk: it takes no more, and the chunk goes back
)

// chunkSize spreads total tasks so that each host can come back for about
// four chunks: enough for faster hosts to take more.
func chunkSize(total, hosts int) int { return max(1, total/(hosts*4)) }

// pullChunks hands out chunks of total tasks to hosts. Each host runs up to
// inFlight chunks and asks for the next as one finishes, so faster hosts
// take more. A host whose connection was lost takes no more. A host that
// refused a chunk takes no more either, and the chunk goes to the next host
// that asks, so a host that fails fast cannot swallow the batch. A lost chunk
// may have run, so it goes to another host only if the caller allowed
// retries, and at most that many times. Nothing new starts once ctx ends.
// Results come in index order.
func pullChunks(ctx context.Context, hosts, total, size, retries int, run func(ctx context.Context, host int, c chunk) (code int, how chunkEnd)) []chunkResult {
	var mu sync.Mutex
	wake := sync.NewCond(&mu)
	stop := context.AfterFunc(ctx, func() {
		mu.Lock()
		wake.Broadcast()
		mu.Unlock()
	})
	defer stop()
	var results []chunkResult
	var again []chunk // refused chunks and lost ones to rerun, handed out first
	losses := map[chunk]int{}
	next, busy, out := 0, 0, make([]bool, hosts)
	// claim takes the next chunk for host h, waiting while a chunk in
	// flight elsewhere may yet come back.
	claim := func(h int) (chunk, bool) {
		for {
			switch {
			case out[h] || ctx.Err() != nil:
				return chunk{}, false
			case len(again) > 0:
				c := again[0]
				again = again[1:]
				return c, true
			case next < total:
				c := chunk{next, min(size, total-next)}
				next += c.n
				return c, true
			case busy == 0:
				return chunk{}, false
			}
			wake.Wait()
		}
	}
	var wg sync.WaitGroup
	for h := range hosts {
		for range inFlight {
			wg.Add(1)
			go func() {
				defer wg.Done()
				mu.Lock()
				defer mu.Unlock()
				for {
					c, ok := claim(h)
					if !ok {
						return
					}
					busy++
					mu.Unlock()
					start := time.Now()
					code, how := run(ctx, h, c)
					mu.Lock()
					busy--
					res := chunkResult{host: h, chunk: c, code: code, took: time.Since(start), refused: how == refused, lost: how == lost}
					if res.lost {
						losses[c]++
						res.rerun = losses[c] <= retries
					}
					results = append(results, res)
					if how != ran {
						out[h] = true
					}
					if res.refused || res.rerun {
						again = append(again, c)
					}
					wake.Broadcast()
				}
			}()
		}
	}
	wg.Wait()
	// No host was left to rerun these, so their last loss stands.
	for _, c := range again {
		for i := len(results) - 1; i >= 0; i-- {
			if results[i].chunk == c && results[i].lost {
				results[i].rerun = false
				break
			}
		}
	}
	slices.SortStableFunc(results, func(a, b chunkResult) int { return a.chunk.base - b.chunk.base })
	return results
}

// admittedMarker is the line a chunk's client writes to stderr once its
// pool admits the chunk (the hidden run flag --chunk). A chunk that ends
// without it never started a task: the host is down, has an older ripsaw,
// lacks the directory or its env file, or its pool refused the run.
const admittedMarker = "ripsaw: chunk admitted\n"

// A remote chunk starts in two steps, so that a dropped connection cannot
// hide a start. Its script writes readyMarker to stderr and launches ripsaw
// only once it reads the go line on stdin, which this side sends on seeing
// the marker. Without a go line sent, nothing started there. The script
// carries both steps, so the host may have an older ripsaw.
const (
	readyMarker = "ripsaw: chunk ready\n"
	awaitGo     = "echo 'ripsaw: chunk ready' >&2\nIFS= read -r go && [ \"$go\" = go ] || exit 125\n"
)

// readyWait bounds the wait for the ready marker: an env file may hang or
// send stderr elsewhere, and nothing has started yet.
var readyWait = 2 * time.Minute

// runChunk runs one chunk's script on h and says how it ended. If after the
// go line the connection drops or the client there is killed before the
// admitted marker, the chunk may have started, so it counts as lost, never
// refused. A local chunk has no connection to lose and starts at once.
func runChunk(ctx context.Context, shell func(context.Context, host, string) *exec.Cmd, h host, script string, stdout, stderr *lineWriter) (int, chunkEnd) {
	var s session
	admitted := false
	if !h.Local {
		var leave context.CancelFunc
		ctx, leave = context.WithCancel(ctx)
		defer leave()
		late := time.AfterFunc(readyWait, func() {
			stderr.note(fmt.Sprintf("ripsaw: %s was not ready to start within %s\n", h.Name, durationText(readyWait)))
			leave()
		})
		defer late.Stop()
		stderr.marks = append(stderr.marks, mark{readyMarker, func() {
			if late.Stop() {
				s.sendGo()
			}
		}})
	}
	stderr.marks = append(stderr.marks, mark{admittedMarker, func() { admitted = true }})
	code, err := s.run(ctx, shell, h, script, stdout, stderr)
	stdout.flush()
	stderr.flush()
	if err != nil {
		fmt.Fprintf(stderr, "%v\n", err)
	}
	dropped := errors.Is(err, errDropped)
	switch {
	case dropped && (s.sentGo || admitted), s.sentGo && !admitted && code > 128:
		return code, lost
	case !admitted:
		return code, refused
	}
	return code, ran
}

// fanOut runs a batch as chunks over several hosts, each a ripsaw run with
// --index-base and --count-total, so every task sees its place in the whole.
func (p *placement) fanOut(hosts []hostView, r *request, args []string) int {
	total := r.Spec.Count
	size := chunkSize(total, len(hosts))
	names := make([]string, len(hosts))
	for i, h := range hosts {
		names[i] = h.Name
	}
	fmt.Fprintf(os.Stderr, "ripsaw: %d tasks in chunks of %d over %s\n", total, size, strings.Join(names, ", "))
	self, err := os.Executable()
	if err != nil {
		return fail(1, err)
	}
	dir := r.Dir
	if p.dir != "" {
		dir = localDir(p.dir)
	}
	var mu sync.Mutex // whole lines from every chunk
	announced := make([]bool, len(hosts))
	ctx, done := leaveOnSignal()
	results := pullChunks(ctx, len(hosts), total, size, r.Spec.Retries, func(ctx context.Context, i int, c chunk) (int, chunkEnd) {
		h := hosts[i].host
		stdout := &lineWriter{mu: &mu, w: os.Stdout}
		stderr := &lineWriter{mu: &mu, w: os.Stderr, prefix: h.Name + ": "}
		a := append(slices.Clip(args), "--chunk", "-n", strconv.Itoa(c.n), "--index-base", strconv.Itoa(c.base), "--count-total", strconv.Itoa(total), "--")
		a = append(a, r.Args...)
		if h.Local {
			// The same watch as a remote chunk's: if this client dies, even
			// by SIGKILL, the chunk's stdin closes and its client leaves.
			script := fmt.Sprintf("cd %s || exit 125\n%s", shellQuote(dir), followStdin(shellQuote(self), a))
			return runChunk(ctx, localShell, h, script, stdout, stderr)
		}
		mu.Lock()
		first := !announced[i]
		announced[i] = true
		mu.Unlock()
		script := chunkScript(h, r.Dir, home(), p.dir, a, first)
		return runChunk(ctx, hostShell, h, script, stdout, stderr)
	})
	done()
	return summarize(os.Stderr, hosts, results, total)
}

// localShell runs a placed chunk's script on this host.
func localShell(ctx context.Context, _ host, script string) *exec.Cmd {
	return exec.CommandContext(ctx, "/bin/sh", "-c", script)
}

// localDir is --dir on this host, resolved as on a remote one: ~ and a
// relative path start from the home directory.
func localDir(dir string) string {
	if dir == "~" {
		return home()
	}
	dir = strings.TrimPrefix(dir, "~/")
	if !filepath.IsAbs(dir) {
		dir = filepath.Join(home(), dir)
	}
	return filepath.Clean(dir)
}

// summarize prints a line per host and returns the batch's exit code: 0 if
// every chunk ran and succeeded, else the first failed chunk's code. Chunks
// a host refused count as never started; when nothing ran at all, the first
// refusal's code is the batch's. A lost chunk counts as failed unless another
// host took it; the flags that rerun it are printed, since only the caller
// knows whether its tasks may run twice.
func summarize(w io.Writer, hosts []hostView, results []chunkResult, total int) int {
	code, ran, refusal := 0, 0, 0
	for _, r := range results {
		if r.refused {
			refusal = cmp.Or(refusal, r.code, 1)
			continue
		}
		if r.rerun {
			continue
		}
		ran += r.chunk.n
		if code == 0 {
			code = r.code
		}
	}
	for i, h := range hosts {
		var chunks, tasks, failed int
		var took time.Duration
		var codes, refusals []string
		var moved, lost []chunk
		for _, r := range results {
			switch {
			case r.host != i:
			case r.refused:
				refusals = append(refusals, strconv.Itoa(r.code))
			case r.rerun:
				moved = joined(moved, r.chunk)
			default:
				if r.lost {
					lost = joined(lost, r.chunk)
				}
				chunks, tasks, took = chunks+1, tasks+r.chunk.n, max(took, r.took)
				if r.code != 0 {
					failed++
					codes = append(codes, strconv.Itoa(r.code))
				}
			}
		}
		outcome := "all succeeded"
		if failed > 0 {
			outcome = fmt.Sprintf("%d failed (exit %s)", failed, strings.Join(codes, ", "))
		}
		if chunks > 0 || len(refusals)+len(moved) == 0 {
			fmt.Fprintf(w, "ripsaw: %s: %d chunks, %d tasks, %s, longest %s\n", h.Name, chunks, tasks, outcome, took.Round(time.Millisecond))
		}
		if len(refusals) > 0 {
			fmt.Fprintf(w, "ripsaw: %s: left out after %d chunks ended before its pool admitted them (exit %s); other hosts took them\n",
				h.Name, len(refusals), strings.Join(refusals, ", "))
		}
		for _, c := range moved {
			fmt.Fprintf(w, "ripsaw: %s: lost the connection during RIPSAW_INDEX %d to %d; they ran again on another host, as -r allows\n", h.Name, c.base+1, c.base+c.n)
		}
		for _, c := range lost {
			fmt.Fprintf(w, "ripsaw: %s: lost the connection during RIPSAW_INDEX %d to %d, which may have run. To rerun just these, replace -n, --host auto and any --tag with: --host NAME --index-base %d -n %d --count-total %d\n",
				h.Name, c.base+1, c.base+c.n, c.base, c.n, total)
		}
	}
	if ran < total {
		fmt.Fprintf(w, "ripsaw: %d of %d tasks never started\n", total-ran, total)
		code = cmp.Or(code, refusal, 1)
	}
	return code
}

// joined adds a chunk to ranges in index order, merging it with the last
// one if they touch.
func joined(ranges []chunk, c chunk) []chunk {
	if n := len(ranges); n > 0 && ranges[n-1].base+ranges[n-1].n == c.base {
		ranges[n-1].n += c.n
		return ranges
	}
	return append(ranges, c)
}

// runScript is the remote side of a placed run: it enters the host's
// environment and runs ripsaw there.
func runScript(h host, cwd, home, dir string, args []string, announce bool) string {
	return enterScript(h, cwd, home, dir, announce) + followStdin(remoteRipsaw(h), args)
}

// chunkScript is the remote side of a fan-out chunk: as runScript, but it
// waits for the go line before it runs ripsaw.
func chunkScript(h host, cwd, home, dir string, args []string, announce bool) string {
	return enterScript(h, cwd, home, dir, announce) + awaitGo + followStdin(remoteRipsaw(h), args)
}

// remoteRipsaw is the host's ripsaw, quoted for its shell.
func remoteRipsaw(h host) string { return shellPath(cmp.Or(h.Ripsaw, defaultRemoteRipsaw)) }

// enterScript sources the host's env file and enters a directory: --dir,
// else the caller's path if the host has it, else the same path under the
// host's home, else the host's root. A relative --dir starts from the
// host's home.
func enterScript(h host, cwd, home, dir string, announce bool) string {
	var b strings.Builder
	b.WriteString(sourceEnv(h, ""))
	if dir != "" {
		if dir != "~" && !strings.HasPrefix(dir, "~/") && !filepath.IsAbs(dir) {
			dir = "~/" + dir
		}
		fmt.Fprintf(&b, "cd %s || exit 125\n", shellPath(dir))
	} else {
		try := []string{"cd " + shellQuote(cwd) + " 2>/dev/null"}
		if rel, err := filepath.Rel(home, cwd); home != "" && err == nil && !strings.HasPrefix(rel, "..") {
			try = append(try, "cd "+shellPath("~/"+rel)+" 2>/dev/null")
		}
		if h.Root != "" {
			try = append(try, fmt.Sprintf("{ mkdir -p %[1]s && cd %[1]s; }", shellPath(h.Root)))
		}
		why := fmt.Sprintf("ripsaw: %s has no %s and no root in config.json. Pass --dir", h.Name, cwd)
		fmt.Fprintf(&b, "%s || { echo %s >&2; exit 125; }\n", strings.Join(try, " || "), shellQuote(why))
	}
	if announce {
		fmt.Fprintf(&b, "printf 'ripsaw: on %%s in %%s\\n' %s \"$PWD\" >&2\n", shellQuote(h.Name))
	}
	return b.String()
}

// followStdin runs a ripsaw client that follows the script's stdin, the
// connection: when that closes, the client gets SIGTERM, so its pool
// cancels the job as for any client that leaves. The client itself reads
// /dev/null. exe is already quoted for the shell.
func followStdin(exe string, args []string) string {
	quoted := make([]string, len(args))
	for i, a := range args {
		quoted[i] = shellQuote(a)
	}
	return fmt.Sprintf(`exec 3<&0 </dev/null
%s %s 3<&- &
p=$!
{ cat >/dev/null 2>&1; kill -TERM $p 2>/dev/null; } <&3 >/dev/null 2>&1 &
w=$!
exec 3<&-
wait $p; c=$?
kill $w 2>/dev/null
exit $c
`, exe, strings.Join(quoted, " "))
}

// errDropped marks a remote script whose ssh ended without its exit code.
var errDropped = errors.New("lost the connection")

// runOn runs a script on a host through shell and returns its exit code.
// The script's stdin stays open until ctx ends, which closes it.
func runOn(ctx context.Context, shell func(context.Context, host, string) *exec.Cmd, h host, script string, stdout, stderr io.Writer) (int, error) {
	return new(session).run(ctx, shell, h, script, stdout, stderr)
}

// session is one script's run on a host. Read sentGo only after run returns.
type session struct {
	stdin  *os.File
	sentGo bool
}

// sendGo lets a script at awaitGo launch. A write that fails, as after ctx
// ended, sent nothing.
func (s *session) sendGo() {
	n, _ := s.stdin.WriteString("go\n")
	s.sentGo = n > 0
}

func (s *session) run(ctx context.Context, shell func(context.Context, host, string) *exec.Cmd, h host, script string, stdout, stderr io.Writer) (int, error) {
	cmd := shell(ctx, h, script)
	rd, wr, err := os.Pipe()
	if err != nil {
		return 1, err
	}
	defer wr.Close()
	s.stdin = wr
	cmd.Stdin, cmd.Stdout, cmd.Stderr = rd, stdout, stderr
	cmd.Cancel = func() error { return wr.Close() }
	cmd.WaitDelay = 5 * time.Second
	err = cmd.Start()
	rd.Close()
	if err != nil {
		return 1, err
	}
	code, err := exitCode(cmd.Wait())
	if err == nil && !h.Local {
		if ws, ok := cmd.ProcessState.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
			err = fmt.Errorf("%w to %s: its ssh got signal %d", errDropped, h.Name, ws.Signal())
		} else if code == 255 {
			err = fmt.Errorf("%w to %s, or its command exited 255", errDropped, h.Name)
		}
	}
	return code, err
}

func exitCode(err error) (int, error) {
	var exit *exec.ExitError
	switch {
	case err == nil:
		return 0, nil
	case errors.As(err, &exit):
		if ws, ok := exit.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
			return 128 + int(ws.Signal()), nil
		}
		return exit.ExitCode(), nil
	}
	return 1, err
}

// leaveOnSignal returns a context that ends on SIGINT, SIGTERM or SIGHUP.
// Call done when the work has stopped: after a signal it dies by the same
// signal, as an attached run does.
func leaveOnSignal() (context.Context, func()) {
	ctx, cancel := context.WithCancel(context.Background())
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP)
	var got os.Signal
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		if sig, ok := <-signals; ok {
			got = sig
			fmt.Fprintf(os.Stderr, "\nripsaw: %v received, ending the placed work.\n", sig)
			cancel()
		}
	}()
	return ctx, func() {
		signal.Stop(signals)
		close(signals)
		<-stopped
		cancel()
		if got != nil {
			signal.Reset(got)
			syscall.Kill(os.Getpid(), got.(syscall.Signal))
			time.Sleep(time.Second) // kill returns before the signal lands
		}
	}
}

func home() string {
	dir, _ := os.UserHomeDir()
	return dir
}

// lineWriter passes on whole lines, so the output of chunks running at once
// never splits a line. It takes out each of its marks once, in order, and
// calls its hit; text like a mark after that is a task's own and passes. A
// mark ends in a newline, so a whole one is always in the buffer, even in
// the middle of a task's partial line.
type lineWriter struct {
	mu     *sync.Mutex
	w      io.Writer
	prefix string
	buf    []byte
	marks  []mark
}

type mark struct {
	text string
	hit  func()
}

func (l *lineWriter) Write(p []byte) (int, error) {
	l.buf = append(l.buf, p...)
	for len(l.marks) > 0 {
		m := l.marks[0]
		i := bytes.Index(l.buf, []byte(m.text))
		if i < 0 {
			break
		}
		l.buf, l.marks = append(l.buf[:i], l.buf[i+len(m.text):]...), l.marks[1:]
		m.hit()
	}
	if i := bytes.LastIndexByte(l.buf, '\n'); i >= 0 {
		l.emit(l.buf[:i+1])
		l.buf = append(l.buf[:0], l.buf[i+1:]...)
	}
	return len(p), nil
}

func (l *lineWriter) emit(b []byte) {
	if l.prefix != "" {
		b = append([]byte(l.prefix), bytes.ReplaceAll(b[:len(b)-1], []byte("\n"), []byte("\n"+l.prefix))...)
		b = append(b, '\n')
	}
	l.mu.Lock()
	l.w.Write(b)
	l.mu.Unlock()
}

// note writes a line of this client's own. Unlike Write, it may be called
// while the command is still writing.
func (l *lineWriter) note(line string) {
	l.mu.Lock()
	io.WriteString(l.w, line)
	l.mu.Unlock()
}

func (l *lineWriter) flush() {
	if len(l.buf) > 0 {
		if l.prefix != "" {
			l.buf = append(l.buf, '\n')
		}
		l.emit(l.buf)
		l.buf = nil
	}
}
