package main

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

// As a host's ssh with a DIR/X.fault file, the test binary runs the script
// and breaks the connection where the fault says.
func init() {
	if fault := os.Getenv("RIPSAW_TEST_SSH"); fault != "" {
		dir, script := os.Getenv("RIPSAW_TEST_SSH_DIR"), os.Getenv("RIPSAW_TEST_SSH_SCRIPT")
		for _, name := range []string{"RIPSAW_TEST_SSH", "RIPSAW_TEST_SSH_DIR", "RIPSAW_TEST_SSH_SCRIPT"} {
			os.Unsetenv(name)
		}
		os.Exit(faultySSH(fault, dir, script))
	}
}

// Where a connection breaks. Each exits 255, as ssh does, and closes the
// script's stdin, as sshd does.
const (
	dropReady    = "ready"    // before the ready marker arrives
	dropUnseen   = "unseen"   // once DIR.started exists, with the admitted marker still on its way
	dropAdmitted = "admitted" // once DIR.started exists, after the admitted marker arrived
	killUnseen   = "kill"     // as dropUnseen, but ssh itself is killed
	muteReady    = "mute"     // never: the ready marker just does not arrive
)

func faultySSH(fault, dir, script string) int {
	cmd := exec.Command("sh", "-c", script)
	in, _ := cmd.StdinPipe()
	out, _ := cmd.StdoutPipe()
	errs, _ := cmd.StderrPipe()
	if err := cmd.Start(); err != nil {
		return 1
	}
	pids, _ := os.OpenFile(dir+".pids", os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0600)
	fmt.Fprintf(pids, "%d\n%d\n", os.Getpid(), cmd.Process.Pid)
	pids.Close()
	go func() {
		io.Copy(in, os.Stdin)
		in.Close()
	}()
	copied := make(chan bool)
	go func() {
		io.Copy(os.Stdout, out)
		close(copied)
	}()
	started := func() {
		for stop := time.Now().Add(5 * time.Second); time.Now().Before(stop); time.Sleep(5 * time.Millisecond) {
			if _, err := os.Stat(dir + ".started"); err == nil {
				return
			}
		}
	}
	for r := bufio.NewReader(errs); ; {
		line, err := r.ReadString('\n')
		switch {
		case strings.HasSuffix(line, readyMarker):
			if fault == dropReady {
				return 255
			}
			if fault == muteReady {
				os.WriteFile(dir+".started", nil, 0600)
				line = ""
			}
		case strings.HasSuffix(line, admittedMarker):
			switch fault {
			case dropAdmitted:
				os.Stderr.WriteString(line)
				started()
				return 255
			case dropUnseen:
				started()
				return 255
			case killUnseen:
				started()
				syscall.Kill(os.Getpid(), syscall.SIGKILL)
			}
		}
		os.Stderr.WriteString(line)
		if err != nil {
			break
		}
	}
	<-copied
	code, _ := exitCode(cmd.Wait())
	return code
}

// faultyFanOut starts a pool here and one for each host in faults, whose
// connections break as the fault says ("" for a sound one). Tasks log their
// index and host; on a faulty host they then hang until cancelled.
func faultyFanOut(t *testing.T, faults map[string]string) (base string, run func(args ...string) (stderr string, code int, ran map[int][]string)) {
	t.Helper()
	startPool(t, 2)
	targets, names := `[{"name":"here","local":true}`, []string{}
	for name := range faults {
		targets += fmt.Sprintf(`,{"name":%q,"ssh":%q,"ripsaw":"RIPSAW","tags":["far"]}`, name, name)
		names = append(names, name)
	}
	base = fakeHosts(t, targets+"]", names...)
	for name, fault := range faults {
		hostPool(t, base, name, 2)
		if fault != "" {
			os.WriteFile(filepath.Join(base, name+".fault"), []byte(fault), 0600)
		}
	}
	log := filepath.Join(base, "ran")
	task := fmt.Sprintf(`h=$(basename "$RIPSAW_HOME"); [ -d "%[1]s/$h" ] || h=here; echo "$RIPSAW_INDEX $h" >> %[1]s/ran
if [ -e "%[1]s/$h.fault" ]; then touch "%[1]s/$h.started"; exec sleep 60; fi`, base)
	return base, func(args ...string) (string, int, map[int][]string) {
		t.Helper()
		os.Remove(log)
		c := command(append(append([]string{"run"}, args...), "--", "sh", "-c", task)...)
		var errout bytes.Buffer
		c.Stderr = &errout
		c.Run()
		data, _ := os.ReadFile(log)
		ran := map[int][]string{}
		for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
			if f := strings.Fields(line); len(f) == 2 {
				i, _ := strconv.Atoi(f[0])
				ran[i] = append(ran[i], f[1])
			}
		}
		return errout.String(), c.ProcessState.ExitCode(), ran
	}
}

var rerunFlags = regexp.MustCompile(`--index-base (\d+) -n (\d+) --count-total (\d+)`)

// A connection that drops before the ready marker certainly started
// nothing: the chunk goes to another host and every task runs once.
func TestFanOutDropBeforeReady(t *testing.T) {
	_, run := faultyFanOut(t, map[string]string{"a": dropReady})
	errout, code, ran := run("-n", "8", "--host", "auto")
	if code != 0 || len(ran) != 8 {
		t.Fatal(code, ran, errout)
	}
	for i, hosts := range ran {
		if len(hosts) != 1 || hosts[0] == "a" {
			t.Fatalf("index %d ran on %v\n%s", i, hosts, errout)
		}
	}
}

// A connection that drops once a chunk may have started never leads to a
// second run by default, whether or not the admitted marker arrived. The
// batch fails, and the summary's flags cover exactly the tasks in doubt.
func TestFanOutDropNotRerun(t *testing.T) {
	for _, fault := range []string{dropUnseen, killUnseen, dropAdmitted} {
		t.Run(fault, func(t *testing.T) {
			_, run := faultyFanOut(t, map[string]string{"a": fault})
			errout, code, ran := run("-n", "8", "--host", "auto")
			for i, hosts := range ran {
				if len(hosts) != 1 {
					t.Errorf("index %d ran on %v", i, hosts)
				}
			}
			if want := map[bool]int{true: 137, false: 255}[fault == killUnseen]; code != want {
				t.Errorf("exit %d, want %d", code, want)
			}
			named := map[int]bool{}
			for _, m := range rerunFlags.FindAllStringSubmatch(errout, -1) {
				from, _ := strconv.Atoi(m[1])
				n, _ := strconv.Atoi(m[2])
				for i := from + 1; i <= from+n; i++ {
					named[i] = true
				}
				if m[3] != "8" {
					t.Error("count total", m[3])
				}
			}
			for i := 1; i <= 8; i++ {
				// A lost chunk's task may not have started, but any task
				// that finished elsewhere must not be named.
				if done := len(ran[i]) == 1 && ran[i][0] == "here"; done == named[i] {
					t.Errorf("index %d: ran on %v, named %v", i, ran[i], named[i])
				}
			}
			if len(named) == 0 || t.Failed() {
				t.Fatal(errout)
			}
			// The flags work as printed.
			flags := strings.Fields(rerunFlags.FindString(errout))
			if errout, code, _ := run(append(flags, "--host", "here")...); code != 0 {
				t.Fatal(code, errout)
			}
		})
	}
}

// With -r the caller has said tasks may run again, so a lost chunk goes to
// another host and the batch succeeds.
func TestFanOutDropRerunWithRetries(t *testing.T) {
	for _, fault := range []string{dropUnseen, dropAdmitted} {
		t.Run(fault, func(t *testing.T) {
			_, run := faultyFanOut(t, map[string]string{"a": fault})
			errout, code, ran := run("-n", "8", "-r", "1", "--host", "auto")
			if code != 0 || !strings.Contains(errout, "they ran again on another host") || rerunFlags.MatchString(errout) {
				t.Fatal(code, ran, errout)
			}
			for i := 1; i <= 8; i++ {
				here := 0
				for _, h := range ran[i] {
					if h == "here" {
						here++
					}
				}
				if here != 1 || len(ran[i]) > 2 {
					t.Errorf("index %d ran on %v", i, ran[i])
				}
			}
		})
	}
}

// When every host is gone, a lost chunk counts as failed even with -r, and
// the tasks no host took never started.
func TestFanOutAllHostsGone(t *testing.T) {
	_, run := faultyFanOut(t, map[string]string{"a": dropAdmitted, "b": dropAdmitted})
	errout, code, ran := run("-n", "16", "-r", "5", "--host", "auto", "--tag", "far")
	if code != 255 || !strings.Contains(errout, "never started") || !rerunFlags.MatchString(errout) {
		t.Fatal(code, ran, errout)
	}
	for i, hosts := range ran {
		if len(hosts) > 2 || len(hosts) == 2 && hosts[0] == hosts[1] {
			t.Errorf("index %d ran on %v", i, hosts)
		}
	}
}

// A client told to stop while a host has yet to say ready leaves at once,
// starts nothing there and leaves no process behind.
func TestFanOutCancelBeforeReady(t *testing.T) {
	base, _ := faultyFanOut(t, map[string]string{"a": muteReady})
	log := filepath.Join(base, "ran")
	c := command("run", "-n", "8", "--host", "auto", "--", "sh", "-c", `basename "$RIPSAW_HOME" >> `+log)
	var errout bytes.Buffer
	c.Stderr = &errout
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Process.Kill() })
	waitForFile(t, filepath.Join(base, "a.started"))
	start := time.Now()
	c.Process.Signal(syscall.SIGTERM)
	c.Wait()
	if ws := c.ProcessState.Sys().(syscall.WaitStatus); !ws.Signaled() || ws.Signal() != syscall.SIGTERM || time.Since(start) > 4*time.Second {
		t.Fatal(c.ProcessState, time.Since(start), errout.String())
	}
	if data, _ := os.ReadFile(log); strings.Contains(string(data), "a\n") {
		t.Fatal("a chunk started without go:", string(data))
	}
	pids, _ := os.ReadFile(filepath.Join(base, "a.pids"))
	if len(pids) == 0 {
		t.Fatal("no pids")
	}
	for _, s := range strings.Fields(string(pids)) {
		pid, _ := strconv.Atoi(s)
		for stop := time.Now().Add(5 * time.Second); syscall.Kill(pid, 0) == nil; time.Sleep(10 * time.Millisecond) {
			if time.Now().After(stop) {
				t.Fatal("left behind: process", pid)
			}
		}
	}
}

// A task may print text that looks like the markers. It neither starts nor
// admits anything, and it comes through whole.
func TestFanOutMarkerLikeOutput(t *testing.T) {
	startPool(t, 2)
	base := fakeHosts(t, `[{"name":"here","local":true},{"name":"a","ssh":"a","ripsaw":"RIPSAW"}]`, "a")
	hostPool(t, base, "a", 2)
	c := command("run", "-n", "8", "--host", "auto", "--", "sh", "-c", `echo "ripsaw: chunk ready" >&2; echo "ripsaw: chunk admitted" >&2`)
	var errout bytes.Buffer
	c.Stderr = &errout
	err := c.Run()
	for _, text := range []string{": ripsaw: chunk ready\n", ": ripsaw: chunk admitted\n"} {
		if n := strings.Count(errout.String(), text); err != nil || n != 8 {
			t.Errorf("%v: %d of 8 %q\n%s", err, n, text, errout.String())
		}
	}
}

// How a remote chunk's end is judged, by what it said and how it ended. The
// go line is sent only after ready, and nothing outlives the call.
func TestRunChunkEnds(t *testing.T) {
	const ready, readGo, admitted = "echo 'ripsaw: chunk ready' >&2; ", "read -r go; [ \"$go\" = go ] || exit 9; ", "echo 'ripsaw: chunk admitted' >&2; "
	before := runtime.NumGoroutine()
	for _, c := range []struct {
		name, script string
		code         int
		how          chunkEnd
	}{
		{"unreachable", "exit 255", 255, refused},
		{"no directory", "exit 125", 125, refused},
		{"early admitted text", admitted + "exit 125", 125, refused},
		{"drop after go", ready + readGo + "exit 255", 255, lost},
		{"ssh killed after go", ready + readGo + "kill -9 $$", 137, lost},
		{"refused after go", ready + readGo + "exit 2", 2, refused},
		{"client killed after go", ready + readGo + "exit 137", 137, lost},
		{"drop after admission", ready + readGo + admitted + "exit 255", 255, lost},
		{"ran", ready + readGo + admitted + "exit 0", 0, ran},
		{"failed", ready + readGo + admitted + "exit 1", 1, ran},
		{"split marker", ready + readGo + "printf 'ripsaw: chunk ' >&2; sleep 0.05; printf 'admitted\\n' >&2; exit 1", 1, ran},
	} {
		var mu sync.Mutex
		var out bytes.Buffer
		w := func() *lineWriter { return &lineWriter{mu: &mu, w: &out} }
		if code, how := runChunk(context.Background(), localShell, host{Name: "a"}, c.script, w(), w()); code != c.code || how != c.how {
			t.Errorf("%s: exit %d, end %d; want %d, %d\n%s", c.name, code, how, c.code, c.how, out.String())
		}
	}
	// A local chunk waits for no go line, and its 255 is a plain failure.
	var mu sync.Mutex
	w := func() *lineWriter { return &lineWriter{mu: &mu, w: io.Discard} }
	if code, how := runChunk(context.Background(), localShell, host{Local: true}, admitted+"exit 255", w(), w()); code != 255 || how != ran {
		t.Error("local:", code, how)
	}
	// Cancelled while waiting for ready: the script reads EOF and leaves.
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(50*time.Millisecond, cancel)
	start := time.Now()
	if _, how := runChunk(ctx, localShell, host{Name: "a"}, "read -r go || exit 125; sleep 60", w(), w()); how != refused || time.Since(start) > 3*time.Second {
		t.Error("cancelled:", how, time.Since(start))
	}
	for stop := time.Now().Add(2 * time.Second); runtime.NumGoroutine() > before; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(stop) {
			t.Fatalf("%d goroutines, %d before", runtime.NumGoroutine(), before)
		}
	}
}

// Only a whole go line launches; EOF and anything else do not.
func TestAwaitGo(t *testing.T) {
	for in, want := range map[string]string{"go\n": "launched\n", "": "", "go": "", "g": "", "gone\n": "", "\n": ""} {
		cmd := exec.Command("sh", "-c", awaitGo+"echo launched")
		cmd.Stdin = strings.NewReader(in)
		if out, _ := cmd.Output(); string(out) != want {
			t.Errorf("%q: %q", in, out)
		}
	}
}

// A lost chunk moves on at most as often as -r allows, never back to a host
// that lost one, and refusals on the way do not count.
func TestPullChunksRetriesLost(t *testing.T) {
	for _, c := range []struct{ retries, ran, code int }{{0, 1, 255}, {1, 2, 255}, {2, 3, 0}} {
		var mu sync.Mutex
		var runs []int
		results := pullChunks(context.Background(), 4, 1, 1, c.retries, func(_ context.Context, host int, _ chunk) (int, chunkEnd) {
			mu.Lock()
			defer mu.Unlock()
			runs = append(runs, host)
			if len(runs) <= 2 {
				return 255, lost
			}
			return 0, ran
		})
		var out strings.Builder
		code := summarize(&out, make([]hostView, 4), results, 1)
		if len(runs) != c.ran || code != c.code || len(runs) > 1 && runs[0] == runs[1] || strings.Contains(out.String(), "never started") {
			t.Errorf("-r %d: ran on %v, exit %d\n%s", c.retries, runs, code, out.String())
		}
	}
	// Lost, then refused by the last host: it may have run, so it failed
	// rather than never started.
	first := make(chan bool)
	results := pullChunks(context.Background(), 2, 1, 1, 5, func(context.Context, int, chunk) (int, chunkEnd) {
		select {
		case <-first:
			return 125, refused
		default:
			close(first)
			return 255, lost
		}
	})
	var out strings.Builder
	if code := summarize(&out, []hostView{{Name: "a"}, {Name: "b"}}, results, 1); code != 255 || strings.Contains(out.String(), "never started") || !rerunFlags.MatchString(out.String()) {
		t.Fatal(code, out.String())
	}
}

// A host's env file may send stderr elsewhere, hang, or leave a daemon
// behind. The first two never say ready: the wait ends, nothing starts and
// the chunk may go to another host. The third must not hold the chunk open.
func TestChunkEnvFiles(t *testing.T) {
	was := readyWait
	readyWait = 300 * time.Millisecond
	defer func() { readyWait = was }()
	for _, c := range []struct {
		name, env, out string
		how            chunkEnd
	}{
		{"redirects stderr", "exec 2>/dev/null", "", refused},
		{"hangs", "read -r x; read -r y", "", refused},
		{"leaves a daemon", "sleep 20 </dev/null >/dev/null 2>&1 &", "launched\n", refused}, // echo admits nothing
	} {
		dir := t.TempDir()
		env := filepath.Join(dir, "env")
		if err := os.WriteFile(env, []byte(c.env+"\n"), 0600); err != nil {
			t.Fatal(err)
		}
		h := host{Name: "far", Env: env, Ripsaw: "/bin/echo"}
		var mu sync.Mutex
		var out, errs bytes.Buffer
		start := time.Now()
		_, how := runChunk(context.Background(), localShell, h, chunkScript(h, dir, dir, "", []string{"launched"}, false),
			&lineWriter{mu: &mu, w: &out}, &lineWriter{mu: &mu, w: &errs})
		if out.String() != c.out || how != c.how || time.Since(start) > 10*time.Second {
			t.Errorf("%s: %q, end %d after %s", c.name, out.String(), how, time.Since(start))
		}
		if late := strings.Contains(errs.String(), "far was not ready to start within"); late != (c.out == "") {
			t.Errorf("%s: %q", c.name, errs.String())
		}
	}
}
