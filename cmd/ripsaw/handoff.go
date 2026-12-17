package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net"
	"os"
	"strconv"
	"syscall"
	"time"

	"github.com/shreeve/ripsaw/internal/meter"
)

type handoff struct {
	Release, Digest string
}

// The pool can only re-exec its own installed path. Never use an executable
// supplied by a socket request. No work is held to manufacture an idle gap.
func (s *server) scheduleUpgrade(r request) reply {
	if s.executable == "" || s.executable != r.Path {
		return reply{Code: 1, Error: "the pool uses a different executable"}
	}
	if r.Revision == buildVersion() && r.Release == releaseTag && releaseTag != "" {
		return reply{}
	}
	change, err := newer(releaseTag, r.Release)
	if err != nil || !change || len(r.Digest) != 64 {
		return reply{Code: 1, Error: "invalid pool update"}
	}
	s.upgrade = handoff{r.Release, r.Digest}
	return reply{Pending: len(s.jobs) > 0, Reload: len(s.jobs) == 0}
}

// After close(s.closed), an unposted request is known never to have been
// accepted by the scheduler. Tell its client explicitly, including --detach.
func (s *server) refuseDuringHandoff(c net.Conn, enc *json.Encoder) {
	if s.reloading {
		c.SetWriteDeadline(time.Now().Add(2 * time.Second))
		enc.Encode(reply{Retry: true, Code: 1, Error: "pool updating, request not submitted"})
	}
}

func (cfg config) resumeArgs() []string {
	args := []string{"--max", strconv.Itoa(cfg.limit), "--sample", cfg.period.String(), "--idle", cfg.idle.String(), "--disk", cfg.disk,
		"--cgroup", cfg.groups.Mode, "--cpu-max", strconv.FormatFloat(cfg.groups.CPUMax, 'g', -1, 64), "--memory-high", strconv.FormatInt(cfg.groups.MemoryHigh, 10)}
	if !cfg.autoCPUs {
		args = append(args, "--cpus", strconv.Itoa(cfg.budget))
	}
	if cfg.trace {
		args = append(args, "--trace")
	}
	if !cfg.hostIdle {
		args = append(args, "--host-idle=false")
	}
	return args
}

// The old event loop is empty and every response and detached receipt has
// finished writing. Preserve the listening socket (including its backlog)
// and flock across exec. systemd keeps the same manager PID and delegation.
func (s *server) replaceProcess(socket, lock *os.File) error {
	digest, err := binaryHash(s.executable)
	if err != nil {
		return err
	}
	if digest != s.upgrade.Digest {
		return errors.New("installed binary changed before idle handoff")
	}
	args := []string{s.executable, "_resume"}
	for _, file := range []*os.File{socket, lock} {
		fd := file.Fd()
		if _, _, errno := syscall.Syscall(syscall.SYS_FCNTL, fd, syscall.F_SETFD, 0); errno != 0 {
			return errno
		}
		args = append(args, strconv.Itoa(int(fd)))
	}
	args = append(args, strconv.Itoa(s.pool.JobSequence()), strconv.FormatUint(s.starts, 10))
	return syscall.Exec(s.executable, append(args, s.cfg.resumeArgs()...), os.Environ())
}

func resumePool(args []string) error {
	if len(args) < 4 {
		return errors.New("missing inherited pool descriptors")
	}
	a, e1 := strconv.Atoi(args[0])
	b, e2 := strconv.Atoi(args[1])
	if e1 != nil || e2 != nil || a < 3 || b < 3 || a == b {
		return errors.New("invalid inherited descriptors")
	}
	syscall.CloseOnExec(a)
	syscall.CloseOnExec(b)
	f := os.NewFile(uintptr(a), "listener")
	lock := os.NewFile(uintptr(b), "lock")
	path, err := poolEndpoint(false)
	if err != nil {
		return err
	}
	info, err := lock.Stat()
	if err != nil {
		return err
	}
	original, err := os.Lstat(path + ".lock")
	if err != nil || !original.Mode().IsRegular() || !os.SameFile(info, original) {
		return errors.New("pool lock changed")
	}
	if err = syscall.Flock(b, syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return err
	}
	raw, err := net.FileListener(f)
	f.Close()
	if err != nil {
		return err
	}
	l, ok := raw.(*net.UnixListener)
	if !ok || l.Addr().String() != path {
		return errors.New("unexpected inherited listener")
	}
	l.SetUnlinkOnClose(true)
	var jsonOutput bool
	cfg, code := settings(flag.NewFlagSet("serve", flag.ContinueOnError), args[4:], &request{Op: "serve"}, &jsonOutput)
	cfg.priorJobs, e1 = strconv.Atoi(args[2])
	cfg.priorStarts, e2 = strconv.ParseUint(args[3], 10, 64)
	if code >= 0 || e1 != nil || e2 != nil || cfg.priorJobs < 0 {
		l.Close()
		return fmt.Errorf("cannot recover server configuration")
	}
	return serveListener(l, lock, cfg, meter.ReadPressure, diskSample)
}
