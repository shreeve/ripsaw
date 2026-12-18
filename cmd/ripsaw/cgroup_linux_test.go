//go:build delegated

package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// The CI unit grants a non-root account its own delegated cgroup v2
// subtree with an ancestor quota. These checks require a real kernel.
func TestDelegatedPool(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Fatal("run this test as a delegated user")
	}
	dir := private(t)
	t.Setenv("RIPSAW_TEST_HANDOFF", "1")
	t.Chdir(dir)
	srv := command("serve", "--cgroup=required", "--cpu-max=0.5", "--memory-high=67108864", "--sample=40ms", "--host-idle=false")
	srv.Stderr = os.Stderr
	if err := srv.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if srv.ProcessState == nil {
			srv.Process.Signal(os.Interrupt)
			srv.Wait()
		}
	}()
	initial := until(t, func(v snapshot) bool { return v.PID == srv.Process.Pid })
	if initial.Accounting != "cgroup-v2" || initial.Budget != 1 || initial.Capacity.Quota != .5 || initial.Resources == nil ||
		initial.Resources.MemoryHigh == nil || *initial.Resources.MemoryHigh != 67108864 {
		t.Fatalf("unexpected delegated limits %+v", initial)
	}
	if len(initial.Ancestors) == 0 || initial.Ancestors[0].Quota != 1.5 {
		t.Fatal("missing ancestor quota", initial.Ancestors)
	}

	// The cap applies to each new attempt, never to an entire project.
	check(t, 0, "run", "--memory-max", "32M", "-r", "1", "--", "sh", "-ec", `
		here=/sys/fs/cgroup$(cut -c4- /proc/self/cgroup)
		test "$(cat "$here/memory.max")" = 33554432
		test "$(cat "$here/memory.oom.group")" = 1
		test "$(cat "$here/../memory.max")" = max
		echo "$here" >> capped
		test "$RIPSAW_TRY" = 2
	`)
	if rows, err := os.ReadFile("capped"); err != nil || strings.Count(string(rows), "\n") != 2 {
		t.Fatalf("limit missing on retry: %q %v", rows, err)
	}

	job := command("run", "-l", "../untrusted:job", "--weight", "321", "--", "sh", "-c", `
        cat /proc/self/cgroup > membership
        setsid sh -c 'echo $$ > child; while :; do :; done' &
        sleep 20`)
	if err := job.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if job.ProcessState == nil {
			job.Process.Kill()
			job.Wait()
		}
	}()
	v := until(t, func(v snapshot) bool {
		return len(v.Tasks) == 1 && v.Tasks[0].CPU > .1 && v.Resources != nil && v.Resources.Throttle != nil && v.Resources.Throttle.Throttled > 0
	})
	if v.Tasks[0].Resources == nil || v.Tasks[0].Resources.MemoryBytes == nil || v.Tasks[0].Resources.UsageUS == nil || *v.Tasks[0].Resources.UsageUS == 0 {
		t.Fatal("missing task counters")
	}
	read := func(name string) string {
		t.Helper()
		data, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(string(data))
	}
	path := strings.TrimPrefix(read("membership"), "0::")
	attempt := filepath.Join("/sys/fs/cgroup", path)
	project := filepath.Dir(attempt)
	work := filepath.Dir(project)
	if !strings.HasPrefix(filepath.Base(work), "ripsaw-work-") || strings.Contains(path, "untrusted") || read(filepath.Join(project, "cpu.weight")) != "321" {
		t.Fatal("bad placement", path)
	}
	child := read("child")
	if read("/proc/"+child+"/cgroup") != "0::"+path || strings.Fields(read("/proc/" + child + "/stat"))[5] != child {
		t.Fatal("new session escaped")
	}
	probe := command("run", "-l", "probe:next", "--", "true")
	if err := probe.Start(); err != nil {
		t.Fatal(err)
	}
	until(t, func(v snapshot) bool { return len(v.Jobs) == 2 && v.Jobs[1].Held == "cpu" })
	check(t, 0, "cancel", strconv.Itoa(v.Jobs[0].ID))
	if err := job.Wait(); err == nil || job.ProcessState.ExitCode() != 130 {
		t.Fatal("cancellation", err)
	}
	if err := probe.Wait(); err != nil {
		t.Fatal("queued task after cancellation", err)
	}
	if b, err := os.ReadFile("/proc/" + child + "/stat"); err == nil && strings.Fields(string(b))[2] != "Z" {
		t.Fatal("escaped session still running")
	}
	if _, err := os.Stat(attempt); !os.IsNotExist(err) {
		t.Fatal("leaked attempt", err)
	}
	// A worker may create its own nested cgroups. Even an empty child
	// prevents rmdir of its parent after cgroup.kill has done its job.
	check(t, 0, "run", "--", "sh", "-ec", `
		here=/sys/fs/cgroup$(cut -c4- /proc/self/cgroup)
		mkdir "$here/nested"
		mkdir "$here/nested/deeper"
		echo $$ > "$here/nested/deeper/cgroup.procs"
		setsid sleep 30 &
		sleep .05
	`)
	check(t, 0, "run", "-r", "1", "--", "sh", "-c", `cat /proc/self/cgroup >> tries; test "$RIPSAW_TRY" = 2`)
	if rows := strings.Split(read("tries"), "\n"); len(rows) != 2 || rows[0] == rows[1] {
		t.Fatal("retry reused group", rows)
	}
	check(t, 124, "run", "-t", "100ms", "--", "sh", "-c", "trap '' TERM; exec sleep 30")
	until(t, func(v snapshot) bool { return len(v.Tasks) == 0 && v.Balance == 1 })

	// A busy delegated pool hands over at once. The running attempt stays
	// in its group, the new image adopts the same work tree, and the
	// queued inputs start there. The leftover child of a timed-out attempt
	// must be killed by the new image.
	busy := command("run", "-l", "hand:over", "-n", "3", "--max", "1", "-t", "1500ms", "--", "sh", "-c", `
		cat /proc/self/cgroup >> handed
		if [ "$RIPSAW_INDEX" = 1 ]; then setsid sleep 30 & echo $! > orphan; exec sleep 30; fi
		sleep .2`)
	if err := busy.Start(); err != nil {
		t.Fatal(err)
	}
	before := until(t, func(v snapshot) bool { return len(v.Tasks) == 1 && len(v.Jobs) == 1 && v.Jobs[0].Waiting == 2 })
	if !requestUpgrade(t).Reload {
		t.Fatal("delegated handover refused")
	}
	upgraded := until(t, func(v snapshot) bool { return v.PoolRelease == "v0.0.1" })
	if upgraded.PID != initial.PID || upgraded.Accounting != "cgroup-v2" || upgraded.Capacity.Quota != .5 || upgraded.Resources == nil || upgraded.Resources.MemoryHigh == nil || *upgraded.Resources.MemoryHigh != 67108864 {
		t.Fatalf("lost delegated settings after update: %+v", upgraded)
	}
	if len(upgraded.Tasks) != 1 || upgraded.Tasks[0].PID != before.Tasks[0].PID || upgraded.Tasks[0].Resources == nil {
		t.Fatalf("running attempt not adopted: %+v", upgraded.Tasks)
	}
	if err := busy.Wait(); err == nil || busy.ProcessState.ExitCode() != 1 {
		t.Fatal("want the timed-out input to fail the batch", err)
	}
	rows := strings.Split(read("handed"), "\n")
	if len(rows) != 3 || filepath.Dir(filepath.Dir(strings.TrimPrefix(rows[2], "0::"))) != strings.TrimPrefix(filepath.Dir(filepath.Dir(path)), "/sys/fs/cgroup") {
		t.Fatal("queued inputs left the adopted work tree", rows, path)
	}
	if b, err := os.ReadFile("/proc/" + read("orphan") + "/stat"); err == nil && strings.Fields(string(b))[2] != "Z" {
		t.Fatal("adopted attempt's child survived its timeout")
	}
	until(t, func(v snapshot) bool { return len(v.Tasks) == 0 && len(v.Jobs) == 0 && v.Balance == 1 })

	// A task past its own limit fails as its own. tail holds one endless
	// line; with swap the kernel would page it out rather than kill it.
	eat := func(n int64) string {
		return fmt.Sprintf(`{ echo 0 > /sys/fs/cgroup$(cut -c4- /proc/self/cgroup)/memory.swap.max; } 2>/dev/null
			head -c %d /dev/zero | tail > /dev/null`, n)
	}
	if msg := check(t, 137, "run", "--memory-max", "32M", "--", "sh", "-c", eat(128<<20)); !strings.Contains(msg, "ripsaw: memory limit") {
		t.Fatal("own limit:", msg)
	}
	check(t, 0, "run", "--memory-max", "32M", "--", "true")
	check(t, 0, "stop")
	if err := srv.Wait(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(work); !os.IsNotExist(err) {
		t.Fatal("leaked work group", err)
	}

	// A task the pool's limit takes is told apart from its own limit, and
	// holds new work. This needs a pool unit with a MemoryMax of at most
	// 1 GiB and OOMPolicy=continue, as the CI unit has, and a pool without
	// --memory-high, which would throttle the task instead.
	raw, _ := os.ReadFile(filepath.Join(filepath.Dir(work), "memory.max"))
	if limit, err := strconv.ParseInt(strings.TrimSpace(string(raw)), 10, 64); err == nil && limit <= 1<<30 {
		srv = command("serve", "--cgroup=required", "--sample=40ms", "--host-idle=false")
		srv.Stderr = os.Stderr
		if err := srv.Start(); err != nil {
			t.Fatal(err)
		}
		until(t, func(v snapshot) bool { return v.PID == srv.Process.Pid })
		if msg := check(t, 137, "run", "--memory-max", "2G", "--", "sh", "-c", eat(limit+64<<20)); !strings.Contains(msg, "ripsaw: pool out of memory") {
			t.Fatal("pool limit:", msg)
		}
		if v := until(t, func(v snapshot) bool { return v.Memory.OOMScope != "" }); v.Memory.OOMScope != "pool" || !v.Pressure {
			t.Fatal("pool guard:", v.Memory)
		}
		check(t, 0, "stop")
		if err := srv.Wait(); err != nil {
			t.Fatal(err)
		}
	} else {
		t.Log("no pool memory limit; skipped the pool kill")
	}
	// With explicit opt-out the same service works using process sessions.
	fallback := command("serve", "--cgroup=off", "--idle", "1m")
	if err := fallback.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if fallback.ProcessState == nil {
			fallback.Process.Signal(os.Interrupt)
			fallback.Wait()
		}
	}()
	v = until(t, func(v snapshot) bool { return v.PID == fallback.Process.Pid })
	if v.Accounting != "session" || v.Fallback == "" || v.Capacity.Quota != 1.5 {
		t.Fatal(v)
	}
	check(t, 0, "run", "--", "true")
	check(t, 0, "stop")
	if err := fallback.Wait(); err != nil {
		t.Fatal(err)
	}
}
