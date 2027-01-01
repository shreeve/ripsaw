package main

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/shreeve/ripsaw/internal/pool"
)

// restartPool stops the test pool and starts another in the same
// RIPSAW_HOME, as an idle exit or a reboot followed by a new run would.
func restartPool(t *testing.T, srv *exec.Cmd, n int) *exec.Cmd {
	t.Helper()
	srv.Process.Signal(os.Interrupt)
	if err := srv.Wait(); err != nil {
		t.Fatal(err)
	}
	next := command("serve", "--sample", "50ms", "--host-idle=false", "--cpus", strconv.Itoa(n))
	next.Stderr = os.Stderr
	if err := next.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if next.ProcessState == nil {
			next.Process.Signal(os.Interrupt)
			next.Wait()
		}
	})
	until(t, func(v snapshot) bool { return v.Budget == n })
	return next
}

// Emdb submitted --weight 60 against Rig's 1 and nobody could change it
// while its jobs were outstanding. A submitted weight is now clamped to
// --max-weight, and set --project changes a project's weight at once.
func TestProjectWeightSettings(t *testing.T) {
	srv := startPool(t, 1)
	job := background(t, new(bytes.Buffer), new(bytes.Buffer), "run", "-l", "emdb:x", "--weight", "60", "--", "sleep", "20")
	until(t, func(v snapshot) bool {
		return len(v.Jobs) == 1 && v.Jobs[0].Weight == 4 && v.Jobs[0].RequestedWeight == 60 && v.MaxWeight == 4
	})
	if out := check(t, 0, "status"); !strings.Contains(out, "emdb 4 (asked 60, --max-weight 4)") {
		t.Fatal(out)
	}
	check(t, 0, "set", "--project", "emdb", "--weight", "2")
	until(t, func(v snapshot) bool { return v.Jobs[0].Weight == 2 && v.ProjectWeights["emdb"] == 2 })
	if out := check(t, 0, "status"); !strings.Contains(out, "emdb 2 (set)") {
		t.Fatal(out)
	}
	check(t, 0, "set", "--max-weight", "8")
	check(t, 0, "set", "--project", "emdb", "--weight", "none")
	until(t, func(v snapshot) bool { return v.Jobs[0].Weight == 8 && len(v.ProjectWeights) == 0 && v.MaxWeight == 8 })
	if out := check(t, 0, "set", "--project", "rig", "--weight", "3"); !strings.Contains(out, "no outstanding run") {
		t.Fatal(out)
	}
	for _, args := range [][]string{
		{"set", "--project", "emdb"},
		{"set", "--weight", "3"},
		{"set", "--project", "emdb", "--weight", "0"},
		{"set", "--project", "emdb", "--weight", "3", "--cpus", "1"},
		{"set", "--max-weight", "0"},
		{"set", "--solo-gap", "95"},
	} {
		check(t, 2, args...)
	}
	check(t, 0, "cancel", "1")
	job.Wait()
	restartPool(t, srv, 1)
	until(t, func(v snapshot) bool { return v.MaxWeight == 8 && v.ProjectWeights["rig"] == 3 })
}

// Five tasks of a label teach the pool what its tasks use: the declared
// 1G gives way to the learned need, also after a restart. A pinned need
// stays. History records each job's peaks.
func TestLearnedMemoryNeed(t *testing.T) {
	srv := startPool(t, 2)
	for range 5 {
		check(t, 0, "run", "-l", "mem:small", "--memory-need", "1G", "--", "true")
	}
	records := jobsOn(t, 5)
	if records[0].MemoryPeak == 0 || records[0].MemoryP90 != records[0].MemoryPeak {
		t.Fatalf("%+v", records[0])
	}
	learned := func(v snapshot) bool {
		return len(v.Jobs) == 2 && v.Jobs[0].MemoryNeed == 64<<20 && v.Jobs[0].MemoryNeedSource == "learned" &&
			v.Jobs[0].MemorySamples >= 5 && v.Jobs[0].MemoryP90 > 0 &&
			v.Jobs[1].MemoryNeed == 1<<30 && v.Jobs[1].MemoryNeedSource == "pinned"
	}
	start := func() {
		background(t, new(bytes.Buffer), new(bytes.Buffer), "run", "-l", "mem:small", "--memory-need", "1G", "--", "sleep", "20")
		until(t, func(v snapshot) bool { return len(v.Jobs) == 1 })
		background(t, new(bytes.Buffer), new(bytes.Buffer), "run", "-l", "mem:small", "--memory-need", "1G!", "--", "sleep", "20")
	}
	start()
	until(t, learned)
	if out := check(t, 0, "status"); !strings.Contains(out, "mem:small 64 MB (learned p90 ") || !strings.Contains(out, "from 5 tasks") {
		t.Fatal(out)
	}
	srv = restartPool(t, srv, 2)
	start()
	until(t, learned)
	check(t, 2, "run", "--memory-need", "1G!!", "--", "true")
	check(t, 2, "run", "--memory-need", "!", "--", "true")
}

// Five clean tasks teach a job its CPUs, also after a restart: status and
// JSON show the learned figure.
func TestLearnedCPU(t *testing.T) {
	srv := startPool(t, 2)
	for range 5 {
		check(t, 0, "run", "-l", "cpu:busy", "--", "sh", "-c", "i=0; while [ $i -lt 150000 ]; do i=$((i+1)); done")
	}
	learned := func(v snapshot) bool { return len(v.Jobs) == 1 && v.Jobs[0].CPULearned > 0.3 }
	start := func() {
		background(t, new(bytes.Buffer), new(bytes.Buffer), "run", "-l", "cpu:busy", "--", "sleep", "20")
	}
	start()
	v := until(t, learned)
	check(t, 0, "cancel", strconv.Itoa(v.Jobs[0].ID))
	until(t, func(v snapshot) bool { return len(v.Jobs) == 0 })
	srv = restartPool(t, srv, 2)
	start()
	until(t, learned)
}

// runsByJob indexes a status's runs by job name; the last run of a name wins.
func runsByJob(v snapshot) map[string]jobView {
	m := map[string]jobView{}
	for _, j := range v.Jobs {
		m[j.Label] = j
	}
	return m
}

// Back-to-back solos with a batch waiting: after the first solo releases
// the pool, the batch runs as usual for the interlude, and status says why
// the next solo waits. set --solo-gap 0 ends the interlude.
func TestSoloInterlude(t *testing.T) {
	startPool(t, 2)
	dir := os.Getenv("RIPSAW_HOME")
	var notices bytes.Buffer
	first := background(t, new(bytes.Buffer), new(bytes.Buffer), "run", "--solo", "-l", "t:first", "--", "sleep", "0.3")
	until(t, func(v snapshot) bool { return len(v.Tasks) == 1 })
	next := background(t, new(bytes.Buffer), &notices, "run", "--solo", "-l", "t:next", "--", "touch", dir+"/next")
	// Submit the batch only once the pool has the next solo, so the solo
	// is run 2 as the status line below expects.
	until(t, func(v snapshot) bool { return runsByJob(v)["t:next"].ID != 0 })
	batch := background(t, new(bytes.Buffer), new(bytes.Buffer), "run", "-n", "400", "-l", "rig:unit", "--", "sleep", "0.05")
	if err := first.Wait(); err != nil {
		t.Fatal(err)
	}
	v := until(t, func(v snapshot) bool {
		return v.Solo != nil && v.Solo.State == "waiting" && v.Solo.InterludeMS > 20_000 && v.Solo.InterludeMS <= 30_000 &&
			len(v.Jobs) == 2 && runsByJob(v)["rig:unit"].Done >= 3
	})
	if held := runsByJob(v)["t:next"].Held; held != "interlude" {
		t.Fatal(held)
	}
	out := check(t, 0, "status")
	if !strings.Contains(out, "SOLO job 2 (t:next) waits for the interlude (") || !strings.Contains(out, "left) so other work can run") {
		t.Fatal(out)
	}
	check(t, 0, "set", "--solo-gap", "0")
	if err := next.Wait(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(dir + "/next"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(notices.String(), "waits for the interlude") {
		t.Fatal(notices.String())
	}
	batch.Process.Kill()
	batch.Wait()
}

// v0.5.0 review: one invalid value discarded the whole state file, and the
// pool then overwrote it with defaults: every standing weight and learned
// peak was lost, with one line on stderr as the only trace. The valid
// values now apply and the file is set aside as state.json.bad.
func TestStandingFileKeepsValidValues(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, standingFile)
	bad := `{"max_weight":6,"solo_gap_pct":40,"project_weights":{"emdb":2,"rig":0},"label_limits":{"a:b":3,"a:c":-1,"nocolon":5},` +
		`"memory":[{"label":"a:b","peaks":[104857600,104857600,104857600,104857600,104857600],"caps":[0,0,0,0,0]},` +
		`{"label":"a:c","peaks":[1],"caps":[0,0]}]}`
	if err := os.WriteFile(path, []byte(bad), 0600); err != nil {
		t.Fatal(err)
	}
	p := pool.New(4, 0, 100*time.Millisecond)
	text := loadStanding(p, path)
	if strings.Count(text, "\n") != 0 || !strings.Contains(text, `invalid weight 0 for project "rig"`) ||
		!strings.Contains(text, `"a:c"`) || !strings.Contains(text, "state.json.bad") {
		t.Fatal(text)
	}
	if p.MaxWeight() != 6 || p.SoloGap() != 40 || p.ProjectWeights()["emdb"] != 2 || len(p.ProjectWeights()) != 1 {
		t.Fatal("lost valid settings:", p.MaxWeight(), p.SoloGap(), p.ProjectWeights())
	}
	if l := p.StandingLimits(); len(l) != 1 || l["a:b"] != 3 || !strings.Contains(text, `invalid limit -1 for job "a:c"`) || !strings.Contains(text, `invalid job name "nocolon"`) {
		t.Fatal("lost a valid limit or kept a bad one:", l, text)
	}
	if _, n := p.Learned("a:b"); n != 5 {
		t.Fatal("lost valid peaks:", n)
	}
	if kept, err := os.ReadFile(path + ".bad"); err != nil || string(kept) != bad {
		t.Fatal("the bad file was not set aside:", err)
	}
	if _, err := os.Stat(path); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(err)
	}

	// A value of the wrong type loses only that value; broken JSON is set
	// aside too, and the defaults apply.
	os.WriteFile(path, []byte(`{"max_weight":"six","solo_gap_pct":40}`), 0600)
	p = pool.New(4, 0, 100*time.Millisecond)
	if text := loadStanding(p, path); text == "" || p.SoloGap() != 40 || p.MaxWeight() != pool.DefaultMaxWeight {
		t.Fatal(text, p.SoloGap(), p.MaxWeight())
	}
	os.WriteFile(path, []byte(`{"max_weight":6,`), 0600)
	p = pool.New(4, 0, 100*time.Millisecond)
	if text := loadStanding(p, path); text == "" || p.MaxWeight() != pool.DefaultMaxWeight {
		t.Fatal(text)
	}
	if text := loadStanding(p, path); text != "" {
		t.Fatal("a missing file is the defaults, not an error:", text)
	}
}

// A limit from set --job is kept in state.json like the other standing
// settings. A reboot dropped it, so burst's rig:views 72 would have been
// gone without a word.
func TestJobLimitKept(t *testing.T) {
	srv := startPool(t, 2)
	kept := func(want string, two bool) {
		t.Helper()
		var data []byte
		for end := time.Now().Add(5 * time.Second); ; time.Sleep(20 * time.Millisecond) {
			data, _ = os.ReadFile(filepath.Join(os.Getenv("RIPSAW_HOME"), standingFile))
			if strings.Contains(string(data), want) && strings.Contains(string(data), "app:two") == two {
				return
			}
			if time.Now().After(end) {
				t.Fatalf("state.json has no %s: %s", want, data)
			}
		}
	}
	// Each change is written after set returns. Without the wait in the middle,
	// the file from the first change passes for the last one.
	check(t, 0, "set", "--job", "app:one", "--max-job", "1")
	check(t, 0, "set", "--job", "app:two", "--max-job", "7")
	kept(`"app:one":1`, true)
	check(t, 0, "set", "--job", "app:two", "--max-job", "none")
	kept(`"label_limits":{"app:one":1}`, false)
	// Killed, as by a crash or a power cut: nothing is saved at exit.
	srv.Process.Kill()
	srv.Wait()
	next := command("serve", "--sample", "50ms", "--host-idle=false", "--cpus", "2")
	if err := next.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { next.Process.Signal(os.Interrupt); next.Wait() })
	if v := until(t, func(v snapshot) bool { return v.Budget == 2 }); len(v.LabelLimits) != 1 || v.LabelLimits["app:one"] != 1 {
		t.Fatal("a restarted pool lost set --job:", v.LabelLimits)
	}
	// It holds, and none still lifts it.
	job := background(t, new(bytes.Buffer), new(bytes.Buffer), "run", "-l", "app:one", "-n", "2", "--", "sleep", "20")
	until(t, func(v snapshot) bool {
		return len(v.Jobs) == 1 && v.Jobs[0].Running == 1 && v.Jobs[0].Held == "label limit"
	})
	check(t, 0, "set", "--job", "app:one", "--max-job", "none")
	until(t, func(v snapshot) bool { return v.Jobs[0].Running == 2 && len(v.LabelLimits) == 0 })
	check(t, 0, "cancel", "1")
	job.Wait()
}

// A damaged value costs only itself, also if the pool then crashes: the
// valid settings are written back as soon as the bad file is set aside.
func TestDamagedStandingFileRewritten(t *testing.T) {
	path := filepath.Join(private(t), standingFile)
	if err := os.WriteFile(path, []byte(`{"max_weight":-3,"label_limits":{"app:one":2}}`), 0600); err != nil {
		t.Fatal(err)
	}
	srv := command("serve", "--sample", "50ms", "--host-idle=false", "--cpus", "1")
	if err := srv.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { srv.Process.Kill(); srv.Wait() }()
	for end := time.Now().Add(5 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if data, _ := os.ReadFile(path); strings.Contains(string(data), `"label_limits":{"app:one":2}`) && !strings.Contains(string(data), "-3") {
			return
		} else if time.Now().After(end) {
			t.Fatalf("not written back: %s", data)
		}
	}
}

// The file is replaced whole, through a synced temporary file.
func TestStandingFileWrite(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, standingFile)
	p := pool.New(4, 0, 100*time.Millisecond)
	p.SetMaxWeight(7)
	for range 2 {
		if err := writeStanding(path, stateFile{Standing: p.Standing()}); err != nil {
			t.Fatal(err)
		}
	}
	q := pool.New(4, 0, 100*time.Millisecond)
	if text := loadStanding(q, path); text != "" || q.MaxWeight() != 7 {
		t.Fatal(text, q.MaxWeight())
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 1 {
		t.Fatal("left files behind:", entries)
	}
}

// set --idle is kept in state.json like the other standing settings, and
// a pool a client starts later exits after it. After the 12-21 reboot
// pop's idle exit was back to 1m, and the app said Ripsaw wasn't running.
func TestIdleKept(t *testing.T) {
	dir := private(t)
	t.Cleanup(func() { command("stop").Run() })
	check(t, 0, "run", "--", "true") // a pool started on demand, idle 1m
	if v := readSettings(t, "status"); v["idle"] != "1m" {
		t.Fatal(v)
	}
	stop := func() {
		t.Helper()
		pid := int(readSettings(t, "status")["pid"].(float64))
		check(t, 0, "stop")
		for end := time.Now().Add(5 * time.Second); syscall.Kill(pid, 0) == nil; time.Sleep(10 * time.Millisecond) {
			if time.Now().After(end) {
				t.Fatal("the pool did not exit")
			}
		}
	}
	check(t, 0, "set", "--idle", "45m")
	data, err := os.ReadFile(filepath.Join(dir, standingFile))
	for stop := time.Now().Add(5 * time.Second); (err != nil || !strings.Contains(string(data), `"idle_ms":2700000`)) && time.Now().Before(stop); {
		time.Sleep(20 * time.Millisecond)
		data, err = os.ReadFile(filepath.Join(dir, standingFile))
	}
	if !strings.Contains(string(data), `"idle_ms":2700000`) {
		t.Fatalf("state.json: %s %v", data, err)
	}
	stop()
	check(t, 0, "run", "--", "true") // the next pool started on demand
	if v := readSettings(t, "status"); v["idle"] != "45m" {
		t.Fatal("a restarted pool lost set --idle:", v["idle"])
	}
	// Other standing settings leave it in the file.
	check(t, 0, "set", "--solo-gap", "30")
	stop()
	if d := savedIdle(filepath.Join(dir, standingFile)); d == nil || *d != 45*time.Minute {
		t.Fatal(d)
	}
	// An explicit serve --idle wins over the saved one.
	srv := command("serve", "--idle", "0", "--sample", "50ms")
	if err := srv.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { srv.Process.Signal(os.Interrupt); srv.Wait() })
	if v := until(t, func(v snapshot) bool { return true }); v.Idle != "0s" {
		t.Fatal(v.Idle)
	}
}
