package main

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/shreeve/ripsaw/internal/pool"
)

// Consult the user's policy only on a cold start. Private pools must be
// independent of a machine's shared service, including in integration tests.
func systemdAutostart() (bool, error) {
	if runtime.GOOS != "linux" || os.Getenv("RIPSAW_HOME") != "" {
		return false, nil
	}
	dir, err := os.UserConfigDir()
	if err != nil {
		return false, err
	}
	path := filepath.Join(dir, "ripsaw", "autostart")
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !info.Mode().IsRegular() || info.Size() > 64 {
		return false, fmt.Errorf("%s must be a small text file containing systemd", path)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return false, err
	}
	if strings.TrimSpace(string(data)) != "systemd" {
		return false, fmt.Errorf("%s must contain systemd or be removed for built-in startup", path)
	}
	return true, nil
}

// Shared startup paces disk-heavy labels by default (auto) and honors a
// machine-local preference. An isolated pool is independent of that choice
// and only observes. A file that exists but cannot be read or understood
// must never prevent unrelated work, so it means observe. The status
// response gives the effective mode.
func startupDiskMode() string {
	if os.Getenv("RIPSAW_HOME") != "" {
		return "observe"
	}
	dir, err := os.UserConfigDir()
	if err != nil {
		return "observe"
	}
	path := filepath.Join(dir, "ripsaw", "disk")
	info, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return "auto"
	}
	if err != nil || !info.Mode().IsRegular() || info.Size() > 64 {
		return "observe"
	}
	data, err := os.ReadFile(path)
	if err == nil {
		switch mode := strings.TrimSpace(string(data)); mode {
		case "auto", "observe", "off":
			return mode
		}
	}
	return "observe"
}

// The disk reserve is a standing choice for the host, kept in a small text
// file beside the disk policy so it outlives a pool that exits when idle.
// The client of set --disk-reserve writes it, and a file can also be edited
// by hand (15G). The client that starts a pool reads it, as the pool runs
// without HOME; a pool started by systemd reads it itself. An isolated pool
// (RIPSAW_HOME) neither reads nor writes it. A file
// that cannot be read or understood means the default margin: it must never
// prevent unrelated work.
func diskReservePath() (string, bool) {
	if os.Getenv("RIPSAW_HOME") != "" {
		return "", false
	}
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", false
	}
	return filepath.Join(dir, "ripsaw", "disk-reserve"), true
}

func startupDiskReserve() uint64 {
	path, ok := diskReservePath()
	if !ok {
		return 0
	}
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > 64 {
		return 0
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return 0
	}
	n, err := memorySize(strings.TrimSpace(string(data)))
	if err != nil || n > pool.MaxDiskNeed {
		return 0
	}
	return uint64(n)
}

// saveDiskReserve records the reserve for later pools; zero removes it.
func saveDiskReserve(n uint64) error {
	path, ok := diskReservePath()
	if !ok {
		return nil
	}
	if n == 0 {
		if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, []byte(strconv.FormatUint(n, 10)+"\n"), 0o644)
}

// A failed delegated service must never silently become a session pool.
// Concurrent first requests all ask the manager to start the same unit.
func startUserService(systemctl string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, systemctl, "--user", "start", "ripsaw.service")
	output, err := cmd.CombinedOutput()
	if ctx.Err() != nil {
		return fmt.Errorf("starting ripsaw.service: %w", ctx.Err())
	}
	if err != nil {
		if msg := strings.TrimSpace(string(output)); msg != "" {
			return fmt.Errorf("starting ripsaw.service: %s", msg)
		}
		return fmt.Errorf("starting ripsaw.service: %w", err)
	}
	return nil
}
