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
	if auto && (r.Spec.Solo || len(r.Spec.After) > 0 || on != "" || r.IndexBase != 0 || r.CountTotal != 0) {
		return fail(2, "--host auto does not choose for --solo, --after, --on, --index-base or --count-total, which name one host's CPUs, runs or tasks. Name the host")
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
		chosen = participants(ranked, r.Spec.Count)
	} else {
		i := slices.IndexFunc(hosts, func(h host) bool { return strings.EqualFold(h.Name, p.host) || strings.EqualFold(h.SSH, p.host) })
		if i < 0 {
			return fail(2, fmt.Sprintf("unknown host %q. See ripsaw hosts", p.host))
		}
		chosen = []hostView{{Name: hosts[i].Name, Local: hosts[i].Local, host: hosts[i]}}
	}
	if len(chosen) > 1 && (r.Detach || r.Progress) {
		return fail(2, "--detach and --progress apply to one host. Name the host, or drop them to fan out")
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
			if r.Dir, err = filepath.Abs(p.dir); err != nil {
				return fail(2, err)
			}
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
// every host with CPUs to spare, or else the best one.
func participants(ranked []hostView, count int) []hostView {
	n := 1
	for count > 1 && n < len(ranked) && ranked[n].Score > 0 {
		n++
	}
	return ranked[:n]
}

type chunk struct{ base, n int } // tasks base+1 to base+n
type chunkResult struct {
	host  int
	chunk chunk
	code  int
	took  time.Duration
}

// chunkSize spreads total tasks so that each host can come back for about
// four chunks: enough for faster hosts to take more.
func chunkSize(total, hosts int) int { return max(1, total/(hosts*4)) }

// pullChunks hands out chunks of total tasks to hosts. Each host runs up to
// inFlight chunks and asks for the next as one finishes, so faster hosts
// take more. A host whose connection was lost takes no more, and nothing
// new starts once ctx ends. Results come in index order.
func pullChunks(ctx context.Context, hosts, total, size int, run func(ctx context.Context, host int, c chunk) (code int, lost bool)) []chunkResult {
	var mu sync.Mutex
	var results []chunkResult
	next, lost := 0, make([]bool, hosts)
	var wg sync.WaitGroup
	for h := range hosts {
		for range inFlight {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for {
					mu.Lock()
					if lost[h] || next >= total || ctx.Err() != nil {
						mu.Unlock()
						return
					}
					c := chunk{next, min(size, total-next)}
					next += c.n
					mu.Unlock()
					start := time.Now()
					code, gone := run(ctx, h, c)
					mu.Lock()
					results = append(results, chunkResult{h, c, code, time.Since(start)})
					lost[h] = lost[h] || gone
					mu.Unlock()
				}
			}()
		}
	}
	wg.Wait()
	slices.SortFunc(results, func(a, b chunkResult) int { return a.chunk.base - b.chunk.base })
	return results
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
		if dir, err = filepath.Abs(p.dir); err != nil {
			return fail(2, err)
		}
	}
	var mu sync.Mutex // whole lines from every chunk
	announced := make([]bool, len(hosts))
	ctx, done := leaveOnSignal()
	results := pullChunks(ctx, len(hosts), total, size, func(ctx context.Context, i int, c chunk) (int, bool) {
		h := hosts[i].host
		stdout := &lineWriter{mu: &mu, w: os.Stdout}
		stderr := &lineWriter{mu: &mu, w: os.Stderr, prefix: h.Name + ": "}
		defer stdout.flush()
		defer stderr.flush()
		a := append(slices.Clip(args), "-n", strconv.Itoa(c.n), "--index-base", strconv.Itoa(c.base), "--count-total", strconv.Itoa(total), "--")
		a = append(a, r.Args...)
		var code int
		var err error
		if h.Local {
			cmd := exec.CommandContext(ctx, self, a...)
			cmd.Dir, cmd.Stdout, cmd.Stderr = dir, stdout, stderr
			cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) }
			cmd.WaitDelay = 5 * time.Second
			code, err = exitCode(cmd.Run())
		} else {
			mu.Lock()
			first := !announced[i]
			announced[i] = true
			mu.Unlock()
			code, err = runOn(ctx, hostShell, h, runScript(h, r.Dir, home(), p.dir, a, first), stdout, stderr)
		}
		if err != nil {
			fmt.Fprintf(stderr, "%v\n", err)
		}
		return code, !h.Local && code == 255
	})
	done()
	return summarize(os.Stderr, hosts, results, total)
}

// summarize prints a line per host and returns the batch's exit code: 0 if
// every chunk ran and succeeded, else the first failed chunk's code.
func summarize(w io.Writer, hosts []hostView, results []chunkResult, total int) int {
	code, ran := 0, 0
	for _, r := range results {
		ran += r.chunk.n
		if code == 0 {
			code = r.code
		}
	}
	for i, h := range hosts {
		var chunks, tasks, failed int
		var took time.Duration
		var codes []string
		for _, r := range results {
			if r.host == i {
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
		fmt.Fprintf(w, "ripsaw: %s: %d chunks, %d tasks, %s, longest %s\n", h.Name, chunks, tasks, outcome, took.Round(time.Millisecond))
	}
	if ran < total {
		fmt.Fprintf(w, "ripsaw: %d of %d tasks never started\n", total-ran, total)
		code = cmp.Or(code, 1)
	}
	return code
}

// runScript is the remote side of a placed run. It sources the host's env
// file, enters a directory (--dir, else the caller's path if the host has
// it, else the same path under the host's home, else the host's root) and
// runs ripsaw. Its stdin is the connection: when that closes, the client
// gets SIGTERM, so its pool cancels the job as for any client that leaves.
func runScript(h host, cwd, home, dir string, args []string, announce bool) string {
	var b strings.Builder
	b.WriteString(sourceEnv(h, ""))
	if dir != "" {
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
	quoted := make([]string, len(args))
	for i, a := range args {
		quoted[i] = shellQuote(a)
	}
	fmt.Fprintf(&b, `exec 3<&0 </dev/null
%s %s 3<&- &
p=$!
{ cat >/dev/null 2>&1; kill -TERM $p 2>/dev/null; } <&3 >/dev/null 2>&1 &
w=$!
exec 3<&-
wait $p; c=$?
kill $w 2>/dev/null
exit $c
`, shellPath(cmp.Or(h.Ripsaw, defaultRemoteRipsaw)), strings.Join(quoted, " "))
	return b.String()
}

// runOn runs a script on a host through shell and returns its exit code.
// The script's stdin stays open until ctx ends, which closes it.
func runOn(ctx context.Context, shell func(context.Context, host, string) *exec.Cmd, h host, script string, stdout, stderr io.Writer) (int, error) {
	cmd := shell(ctx, h, script)
	rd, wr, err := os.Pipe()
	if err != nil {
		return 1, err
	}
	defer wr.Close()
	cmd.Stdin, cmd.Stdout, cmd.Stderr = rd, stdout, stderr
	cmd.Cancel = func() error { return wr.Close() }
	cmd.WaitDelay = 5 * time.Second
	err = cmd.Start()
	rd.Close()
	if err != nil {
		return 1, err
	}
	code, err := exitCode(cmd.Wait())
	if code == 255 && err == nil {
		err = fmt.Errorf("lost the connection to %s, or its command exited 255", h.Name)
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
		}
	}
}

func home() string {
	dir, _ := os.UserHomeDir()
	return dir
}

// lineWriter passes on whole lines, so the output of chunks running at once
// never splits a line.
type lineWriter struct {
	mu     *sync.Mutex
	w      io.Writer
	prefix string
	buf    []byte
}

func (l *lineWriter) Write(p []byte) (int, error) {
	l.buf = append(l.buf, p...)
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

func (l *lineWriter) flush() {
	if len(l.buf) > 0 {
		if l.prefix != "" {
			l.buf = append(l.buf, '\n')
		}
		l.emit(l.buf)
		l.buf = nil
	}
}
