package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/shreeve/ripsaw/internal/pool"
)

func TestTokenStep(t *testing.T) {
	for _, c := range []struct {
		r            cpuReading
		issued, want int
	}{
		{cpuReading{Available: 9, Running: 1}, 0, 4},                     // grow by half the spare CPUs
		{cpuReading{Available: 1, Running: 1}, 0, 1},                     // at least one
		{cpuReading{Available: 9, Running: 1}, 4, 3},                     // never past the limit (8 slots: 7 tokens)
		{cpuReading{Available: 9, Running: 1}, 7, 0},                     // at the limit
		{cpuReading{Available: 9}, 0, 0},                                 // the task has not started
		{cpuReading{Available: 0.9, Running: 1}, 2, 0},                   // less than one CPU: hold
		{cpuReading{Available: -2.5, Running: 1}, 5, -3},                 // over budget: take back the excess
		{cpuReading{Available: -9, Running: 1}, 2, -2},                   // never below the implicit slot
		{cpuReading{Available: 0.5, Contended: true, Running: 1}, 3, -1}, // others wait for a CPU
		{cpuReading{Available: -1, Contended: true, Running: 1}, 3, -2},
		{cpuReading{Available: 5, Contended: true, Running: 1}, 3, 0}, // never grow while others wait
	} {
		if got := tokenStep(c.r, c.issued, 8); got != c.want {
			t.Errorf("%+v issued %d: got %d, want %d", c.r, c.issued, got, c.want)
		}
	}
}

func TestMakeflags(t *testing.T) {
	const auth = "--jobserver-auth=fifo:/x/fifo"
	for old, want := range map[string]string{
		"":    auth,
		"-j8": auth,
		"ks -j4 --jobserver-auth=fifo:/old --no-print-directory": "ks " + auth + " --no-print-directory",
		"--jobs=3 --jobserver-fds=3,4 -l4 -- CC=gcc A=b\\ c":     "-l4 " + auth + " -- CC=gcc A=b\\ c",
		// make 3.81 writes an unlimited -j into its first word of letters.
		"kj --no-print-directory": "k " + auth + " --no-print-directory",
		"j -l4":                   "-l4 " + auth,
		"jkj":                     "k " + auth,
	} {
		if got := makeflags(old, "/x/fifo"); got != want {
			t.Errorf("%q: got %q, want %q", old, got, want)
		}
	}
}

// The pool tells a jobserver its spare CPUs, whether other work waits for
// one, and how many of its own submissions' tasks run.
func TestCPUReading(t *testing.T) {
	s := observationPool(2)
	mine := s.pool.Add(pool.Spec{Project: "a", Label: "a:make", Count: 1})
	s.jobs[mine] = &batch{client: &client{}, pid: 42}
	now := time.Now()
	if r := s.cpuReading(42); r.Running != 0 || r.Available != 2 || r.Contended {
		t.Fatal("queued", r)
	}
	x := s.pool.Next(now)
	if r := s.cpuReading(42); r.Running != 1 || r.Available != 1 || r.Contended {
		t.Fatal("running", r)
	}
	if r := s.cpuReading(7); r.Running != 0 {
		t.Fatal("another process", r)
	}
	// The build grows to three CPUs; another project's job waits for one.
	s.pool.Sample(now.Add(time.Second), map[*pool.Task]time.Duration{x: 3 * time.Second})
	s.pool.Sample(now.Add(2*time.Second), map[*pool.Task]time.Duration{x: 6 * time.Second})
	if r := s.cpuReading(42); r.Available != -1 || r.Contended {
		t.Fatal("over budget, nothing waiting", r)
	}
	other := s.pool.Add(pool.Spec{Project: "b", Label: "b:test", Count: 1})
	s.jobs[other] = &batch{client: &client{}, pid: 7}
	if r := s.cpuReading(42); r.Available != -1 || !r.Contended || r.Running != 1 {
		t.Fatal("contended", r)
	}
}

// fifoClient stands in for make: it takes tokens and gives them back.
type fifoClient struct{ fd int }

func openClient(t *testing.T, path string) *fifoClient {
	fd, err := syscall.Open(path, syscall.O_RDWR|syscall.O_NONBLOCK, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { syscall.Close(fd) })
	return &fifoClient{fd}
}

func (c *fifoClient) take() int {
	n := 0
	var b [64]byte
	for {
		k, err := syscall.Read(c.fd, b[:])
		if k <= 0 || err != nil {
			return n
		}
		n += k
	}
}

func (c *fifoClient) give(n int) {
	if _, err := syscall.Write(c.fd, []byte(strings.Repeat("+", n))); err != nil {
		panic(err)
	}
}

type fakeReadings struct {
	sync.Mutex
	r cpuReading
}

func (f *fakeReadings) set(r cpuReading) { f.Lock(); f.r = r; f.Unlock() }
func (f *fakeReadings) read() (cpuReading, error) {
	f.Lock()
	defer f.Unlock()
	return f.r, nil
}

func waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for stop := time.Now().Add(5 * time.Second); time.Now().Before(stop); time.Sleep(5 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatal("never:", what)
}

// takeAll reads n tokens from the FIFO, and no more. While a token sits
// unused the jobserver takes one out and writes it back on each tick, so
// one read can find a token missing: under -race it read 3 of 4.
func takeAll(t *testing.T, c *fifoClient, n int) {
	t.Helper()
	got := 0
	waitFor(t, "the tokens issued", func() bool { got += c.take(); return got >= n })
	if got != n {
		t.Fatal("took", got)
	}
}

// Hold steady for a few ticks and check nothing changes.
func steady(t *testing.T, js *jobserver, want int) {
	t.Helper()
	time.Sleep(60 * time.Millisecond)
	if got := js.Issued(); got != want {
		t.Fatalf("issued %d, want %d", got, want)
	}
}

func TestJobserverFollowsPool(t *testing.T) {
	readings := &fakeReadings{r: cpuReading{Available: 0, Running: 1}}
	js, err := openJobserver(6, readings.read)
	if err != nil {
		t.Fatal(err)
	}
	defer js.Close()
	js.start(5 * time.Millisecond)
	build := openClient(t, js.path)
	steady(t, js, 0)

	readings.set(cpuReading{Available: 9, Running: 1})
	waitFor(t, "growth", func() bool { return js.Issued() == 4 })
	// Unused tokens in the FIFO: no more until the build takes them.
	steady(t, js, 4)
	takeAll(t, build, 4)
	waitFor(t, "growth to the limit", func() bool { return js.Issued() == 5 })
	takeAll(t, build, 1)
	steady(t, js, 5)

	// Over budget: returned tokens are absorbed, held ones stay out.
	readings.set(cpuReading{Available: -3, Running: 1})
	steady(t, js, 5)
	build.give(2)
	waitFor(t, "absorbing", func() bool { return js.Issued() == 3 })
	readings.set(cpuReading{Available: 0, Running: 1})
	steady(t, js, 3) // an absorb started on the last reading has ended
	build.give(3)
	steady(t, js, 3)

	// Another job waits for a CPU: the build gives tokens back until none are out.
	readings.set(cpuReading{Available: 0.5, Contended: true, Running: 1})
	waitFor(t, "yielding", func() bool { return js.Issued() == 0 })
	if n := build.take(); n != 0 {
		t.Fatal("left in the FIFO", n)
	}
	readings.set(cpuReading{Available: 9})
	steady(t, js, 0)
}

// A try killed while its build held tokens never gives them back. Once no
// task of the client is live, the jobserver takes back what is left and
// counts none out, so the next try gets its share again.
func TestJobserverReclaimsLeakedTokens(t *testing.T) {
	readings := &fakeReadings{r: cpuReading{Available: 9, Running: 1}}
	js, err := openJobserver(4, readings.read)
	if err != nil {
		t.Fatal(err)
	}
	defer js.Close()
	js.start(5 * time.Millisecond)
	build := openClient(t, js.path)
	got := 0
	waitFor(t, "three tokens", func() bool { got += build.take(); return got == 3 })
	// The try is killed holding all three; the next has not started yet.
	readings.set(cpuReading{Available: 9})
	waitFor(t, "the leaked tokens written off", func() bool { return js.Issued() == 0 })
	readings.set(cpuReading{Available: 9, Running: 1})
	got = 0
	waitFor(t, "three tokens for the next try", func() bool { got += build.take(); return got == 3 })
}

// A pool without the reading leaves the build at one job and says so once.
func TestJobserverOldPool(t *testing.T) {
	calls := 0
	js, err := openJobserver(4, func() (cpuReading, error) { calls++; return cpuReading{}, errOldPool })
	if err != nil {
		t.Fatal(err)
	}
	js.start(time.Millisecond)
	time.Sleep(30 * time.Millisecond)
	js.Close()
	if calls != 1 || js.Issued() != 0 {
		t.Fatal(calls, js.Issued())
	}
}

func TestJobserverCleanup(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	js, err := openJobserver(2, func() (cpuReading, error) { return cpuReading{}, nil })
	if err != nil {
		t.Fatal(err)
	}
	if st, err := os.Stat(js.path); err != nil || st.Mode()&os.ModeNamedPipe == 0 || st.Mode().Perm() != 0600 {
		t.Fatal(st, err)
	}
	js.start(time.Millisecond)
	js.Close()
	if _, err := os.Stat(js.dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("left", js.dir, err)
	}
	// A client killed outright leaves its directory; the next one removes it.
	cmd := exec.Command("true")
	cmd.Run()
	dead := filepath.Join(tmp, fmt.Sprintf("ripsaw-jobserver-%d-1", cmd.Process.Pid))
	live := filepath.Join(tmp, fmt.Sprintf("ripsaw-jobserver-%d-2", os.Getppid()))
	os.Mkdir(dead, 0700)
	os.Mkdir(live, 0700)
	sweepJobservers()
	if _, err := os.Stat(dead); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("dead client's directory left")
	}
	if _, err := os.Stat(live); err != nil {
		t.Fatal("live client's directory removed")
	}

	// With a TMPDIR make cannot carry, the FIFO goes in /tmp, and so does
	// the sweep.
	t.Setenv("TMPDIR", filepath.Join(tmp, "with space"))
	dead = filepath.Join("/tmp", fmt.Sprintf("ripsaw-jobserver-%d-3", cmd.Process.Pid))
	if err := os.Mkdir(dead, 0700); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dead) })
	sweepJobservers()
	if _, err := os.Stat(dead); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("dead client's directory left in /tmp")
	}
}

// GNU make 4.2 and 4.3 abort on a FIFO jobserver. A fake make 4.3 stands in:
// it fails as the real one does on fifo:, and otherwise takes a token from
// the inherited descriptors and gives it back. The client passes the FIFO
// as descriptors to such a make, whether it is the command or the make a
// script runs from PATH.
func TestJobserverPipeOnlyMake(t *testing.T) {
	startPool(t, 4)
	dir := t.TempDir()
	fake := filepath.Join(dir, "make")
	os.WriteFile(fake, []byte(`#!/bin/sh
if [ "$1" = --version ]; then echo "GNU Make 4.3"; exit 0; fi
auth=$(printf '%s\n' $MAKEFLAGS | sed -n 's/^--jobserver-auth=//p')
case $auth in
fifo:*) echo "make: *** internal error: invalid --jobserver-auth string '$auth'.  Stop." >&2; exit 2;;
esac
r=${auth%,*} w=${auth#*,}
eval "exec 5<&$r 6>&$w" || exit 3
tok=$(dd bs=1 count=1 <&5 2>/dev/null)
printf %s "$tok" >&6
echo "$tok $(printf '%s\n' $CARGO_MAKEFLAGS | sed -n 's/^--jobserver-auth=//p')"
`), 0755)
	out := check(t, 0, "run", "--jobserver-max", "3", "--", fake)
	if !regexp.MustCompile(`^\+ \d+,\d+\n$`).MatchString(out) {
		t.Fatalf("%q", out)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	if out = check(t, 0, "run", "--jobserver", "--", "sh", "-c", "make"); !strings.HasPrefix(out, "+ ") {
		t.Fatalf("%q", out)
	}
	if !pipeOnlyMake("cargo") || !pipeOnlyMake(fake) {
		t.Fatal("make 4.3 on PATH")
	}
	os.WriteFile(fake, []byte("#!/bin/sh\necho 'GNU Make 4.4.1'\n"), 0755)
	if pipeOnlyMake("cargo") || pipeOnlyMake(fake) {
		t.Fatal("make 4.4 takes the FIFO")
	}
}

// End to end: the task sees the jobserver, tokens arrive while the pool has
// CPUs, and a client stopped by a signal removes the FIFO.
func TestJobserverCLI(t *testing.T) {
	startPool(t, 4)
	check(t, 2, "run", "--jobserver", "--detach", "--", "true")
	t.Setenv("RIPSAW_ACTIVE", "1")
	check(t, 2, "run", "--jobserver", "--", "true")
	t.Setenv("RIPSAW_ACTIVE", "")

	dir := t.TempDir()
	out := filepath.Join(dir, "flags")
	client := command("run", "--jobserver", "--jobserver-max", "3", "--", "sh", "-c",
		`printf '%s\n%s\n' "$MAKEFLAGS" "$CARGO_MAKEFLAGS" > "$0.tmp" && mv "$0.tmp" "$0"; sleep 30`, out)
	client.Stderr = os.Stderr
	if err := client.Start(); err != nil {
		t.Fatal(err)
	}
	defer client.Process.Kill()
	var lines []string
	waitFor(t, "the task's MAKEFLAGS", func() bool {
		data, err := os.ReadFile(out)
		lines = strings.Split(strings.TrimSpace(string(data)), "\n")
		return err == nil
	})
	m := regexp.MustCompile(`^--jobserver-auth=fifo:(\S+)$`).FindStringSubmatch(lines[0])
	if m == nil || len(lines) != 2 || lines[1] != lines[0] {
		t.Fatalf("flags %q", lines)
	}
	build := openClient(t, m[1])
	got := 0
	waitFor(t, "two tokens", func() bool { got += build.take(); return got == 2 })
	time.Sleep(time.Second) // two more readings: the limit holds
	if n := build.take(); n != 0 {
		t.Fatal("past --jobserver-max", n)
	}
	client.Process.Signal(syscall.SIGTERM)
	client.Wait()
	if _, err := os.Stat(filepath.Dir(m[1])); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("FIFO left after SIGTERM", err)
	}
}

// gnuMake finds GNU make 4.4 or newer, the first with FIFO jobservers.
func gnuMake() string {
	for _, name := range []string{"gmake", "make"} {
		path, err := exec.LookPath(name)
		if err != nil {
			continue
		}
		out, _ := exec.Command(path, "--version").Output()
		m := regexp.MustCompile(`^GNU Make (\d+)\.(\d+)`).FindSubmatch(out)
		if m == nil {
			continue
		}
		major, _ := strconv.Atoi(string(m[1]))
		minor, _ := strconv.Atoi(string(m[2]))
		if major > 4 || major == 4 && minor >= 4 {
			return path
		}
	}
	return ""
}

// Real GNU make obeys the limit, and gives up its extra jobs when the pool
// goes over budget.
func TestJobserverGNUMake(t *testing.T) {
	gmake := gnuMake()
	if gmake == "" {
		t.Skip("needs GNU make 4.4 or newer")
	}
	dir := t.TempDir()
	var targets []string
	for i := range 24 {
		targets = append(targets, fmt.Sprintf("t%d", i))
	}
	makefile := "all: " + strings.Join(targets, " ") + "\n" + strings.Join(targets, " ") +
		":\n\t@echo + >> log; sleep 0.25; echo - >> log\n"
	os.WriteFile(filepath.Join(dir, "Makefile"), []byte(makefile), 0644)
	readings := &fakeReadings{r: cpuReading{Available: 100, Running: 1}}
	js, err := openJobserver(3, readings.read)
	if err != nil {
		t.Fatal(err)
	}
	defer js.Close()
	js.start(20 * time.Millisecond)
	cmd := exec.Command(gmake, "-s")
	cmd.Dir = dir
	cmd.Env = js.env(os.Environ())
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	logged := func() []string {
		data, _ := os.ReadFile(filepath.Join(dir, "log"))
		return strings.Fields(string(data))
	}
	waitFor(t, "three jobs at once", func() bool { return peak(logged()) == 3 })
	readings.set(cpuReading{Available: -100, Running: 1})
	waitFor(t, "every token back", func() bool { return js.Issued() == 0 })
	mark := len(logged())
	if err := cmd.Wait(); err != nil {
		t.Fatal(err)
	}
	all := logged()
	if peak(all) != 3 {
		t.Fatal("peak", peak(all))
	}
	// After the last token came back, make ran one job at a time.
	running := 0
	for _, e := range all[:mark] {
		running += map[string]int{"+": 1, "-": -1}[e]
	}
	for _, e := range all[mark:] {
		running += map[string]int{"+": 1, "-": -1}[e]
		if running > 1 && e == "+" {
			t.Fatalf("%d jobs after the tokens were taken back", running)
		}
	}
}

func peak(events []string) int {
	running, most := 0, 0
	for _, e := range events {
		if e == "+" {
			running++
		} else {
			running--
		}
		most = max(most, running)
	}
	return most
}
