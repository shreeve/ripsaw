package main

import (
	"bytes"
	"context"
	"flag"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// A slice of a larger batch keeps the global meaning of RIPSAW_INDEX and
// RIPSAW_COUNT, so a fanned-out task does the same work wherever it runs.
func TestIndexBase(t *testing.T) {
	startPool(t, 1)
	out := check(t, 0, "run", "-n", "3", "--index-base", "10", "--count-total", "40", "--", "sh", "-c", `echo "$RIPSAW_INDEX/$RIPSAW_COUNT"`)
	if out != "11/40\n12/40\n13/40\n" {
		t.Fatal(out)
	}
	if out = check(t, 0, "run", "-n", "2", "--index-base", "3", "--", "sh", "-c", `echo "$RIPSAW_INDEX/$RIPSAW_COUNT"`); out != "4/5\n5/5\n" {
		t.Fatal("count defaults to base + n:", out)
	}
	if out = check(t, 0, "run", "--detach", "--index-base", "7", "--count-total", "9", "--", "sh", "-c", `echo "$RIPSAW_INDEX/$RIPSAW_COUNT"`); out == "" {
		t.Fatal("no output directory")
	}
	for _, bad := range [][]string{{"--count-total", "2", "-n", "3"}, {"--index-base", "-1"}, {"--index-base", "5", "--count-total", "6", "-n", "2"}} {
		if msg := check(t, 2, append(append([]string{"run"}, bad...), "--", "true")...); !strings.Contains(msg, "index") {
			t.Errorf("%q: %s", bad, msg)
		}
	}
}

func room(n uint64) *uint64 { return &n }

// --host auto takes the reachable, unpaused host with every tag whose memory
// fits, by available CPUs less waiting tasks, and favors the local host by
// one CPU. It says why each other host was passed over when none fits.
func TestRankHosts(t *testing.T) {
	views := []hostView{
		{Name: "here", Local: true, State: "ok", Score: 2, Tags: []string{"darwin", "arm64"}},
		{Name: "pup", State: "ok", Score: 12, Headroom: room(2 << 30), Tags: []string{"linux", "amd64", "zfs"}},
		{Name: "burst", State: "ok", Score: -3700, Tags: []string{"linux", "amd64"}},
		{Name: "dude", State: "idle", Score: 18, Tags: []string{"darwin", "arm64"}},
		{Name: "down", State: "unreachable", Error: "no answer within 10s"},
		{Name: "off", State: "paused"},
		{Name: "held", State: "ok", Score: 30, Solo: "run 3 running", soloWide: true, Tags: []string{"linux"}},
	}
	names := func(vs []hostView) []string {
		var out []string
		for _, v := range vs {
			out = append(out, v.Name)
		}
		return out
	}
	ranked, note, err := rankHosts(views, 0, nil)
	if err != nil || note != "" || !reflect.DeepEqual(names(ranked), []string{"dude", "pup", "here", "burst"}) {
		t.Fatal(names(ranked), note, err)
	}
	if ranked, _, _ = rankHosts(views, 0, []string{"zfs"}); !reflect.DeepEqual(names(ranked), []string{"pup"}) {
		t.Fatal("tags:", names(ranked))
	}
	if ranked, _, _ = rankHosts(views, 4<<30, []string{"linux"}); !reflect.DeepEqual(names(ranked), []string{"burst"}) {
		t.Fatal("pup lacks the memory; burst reports none, so it may fit:", names(ranked))
	}
	_, _, err = rankHosts(views, 0, []string{"gpu"})
	for _, want := range []string{"here lacks tag gpu", "down is unreachable: no answer within 10s", "off is paused", "held is held by solo run 3 running"} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("want %q in %v", want, err)
		}
	}

	// The local host wins a near tie.
	tie := []hostView{{Name: "pup", State: "ok", Score: 5.5}, {Name: "here", Local: true, State: "ok", Score: 5}}
	if ranked, _, _ = rankHosts(tie, 0, nil); ranked[0].Name != "here" {
		t.Fatal("local bonus:", names(ranked))
	}
	tie[0].Score = 6.5
	if ranked, _, _ = rankHosts(tie, 0, nil); ranked[0].Name != "pup" {
		t.Fatal("a clearly better remote wins:", names(ranked))
	}

	// When memory alone rules out every host, the job queues where the
	// most is free rather than failing.
	short := []hostView{{Name: "a", State: "ok", Score: 9, Headroom: room(1 << 30)}, {Name: "b", State: "ok", Score: 1, Headroom: room(3 << 30)}}
	ranked, note, err = rankHosts(short, 8<<30, nil)
	if err != nil || len(ranked) != 1 || ranked[0].Name != "b" || !strings.Contains(note, "8.0 GB") {
		t.Fatal(names(ranked), note, err)
	}
}

// A fan-out uses the hosts with CPUs to spare, or the best one. It leaves
// out a host whose pool predates v0.5.0, which cannot number a share; if one
// host would be left, the batch runs on the best host alone.
func TestParticipants(t *testing.T) {
	ranked := []hostView{{Name: "a", Score: 9}, {Name: "b", Score: 0.5}, {Name: "c", Score: 0}, {Name: "d", Score: -4}}
	if got, old := participants(ranked, 100); len(got) != 2 || got[1].Name != "b" || old != nil {
		t.Fatal(got, old)
	}
	if got, _ := participants(ranked, 1); len(got) != 1 {
		t.Fatal("one task goes to one host:", got)
	}
	if got, _ := participants(ranked[2:], 100); len(got) != 1 || got[0].Name != "c" {
		t.Fatal("the best host when none has CPUs to spare:", got)
	}
	mixed := []hostView{{Name: "pup", Score: 12, Version: "v0.4.11"}, {Name: "a", Score: 9, Version: "v0.5.0"},
		{Name: "b", Score: 5, Version: "9a23cca"}, {Name: "c", Score: 3}, {Name: "d", Score: 2, Version: "v0.5.1"}}
	got, old := participants(mixed, 100)
	if len(got) != 4 || got[0].Name != "a" || !reflect.DeepEqual(old, []string{"pup (v0.4.11)"}) {
		t.Fatal(got, old)
	}
	if got, old = participants(mixed[:2], 100); len(got) != 1 || got[0].Name != "pup" || old != nil {
		t.Fatal("one new host left: the best host alone, which needs no --index-base:", got, old)
	}
}

func TestChunkSize(t *testing.T) {
	for _, c := range [][3]int{{1000, 4, 62}, {40, 3, 3}, {3, 2, 1}, {1, 5, 1}} {
		if got := chunkSize(c[0], c[1]); got != c[2] {
			t.Errorf("chunkSize(%d, %d) = %d, want %d", c[0], c[1], got, c[2])
		}
	}
}

// Every host pulls the next chunk as one finishes, so a fast host takes
// more. Each index runs once. A host whose connection fails takes no more,
// and the others finish its share.
func TestPullChunks(t *testing.T) {
	var mu sync.Mutex
	seen := map[int]int{}
	results := pullChunks(context.Background(), 2, 100, 5, 0, func(_ context.Context, host int, c chunk) (int, chunkEnd) {
		mu.Lock()
		for i := c.base + 1; i <= c.base+c.n; i++ {
			seen[i]++
		}
		mu.Unlock()
		time.Sleep(time.Duration(1+host*15) * time.Millisecond)
		return 0, ran
	})
	taken := [2]int{}
	for _, r := range results {
		taken[r.host] += r.chunk.n
	}
	if len(seen) != 100 || taken[0]+taken[1] != 100 || taken[0] <= 2*taken[1] {
		t.Fatalf("indices %d, taken %v", len(seen), taken)
	}
	for i, n := range seen {
		if n != 1 {
			t.Fatalf("index %d ran %d times", i, n)
		}
	}
	for i := 1; i < len(results); i++ {
		if results[i].chunk.base <= results[i-1].chunk.base {
			t.Fatal("results are in index order")
		}
	}

	results = pullChunks(context.Background(), 2, 40, 4, 0, func(_ context.Context, host int, c chunk) (int, chunkEnd) {
		time.Sleep(2 * time.Millisecond)
		if host == 1 {
			return 255, lost
		}
		return 0, ran
	})
	gone, done := 0, 0
	for _, r := range results {
		if r.host == 1 {
			gone += r.chunk.n
		} else {
			done += r.chunk.n
		}
	}
	if gone > 2*4 || gone+done != 40 {
		t.Fatalf("a lost host keeps pulling: lost %d, done %d", gone, done)
	}

	ctx, cancel := context.WithCancel(context.Background())
	results = pullChunks(ctx, 1, 40, 4, 0, func(context.Context, int, chunk) (int, chunkEnd) {
		cancel()
		return 130, ran
	})
	if len(results) > 2 {
		t.Fatal("a cancelled fan-out starts no more chunks:", len(results))
	}
}

// A host that fails before its pool admits a chunk (down, an older ripsaw,
// no such directory) fails in milliseconds. It must not swallow the batch:
// it takes no more chunks, and the ones it refused run elsewhere, even the
// last ones, while other hosts are still busy. Only real task failures make
// the batch's exit code.
func TestPullChunksRefused(t *testing.T) {
	var mu sync.Mutex
	seen := map[int]int{}
	results := pullChunks(context.Background(), 3, 40, 3, 0, func(_ context.Context, host int, c chunk) (int, chunkEnd) {
		if host == 0 {
			return 125, refused
		}
		mu.Lock()
		for i := c.base + 1; i <= c.base+c.n; i++ {
			seen[i]++
		}
		mu.Unlock()
		time.Sleep(5 * time.Millisecond)
		return 0, ran
	})
	bad := 0
	for _, r := range results {
		if r.host == 0 {
			bad++
			if !r.refused {
				t.Fatal("not marked refused", r)
			}
		}
	}
	if bad > inFlight || len(seen) != 40 {
		t.Fatalf("the failing host took %d chunks; %d of 40 indices ran", bad, len(seen))
	}
	for i, n := range seen {
		if n != 1 {
			t.Fatalf("index %d ran %d times", i, n)
		}
	}
	var out strings.Builder
	hosts := []hostView{{Name: "nodir"}, {Name: "a"}, {Name: "b"}}
	if code := summarize(&out, hosts, results, 40); code != 0 || !strings.Contains(out.String(), "nodir: left out after") ||
		strings.Contains(out.String(), "never started") {
		t.Fatal(code, out.String())
	}

	// A chunk refused at the end, after the others finished their share,
	// still goes to a host that is left.
	results = pullChunks(context.Background(), 2, 4, 1, 0, func(_ context.Context, host int, c chunk) (int, chunkEnd) {
		if host == 0 {
			time.Sleep(30 * time.Millisecond)
			return 2, refused
		}
		return 0, ran
	})
	ran := 0
	for _, r := range results {
		if !r.refused {
			ran += r.chunk.n
		}
	}
	if ran != 4 {
		t.Fatal("late refusals were dropped:", results)
	}

	// Every host refused: nothing ran, and the refusal's code is the batch's.
	results = pullChunks(context.Background(), 2, 10, 2, 0, func(context.Context, int, chunk) (int, chunkEnd) { return 2, refused })
	out.Reset()
	if code := summarize(&out, hosts[:2], results, 10); code != 2 || !strings.Contains(out.String(), "10 of 10 tasks never started") {
		t.Fatal(code, out.String())
	}
}

// The marker is taken out of a chunk's stderr wherever it lands, even in
// the middle of a task's partial line, and split across writes. It is taken
// once: the same text later is a task's own.
func TestLineWriterMarker(t *testing.T) {
	var mu sync.Mutex
	var out bytes.Buffer
	seen := 0
	w := &lineWriter{mu: &mu, w: &out, prefix: "a: ", marks: []mark{{admittedMarker, func() { seen++ }}}}
	half := len(admittedMarker) / 2
	w.Write([]byte("one\npar"))
	w.Write([]byte(admittedMarker[:half]))
	w.Write([]byte(admittedMarker[half:] + "tial\n" + admittedMarker))
	w.flush()
	if seen != 1 || out.String() != "a: one\na: partial\na: "+admittedMarker {
		t.Fatalf("%v %q", seen, out.String())
	}
}

// --dir resolves the same way here as on a remote host: from the home
// directory unless absolute.
func TestLocalDir(t *testing.T) {
	t.Setenv("HOME", "/home/me")
	for in, want := range map[string]string{"~": "/home/me", "~/x": "/home/me/x", "rel/y": "/home/me/rel/y", "/abs/z/": "/abs/z"} {
		if got := localDir(in); got != want {
			t.Errorf("%q: got %q, want %q", in, got, want)
		}
	}
}

// The remote command carries the run's own flags, without the placement
// flags, and the label the caller would have used here.
func TestForwardedFlags(t *testing.T) {
	f := flag.NewFlagSet("run", flag.ContinueOnError)
	var p placement
	p.flags(f)
	for _, name := range []string{"j", "job", "l", "label"} {
		f.String(name, "", "")
	}
	f.Int("n", 1, "")
	f.Int("max-job", 0, "")
	f.Int("max-label", 0, "")
	f.Bool("solo", false, "")
	// The job name travels as -l, added by the caller; --max-job travels
	// by its v0.4 name, so an older ripsaw on the host understands both.
	raw := []string{"--host", "pup", "-n", "4", "--tag=zfs", "--solo", "-l", "--host", "-j", "a:b", "--max-job", "2", "--max-job=3",
		"--max-label", "4", "--job=c:d", "--dir", "/x", "--", "echo", "--host"}
	if err := f.Parse(raw); err != nil {
		t.Fatal(err)
	}
	got := forwarded(f, raw)
	if want := []string{"-n", "4", "--solo", "--max-label", "2", "--max-label=3", "--max-label", "4"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("got %q, want %q", got, want)
	}
}

// fakeRipsaw stands in for the remote executable: it reports its directory,
// arguments and environment marker, or sleeps until killed.
func fakeRipsaw(t *testing.T) (string, string) {
	t.Helper()
	dir := t.TempDir()
	exe := filepath.Join(dir, "ripsaw")
	script := `#!/bin/sh
if [ "$2" = sleep ]; then echo $$ > "$0.pid"; trap 'echo TERM > "$0.term"; exit 143' TERM; while :; do sleep 0.05; done; fi
printf '%s|%s|' "$PWD" "$MARK"; printf '[%s]' "$@"; echo`
	if err := os.WriteFile(exe, []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	return exe, dir
}

func runShell(t *testing.T, script string) (string, string, int) {
	t.Helper()
	var out, errout bytes.Buffer
	code, _ := runOn(context.Background(), localShell, host{}, script, &out, &errout)
	return out.String(), errout.String(), code
}

// The remote command sources the host's env file and runs in the caller's
// directory if the host has it, else the same place under the host's home,
// else the host's root, unless --dir names one.
func TestRunScript(t *testing.T) {
	exe, dir := fakeRipsaw(t)
	env := filepath.Join(dir, "env.sh")
	os.WriteFile(env, []byte("export MARK=sourced\n"), 0644)
	home := t.TempDir()
	os.MkdirAll(filepath.Join(home, "code", "proj"), 0755)
	t.Setenv("HOME", home)
	h := host{Name: "pup", SSH: "pup", Ripsaw: exe, Env: env, Root: filepath.Join(dir, "runs")}
	args := []string{"run", "-l", "a b:it's", "--", "echo", "$HOME"}
	const tail = "|sourced|[run][-l][a b:it's][--][echo][$HOME]\n"

	out, errout, code := runShell(t, runScript(h, dir, "/elsewhere/home", "", args, true))
	if code != 0 || out != dir+tail || !strings.Contains(errout, "ripsaw: on pup in "+dir) {
		t.Fatalf("same path: %d %q %q", code, out, errout)
	}
	out, _, _ = runShell(t, runScript(h, "/Users/someone/code/proj", "/Users/someone", "", args, false))
	if want := filepath.Join(home, "code", "proj") + tail; out != want {
		t.Fatalf("home-relative: %q, want %q", out, want)
	}
	out, _, _ = runShell(t, runScript(h, "/nowhere/at/all", "/Users/someone", "", args, false))
	if out != h.Root+tail {
		t.Fatalf("root: %q", out)
	}
	out, _, _ = runShell(t, runScript(h, "/nowhere/at/all", "", "~/code", args, false))
	if out != filepath.Join(home, "code")+tail {
		t.Fatalf("--dir: %q", out)
	}
	// A relative --dir starts from the home directory, as localDir does here.
	if out, _, _ = runShell(t, runScript(h, dir, "", "code/proj", args, false)); out != filepath.Join(home, "code", "proj")+tail {
		t.Fatalf("relative --dir: %q", out)
	}
	h.Root = ""
	if _, errout, code = runShell(t, runScript(h, "/nowhere/at/all", "", "", args, false)); code != 125 || !strings.Contains(errout, "root") {
		t.Fatalf("no directory: %d %q", code, errout)
	}
	h.Env = filepath.Join(dir, "missing.sh")
	if _, _, code = runShell(t, runScript(h, dir, "", "", args, false)); code != 125 {
		t.Fatalf("missing env file: %d", code)
	}
}

// When the caller goes away the remote client gets SIGTERM, so its pool
// cancels the job as it does for any client that leaves.
func TestRunScriptFollowsConnection(t *testing.T) {
	exe, _ := fakeRipsaw(t)
	h := host{Name: "pup", SSH: "pup", Ripsaw: exe}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan int)
	go func() {
		code, _ := runOn(ctx, localShell, h, runScript(h, "/", "", "", []string{"run", "sleep"}, false), os.Stdout, os.Stderr)
		done <- code
	}()
	waitForFile(t, exe+".pid")
	cancel()
	select {
	case code := <-done:
		if code != 143 {
			t.Fatal("exit", code)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the remote client outlived its connection")
	}
	waitForFile(t, exe+".term")
}

func waitForFile(t *testing.T, path string) {
	t.Helper()
	for stop := time.Now().Add(5 * time.Second); time.Now().Before(stop); time.Sleep(10 * time.Millisecond) {
		if _, err := os.Stat(path); err == nil {
			return
		}
	}
	t.Fatal("no", path)
}

// run --host NAME runs the same command there and returns its exit code.
func TestRunOnNamedHost(t *testing.T) {
	startPool(t, 1)
	base := fakeHosts(t, `[{"name":"here","local":true},
		{"name":"a","ssh":"a","ripsaw":"RIPSAW","env":"ENVFILE"}]`, "a")
	env := filepath.Join(base, "env.sh")
	os.WriteFile(env, []byte("export MARK=from-a\n"), 0644)
	b, _ := os.ReadFile(filepath.Join(os.Getenv("HOME"), ".config", "ripsaw", "config.json"))
	os.WriteFile(filepath.Join(os.Getenv("HOME"), ".config", "ripsaw", "config.json"), bytes.ReplaceAll(b, []byte("ENVFILE"), []byte(env)), 0600)
	hostPool(t, base, "a", 2)

	c := command("run", "--host", "a", "-l", "p:q", "-n", "2", "--", "sh", "-c", `echo "$MARK $RIPSAW_INDEX/$RIPSAW_COUNT $(basename "$RIPSAW_HOME")"`)
	var out, errout bytes.Buffer
	c.Stdout, c.Stderr = &out, &errout
	if err := c.Run(); err != nil || out.String() != "from-a 1/2 a\nfrom-a 2/2 a\n" {
		t.Fatal(err, out.String(), errout.String())
	}
	check(t, 7, "run", "--host", "a", "--", "sh", "-c", "exit 7")
	if out := check(t, 0, "run", "--host", "a", "--dir", base, "--", "pwd"); !strings.Contains(out, base) {
		t.Fatal("--dir:", out)
	}
	// The local host runs here, as a plain run would.
	if out := check(t, 0, "run", "--host", "here", "--", "sh", "-c", `echo "${MARK:-none}"`); out != "none\n" {
		t.Fatal(out)
	}
	for _, bad := range [][]string{
		{"--host", "nope"}, {"--tag", "x"}, {"--dir", "/"}, {"--host", "a", "--tag", "x"},
		{"--host", "auto", "--solo"}, {"--host", "auto", "--after", "1"}, {"--host", "auto", "--index-base", "2"},
	} {
		check(t, 2, append(append([]string{"run"}, bad...), "--", "true")...)
	}
	nested := command("run", "--host", "a", "--", "true")
	nested.Env = append(os.Environ(), "RIPSAW_ACTIVE=1")
	if out, _ := nested.CombinedOutput(); nested.ProcessState.ExitCode() != 2 || !strings.Contains(string(out), "outermost") {
		t.Fatal("inside a task:", string(out))
	}
}

// run --host auto places one task on the best host and says which.
func TestRunAutoChoosesHost(t *testing.T) {
	startPool(t, 1)
	base := fakeHosts(t, `[{"name":"here","local":true},
		{"name":"a","ssh":"a","ripsaw":"RIPSAW","tags":["big"]},
		{"name":"down","ssh":"down","ripsaw":"RIPSAW","tags":["big"]}]`, "a")
	hostPool(t, base, "a", 3)
	c := command("run", "--host", "auto", "--", "sh", "-c", `basename "$RIPSAW_HOME"`)
	var out, errout bytes.Buffer
	c.Stdout, c.Stderr = &out, &errout
	if err := c.Run(); err != nil || out.String() != "a\n" || !strings.Contains(errout.String(), "chose a") {
		t.Fatal(err, out.String(), errout.String())
	}
	if out := check(t, 0, "run", "--host", "auto", "--tag", runtime.GOOS, "--memory-need", "1M", "--", "sh", "-c", `basename "$RIPSAW_HOME"`); !strings.Contains(out, "a\n") {
		t.Fatal(out)
	}
}

// -n N --host auto splits the batch into chunks the hosts pull, numbered
// as one batch, and sums up per host. An unreachable host is skipped.
func TestFanOutAcrossHosts(t *testing.T) {
	startPool(t, 2)
	base := fakeHosts(t, `[{"name":"here","local":true},
		{"name":"a","ssh":"a","ripsaw":"RIPSAW"},
		{"name":"b","ssh":"b","ripsaw":"RIPSAW"},
		{"name":"down","ssh":"down","ripsaw":"RIPSAW"}]`, "a", "b")
	hostPool(t, base, "a", 2)
	hostPool(t, base, "b", 2)
	log := filepath.Join(base, "ran")
	c := command("run", "-n", "30", "--host", "auto", "--", "sh", "-c", `echo "$RIPSAW_INDEX $RIPSAW_COUNT $(basename "$RIPSAW_HOME")" >> `+log+`; echo "out $RIPSAW_INDEX"`)
	var out, errout bytes.Buffer
	c.Stdout, c.Stderr = &out, &errout
	if err := c.Run(); err != nil {
		t.Fatal(err, errout.String())
	}
	data, _ := os.ReadFile(log)
	seen, where := map[int]bool{}, map[string]int{}
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		f := strings.Fields(line)
		i, _ := strconv.Atoi(f[0])
		if seen[i] || f[1] != "30" {
			t.Fatalf("index %s count %s again or wrong:\n%s", f[0], f[1], data)
		}
		seen[i] = true
		where[f[2]]++
	}
	if len(seen) != 30 || len(where) < 2 {
		t.Fatalf("indices %d over %v", len(seen), where)
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	slices.Sort(lines)
	if len(lines) != 30 || !strings.HasPrefix(lines[0], "out ") {
		t.Fatal("stdout keeps whole lines:", out.String())
	}
	for _, want := range []string{"30 tasks", "chunks of 2", "ripsaw: a: ", "succeeded"} {
		if !strings.Contains(errout.String(), want) {
			t.Errorf("stderr lacks %q:\n%s", want, errout.String())
		}
	}

	// A failed chunk fails the fan-out with its code. A chunk is a slice of
	// a batch even when it holds one task, so that code is 1, as a batch's.
	c = command("run", "-n", "6", "--host", "auto", "--", "sh", "-c", `[ "$RIPSAW_INDEX" != 4 ] || exit 3`)
	errout.Reset()
	c.Stderr = &errout
	if c.Run(); c.ProcessState.ExitCode() != 1 || !strings.Contains(errout.String(), "failed") {
		t.Fatal(c.ProcessState.ExitCode(), errout.String())
	}
	check(t, 2, "run", "-n", "6", "--host", "auto", "--detach", "--", "true")
	// Each chunk is its own run, so --max would multiply by the chunks.
	if out := check(t, 2, "run", "-n", "6", "--host", "auto", "--max", "1", "--", "true"); !strings.Contains(out, "--max") {
		t.Fatal(out)
	}
}

// A host that refuses its chunks before admission, here one whose ripsaw
// predates --index-base, is left out at its first refusal, and the other
// hosts run every task. Its pool reports no release, so only the refusal
// shows it.
func TestFanOutSkipsRefusingHost(t *testing.T) {
	startPool(t, 2)
	base := fakeHosts(t, `[{"name":"here","local":true},
		{"name":"a","ssh":"a","ripsaw":"RIPSAW"},
		{"name":"old","ssh":"old","ripsaw":"OLD"}]`, "a", "old")
	old := filepath.Join(base, "old-ripsaw")
	os.WriteFile(old, []byte("#!/bin/sh\n[ \"$1\" = status ] && exec '"+os.Args[0]+"' \"$@\"\n"+
		"echo 'flag provided but not defined: -index-base' >&2\nexit 2\n"), 0755)
	config := filepath.Join(os.Getenv("HOME"), ".config", "ripsaw", "config.json")
	b, _ := os.ReadFile(config)
	os.WriteFile(config, bytes.ReplaceAll(b, []byte("OLD"), []byte(old)), 0600)
	hostPool(t, base, "a", 2)
	hostPool(t, base, "old", 2)
	log := filepath.Join(base, "ran")
	c := command("run", "-n", "24", "--host", "auto", "--", "sh", "-c", `echo "$RIPSAW_INDEX" >> `+log)
	var errout bytes.Buffer
	c.Stderr = &errout
	if err := c.Run(); err != nil {
		t.Fatal(err, errout.String())
	}
	data, _ := os.ReadFile(log)
	lines := strings.Fields(string(data))
	slices.Sort(lines)
	if len(lines) != 24 || len(slices.Compact(lines)) != 24 {
		t.Fatalf("ran %q\n%s", lines, errout.String())
	}
	for _, want := range []string{"over here, a, old", "old: left out after", "old: flag provided"} {
		if !strings.Contains(errout.String(), want) {
			t.Errorf("stderr lacks %q:\n%s", want, errout.String())
		}
	}
}

// Local chunks follow the fan-out client as remote ones do: kill -9 of the
// client ends them, and their pool cancels the runs.
func TestFanOutLocalChunksFollowClient(t *testing.T) {
	startPool(t, 2)
	base := fakeHosts(t, `[{"name":"here","local":true},{"name":"a","ssh":"a","ripsaw":"RIPSAW"}]`, "a")
	hostPool(t, base, "a", 2)
	c := command("run", "-n", "4", "--host", "auto", "--", "sleep", "60")
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Process.Kill(); c.Wait() })
	until(t, func(v snapshot) bool { return len(v.Tasks) == 2 })
	c.Process.Kill()
	c.Wait()
	until(t, func(v snapshot) bool { return len(v.Tasks) == 0 && len(v.Jobs) == 0 })
}
