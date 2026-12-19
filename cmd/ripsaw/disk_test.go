package main

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/shreeve/ripsaw/internal/pool"
	"github.com/shreeve/ripsaw/internal/pressure"
	"github.com/shreeve/ripsaw/internal/storage"
)

// Only the OS counters are scripted. The executable, socket, event loop,
// application commands, attempts, consumer notices and wakeups are real.
type diskFixture struct {
	step   atomic.Uint64
	state  atomic.Int32
	resume chan struct{}
}

func (f *diskFixture) sample(in diskInput) storage.Snapshot {
	n := f.step.Add(1)
	switch f.state.Load() {
	case 1:
		return storage.Snapshot{}
	case 2:
		<-f.resume
	}
	s := storage.Snapshot{Tasks: map[int]storage.Task{}}
	full := n * 110000
	if f.state.Load() == 3 {
		full = (n - 1) * 110000
	}
	s.FullUS = &full
	for pid, t := range in.targets {
		wait := n * 110000
		s.Tasks[pid] = storage.Task{Identity: t.key, Bytes: &storage.Amount{Write: n << 20}, WaitUS: &wait}
	}
	return s
}

func startDiskFixture(t *testing.T, mode string) *diskFixture {
	t.Helper()
	private(t)
	path, err := endpoint()
	if err != nil {
		t.Fatal(err)
	}
	f := &diskFixture{resume: make(chan struct{})}
	done := make(chan error, 1)
	go func() {
		done <- serveWithMeters(path, config{budget: 6, period: 40 * time.Millisecond, disk: mode}, func() pressure.Reading { return pressure.Darwin(1) }, f.sample)
	}()
	t.Cleanup(func() {
		close(f.resume)
		until(t, func(v snapshot) bool { return len(v.Jobs) == 0 })
		check(t, 0, "stop")
		if err := <-done; err != nil {
			t.Error(err)
		}
	})
	start := time.Now()
	for {
		if _, err := os.Stat(path); err == nil {
			break
		}
		if time.Since(start) > 3*time.Second {
			t.Fatal("server did not start")
		}
		time.Sleep(5 * time.Millisecond)
	}
	return f
}

func diskCommand(t *testing.T, args ...string) (*exec.Cmd, *bytes.Buffer) {
	t.Helper()
	cmd := command(append([]string{"run"}, args...)...)
	var output bytes.Buffer
	cmd.Stdout, cmd.Stderr = &output, &output
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if cmd.ProcessState == nil {
			cmd.Process.Kill()
			cmd.Wait()
		}
	})
	return cmd, &output
}

func waitForDisk(t *testing.T) snapshot {
	t.Helper()
	return until(t, func(v snapshot) bool {
		if v.Disk == nil || v.Disk.Waiting != 0 || len(v.Disk.Contributors) == 0 {
			return false
		}
		return v.Disk.Contributors[0].NextMS > 650
	})
}

func TestDiskAdmissionAndRecovery(t *testing.T) {
	for _, tc := range []struct {
		name  string
		state int32
	}{
		{"lower stalls", 3}, {"unavailable", 1}, {"hung reader", 2}, {"trial under pressure", 0}, {"live disable", 4}, {"writer exit", 5},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := startDiskFixture(t, "auto")
			writer, _ := diskCommand(t, "-l", "db:heavy", "--", "sleep", "18")
			waitForDisk(t)
			start := time.Now()
			next, out := diskCommand(t, "-l", "db:heavy", "--", "echo", "admitted")
			v := until(t, func(v snapshot) bool { return len(v.Jobs) == 2 && v.Jobs[1].Held == pool.DiskWait })
			if v.Disk == nil || v.Disk.Waiting != 1 || len(v.Disk.Contributors) != 1 || v.Disk.Contributors[0].Job != v.Jobs[0].ID ||
				v.Disk.Contributors[0].Some == nil || v.Disk.Contributors[0].NextMS <= 0 || v.Disk.Release == "" || v.Jobs[1].DiskWaitMS == nil {
				t.Fatalf("missing attribution %+v %+v", v.Disk, v.Jobs)
			}
			display := check(t, 0, "status")
			for _, part := range []string{"Disk I/O pressure", "job 1 db:heavy", "next trial in", "disk I/O for", "Recovery"} {
				if !strings.Contains(strings.ToLower(display), strings.ToLower(part)) {
					t.Fatalf("missing %q from %s", part, display)
				}
			}
			if tc.state == 0 {
				t.Log(strings.TrimSpace(display))
			}
			if out := check(t, 0, "run", "-l", "db:other", "--", "echo", "ok"); out != "ok\n" {
				t.Fatal(out)
			}
			switch tc.state {
			case 4:
				check(t, 0, "set", "--disk", "off")
			case 5:
				check(t, 0, "cancel", fmt.Sprint(v.Jobs[0].ID))
			default:
				f.state.Store(tc.state)
			}
			// Do not ask the server for status until the command itself finishes.
			if err := next.Wait(); err != nil {
				t.Fatal(err, out.String())
			}
			elapsed := time.Since(start)
			if elapsed > 1900*time.Millisecond || tc.state == 0 && elapsed < 600*time.Millisecond {
				t.Fatalf("release after %s", elapsed)
			}
			if strings.Count(out.String(), "Disk I/O is delaying") != 1 || !strings.Contains(out.String(), "Observed job 1 db:heavy") || !strings.Contains(out.String(), "admitted\n") {
				t.Fatal(out.String())
			}
			if tc.state != 5 {
				if writer.ProcessState != nil {
					t.Fatal("writer exited")
				}
				if tc.state == 2 {
					until(t, func(v snapshot) bool {
						return v.Disk != nil && v.Disk.State == "unavailable" && len(v.Disk.Contributors) == 0
					})
				}
				check(t, 0, "cancel", fmt.Sprint(v.Jobs[0].ID))
			}
			writer.Wait()
			until(t, func(v snapshot) bool {
				return len(v.Tasks) == 0 && v.Balance == 6 && (v.Disk.State == "idle" || v.Disk.State == "off") && len(v.Disk.Contributors) == 0
			})
			t.Logf("release without status requests: %s", elapsed.Round(time.Millisecond))
		})
	}
}

func TestDiskBenchmarkIsolationAndObservation(t *testing.T) {
	for _, solo := range []bool{true, false} {
		mode := "auto"
		if !solo {
			mode = "observe"
		}
		t.Run(mode, func(t *testing.T) {
			f := startDiskFixture(t, mode)
			args := []string{"-l", "db:disk", "-n", "4", "--max", "2"}
			if solo {
				args = append(args, "--solo", "--why", "measure concurrent durability")
			}
			args = append(args, "--", "sh", "-ec", `
case "$RIPSAW_INDEX" in
  1) while [ ! -f "$RIPSAW_HOME/end" ]; do [ -d "$RIPSAW_HOME" ] || exit 1; sleep .02; done ;;
  2) while [ ! -f "$RIPSAW_HOME/next" ]; do [ -d "$RIPSAW_HOME" ] || exit 1; sleep .02; done ;;
  *) touch "$RIPSAW_HOME/ran-$RIPSAW_INDEX" ;;
esac`)
			cmd, out := diskCommand(t, args...)
			v := until(t, func(v snapshot) bool {
				return f.step.Load() >= 4 && len(v.Jobs) == 1 && v.Jobs[0].Running == 2 && v.Disk != nil && len(v.Disk.Contributors) > 0
			})
			if v.Disk.Waiting != 0 || v.Jobs[0].Held != "job limit" || v.Disk.Contributors[0].NextMS != 0 {
				t.Fatalf("unexpected wait %+v", v)
			}
			if !strings.Contains(check(t, 0, "status"), "no starts delayed by disk I/O") {
				t.Fatal("attributed a user cap to the disk")
			}
			mark := func(name string) string { return filepath.Join(os.Getenv("RIPSAW_HOME"), name) }
			if err := os.WriteFile(mark("next"), nil, 0600); err != nil {
				t.Fatal(err)
			}
			start := time.Now()
			for {
				_, a := os.Stat(mark("ran-3"))
				_, b := os.Stat(mark("ran-4"))
				if a == nil && b == nil {
					break
				}
				if time.Since(start) > 800*time.Millisecond {
					t.Fatal("meter changed an intentional measurement")
				}
				time.Sleep(5 * time.Millisecond)
			}
			if err := os.WriteFile(mark("end"), nil, 0600); err != nil {
				t.Fatal(err)
			}
			if err := cmd.Wait(); err != nil || strings.Contains(out.String(), "Disk I/O is delaying") {
				t.Fatal(err, out.String())
			}
		})
	}
}

func TestDiskSettings(t *testing.T) {
	startDiskFixture(t, "observe")
	x := check(t, 2, "set", "--disk", "slow", "--max", "1")
	if !strings.Contains(x, "--disk") {
		t.Error(x)
	}
	until(t, func(v snapshot) bool { return v.Disk.Mode == "observe" && v.Automatic })
	check(t, 0, "set", "--disk", "auto")
	check(t, 0, "set", "--max", "3")
	until(t, func(v snapshot) bool { return v.Disk.Mode == "auto" && v.Limit == 3 })
	check(t, 0, "set", "--disk", "off")
	until(t, func(v snapshot) bool { return v.Disk.Mode == "off" && v.Disk.State == "off" && v.Limit == 3 })
}

// Eight writers split all device traffic. Each is below 20% by itself.
// Neither a new reader nor the CPU budget may be charged for that traffic.
func TestDiskDarwinConcurrentSubmitters(t *testing.T) {
	p := pool.New(12, 0, 100*time.Millisecond)
	s := server{pool: p, cfg: config{disk: "auto"}, procs: map[*pool.Task]*process{}}
	targets := map[int]diskTarget{}
	start := time.Unix(100, 0)
	spec := pool.Spec{Project: "db", Label: "db:load", Count: 1}
	for i := 1; i <= 8; i++ {
		p.Add(spec)
		task := p.Next(start)
		targets[i] = diskTarget{task: task, key: uint64(i)}
		s.procs[task] = &process{pid: i}
	}
	balance := p.Free()
	ingest := func(n uint64) {
		at := start.Add(time.Duration(n) * 500 * time.Millisecond)
		v := storage.Snapshot{At: at, Devices: []storage.Device{{ID: 1, Write: storage.Counter{Operations: 100 * n, Bytes: n << 23, TimeNS: 1100000000 * n}}}, Tasks: map[int]storage.Task{}}
		for pid, h := range targets {
			v.Tasks[pid] = storage.Task{Identity: h.key, Bytes: &storage.Amount{Write: n << 20}}
		}
		s.acceptDisk(diskResult{targets: targets, sample: v}, at)
	}
	for n := uint64(0); n <= 4; n++ {
		ingest(n)
	}
	j := p.Add(spec)
	if p.JobBlocked(j) != "" {
		t.Fatal("one match triggered pacing")
	}
	ingest(5)
	at := start.Add(2500 * time.Millisecond)
	if p.Free() != balance || p.JobBlocked(j) != pool.DiskWait {
		t.Fatal("missed shared traffic or debited CPU")
	}
	v := s.diskView(at, []jobView{s.jobView(j, at)})
	if v.Waiting != 1 || len(v.Contributors) != 8 || v.Contributors[0].LabelBytes != 32<<20 || v.Contributors[0].DeviceBytes != 32<<20 || *v.Contributors[0].AverageMS != 11 {
		t.Fatalf("wrong explanation %+v", v)
	}
	r := p.Add(pool.Spec{Project: "db", Label: "db:read", Count: 1})
	if x := p.Next(at); x == nil || x.Job != r {
		t.Fatal("unrelated command unable to start")
	}
	for _, h := range targets {
		p.Finish(h.task, 0, time.Millisecond)
	}
	if x := p.Next(at); x == nil || x.Job != j {
		t.Fatal("last contributor exit failed to wake the matching label")
	}
}
