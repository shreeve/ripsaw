package main

import (
	"encoding/json"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/shreeve/ripsaw/internal/cgroup"
	"github.com/shreeve/ripsaw/internal/pool"
)

func TestRefreshCapacityWhileQueued(t *testing.T) {
	cfg := defaults()
	cfg.budget = 4
	s := server{cfg: cfg, pool: pool.New(4, 0, cfg.period)}
	p := s.pool
	p.Add(pool.Spec{Project: "a", Count: 1})
	p.Add(pool.Spec{Project: "b", Count: 1})
	now := time.Now()
	live := p.Next(now)
	s.applyCapacity(cgroup.Capacity{Automatic: 1})
	if p.Free() != 0 || p.MaxLive != 5 || p.Next(now) != nil {
		t.Fatal("smaller capacity did not stop new work")
	}
	s.applyCapacity(cgroup.Capacity{Automatic: 4, Incomplete: true})
	if p.Next(now) != nil || !s.capacity.Incomplete {
		t.Fatal("incomplete quota scan released work")
	}
	s.applyCapacity(cgroup.Capacity{Automatic: 2})
	if p.MaxLive != 10 || p.Next(now) == nil || len(p.Live) != 2 {
		t.Fatal("larger capacity did not release the waiting project")
	}
	if _, ok := p.Live[live]; !ok {
		t.Fatal("lost original task")
	}
	one := 1
	next, err := cfg.apply(changes{CPUs: &one}, 0)
	if err != nil {
		t.Fatal(err)
	}
	s.cfg = next
	p.Configure(1, 0, next.period)
	s.applyCapacity(cgroup.Capacity{Automatic: 4})
	if p.Budget != 1 || p.Free() != -1 || s.capacity.Automatic != 4 {
		t.Fatal("manual budget was overwritten")
	}
}

func readSettings(t *testing.T, args ...string) map[string]any {
	t.Helper()
	out := check(t, 0, append(args, "--json")...)
	var v map[string]any
	if err := json.Unmarshal([]byte(out), &v); err != nil {
		t.Fatal(err, out)
	}
	return v
}

func TestLiveChanges(t *testing.T) {
	srv := startPool(t, 1)
	first := readSettings(t, "status")
	if first["pid"] != float64(srv.Process.Pid) {
		t.Fatalf("wrong pool %v", first)
	}
	check(t, 0, "set", "--max", "1")
	batch := command("run", "-n", "3", "--", "sleep", "20")
	if err := batch.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if batch.ProcessState == nil {
			batch.Process.Kill()
			batch.Wait()
		}
	}()
	v := until(t, func(v snapshot) bool {
		return len(v.Tasks) == 1 && v.Balance == 1 && v.Limit == 1 && v.Jobs[0].Held == "live limit"
	})
	root := v.Tasks[0].PID
	changed := readSettings(t, "set", "--max", "2", "--sample", "80ms", "--idle", "5m")
	if changed["pid"] != first["pid"] || changed["sample_ms"] != float64(80) || changed["idle"] != "5m" {
		t.Fatal(changed)
	}
	until(t, func(v snapshot) bool { return len(v.Tasks) == 2 && v.Limit == 2 })
	check(t, 2, "set", "--max", "4", "--sample", "1ms")
	until(t, func(v snapshot) bool { return len(v.Tasks) == 2 && v.Limit == 2 && v.Interval == 80 })
	check(t, 0, "set", "--max", "1")
	v = until(t, func(v snapshot) bool { return len(v.Tasks) == 2 && v.Limit == 1 && v.Jobs[0].Waiting == 1 })
	if v.Tasks[0].PID != root && v.Tasks[1].PID != root {
		t.Fatal("restarted a live command")
	}
	auto := readSettings(t, "set", "--max", "0")
	if auto["automatic"] != true || auto["max_live"] != float64(5) || auto["sample_ms"] != float64(80) {
		t.Fatal(auto)
	}
	until(t, func(v snapshot) bool { return len(v.Tasks) == 3 })
	check(t, 0, "cancel", strconv.Itoa(v.Jobs[0].ID))
	if err := batch.Wait(); err == nil || batch.ProcessState.ExitCode() != 130 {
		t.Fatal(err)
	}
}

func TestSetStartsAndReuses(t *testing.T) {
	private(t)
	t.Cleanup(func() { command("stop").Run() })
	check(t, 2, "set", "--cpus", "0")
	check(t, 2, "set")
	check(t, 1, "status")
	a := readSettings(t, "set", "--cpus", "1", "--max", "3")
	b := readSettings(t, "status")
	if a["pid"] == nil || a["pid"] != b["pid"] || b["budget"] != float64(1) || b["max_live"] != float64(3) {
		t.Fatal(a, b)
	}
	if out := check(t, 0); !strings.Contains(out, "CPU balance 1 of 1") {
		t.Fatal(out)
	}
	if c := readSettings(t, "status"); c["pid"] != a["pid"] {
		t.Fatal("bare command launched another pool")
	}
}

func TestRestoreAutomaticBudget(t *testing.T) {
	startPool(t, 1)
	before := until(t, func(v snapshot) bool { return !v.BudgetAuto })
	check(t, 0, "set", "--cpus", "auto", "--max", "7")
	after := until(t, func(v snapshot) bool { return v.BudgetAuto })
	if after.PID != before.PID || after.Budget != after.Capacity.Automatic || after.Limit != 7 {
		t.Fatal(after)
	}
	check(t, 2, "set", "--cpus", "0")
	check(t, 2, "set", "--cpus", "auto", "--sample", "1ms")
	check(t, 0, "set", "--cpus", "1")
	until(t, func(v snapshot) bool { return !v.BudgetAuto && v.Budget == 1 && v.Limit == 7 })
}

func TestConcurrentSettings(t *testing.T) {
	startPool(t, 1)
	max := command("set", "--max", "7")
	sample := command("set", "--sample", "120ms")
	if err := max.Start(); err != nil {
		t.Fatal(err)
	}
	if err := sample.Run(); err != nil {
		t.Error(err)
	}
	if err := max.Wait(); err != nil {
		t.Fatal(err)
	}
	v := readSettings(t, "status")
	if v["max_live"] != float64(7) || v["automatic"] != false || v["sample_ms"] != float64(120) || v["budget"] != float64(1) {
		t.Fatal("lost independent setting", v)
	}
}
