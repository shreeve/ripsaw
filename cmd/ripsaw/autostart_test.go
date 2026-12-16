package main

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestAutostartPolicy(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("user services are a Linux option")
	}
	dir := private(t)
	t.Setenv("RIPSAW_HOME", "")
	t.Setenv("XDG_CONFIG_HOME", dir)
	t.Setenv("XDG_CACHE_HOME", dir)
	file := filepath.Join(dir, "ripsaw", "autostart")
	if err := os.Mkdir(filepath.Dir(file), 0700); err != nil {
		t.Fatal(err)
	}
	checkMode := func(want, fail bool) {
		t.Helper()
		use, err := systemdAutostart()
		if use != want || (err != nil) != fail {
			t.Fatalf("systemd=%v, err=%v, want %v, failure=%v", use, err, want, fail)
		}
	}
	checkMode(false, false)
	if err := os.Symlink("missing", file); err != nil {
		t.Fatal(err)
	}
	checkMode(false, true)
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	for _, value := range []string{"", "systemd --system", "systemd\nstart another.service", "unknown"} {
		if err := os.WriteFile(file, []byte(value), 0600); err != nil {
			t.Fatal(err)
		}
		checkMode(false, true)
	}
	// Inspection must not start a service or process the startup policy.
	check(t, 0, "version")
	check(t, 1, "status")
	res := command("run", "--", "touch", filepath.Join(dir, "ran"))
	out, err := res.CombinedOutput()
	if err == nil || !strings.Contains(string(out), "autostart") {
		t.Fatalf("bad policy must stop a cold launch: %v, %s", err, out)
	}
	if _, err := os.Stat(filepath.Join(dir, "ran")); !os.IsNotExist(err) {
		t.Fatal("work ran despite invalid policy")
	}
	if err := os.WriteFile(file, []byte("systemd\n"), 0600); err != nil {
		t.Fatal(err)
	}
	checkMode(true, false)
	t.Setenv("RIPSAW_HOME", filepath.Join(dir, "private"))
	checkMode(false, false)
	check(t, 0, "run", "--", "true")
	check(t, 0, "stop")
}

func TestStartUserService(t *testing.T) {
	dir := private(t)
	path := filepath.Join(dir, "systemctl")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n[ \"$*\" = '--user start ripsaw.service' ] || exit 23\n"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := startUserService(path); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("#!/bin/sh\necho 'unit missing' >&2\nexit 5\n"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := startUserService(path); err == nil || !strings.Contains(err.Error(), "unit missing") {
		t.Fatalf("missing service diagnostic: %v", err)
	}
	if err := startUserService(path + ".missing"); err == nil || !strings.Contains(err.Error(), "ripsaw.service") {
		t.Fatalf("missing manager diagnostic: %v", err)
	}
}
