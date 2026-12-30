package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestReleaseOrdering(t *testing.T) {
	for _, tc := range []struct {
		a, b            string
		change, invalid bool
	}{
		{"v0.1.9", "v0.1.10", true, false},
		{"v1.2.9", "v1.3.0", true, false},
		{"v1.2.9", "v1.2.9", false, false},
		{"v1.3.0", "v1.2.9", false, true},
		{"v0.1.0", "v0.1.1-beta", false, true},
		{"", "v0.1.0", false, true},
	} {
		got, err := newer(tc.a, tc.b)
		if got != tc.change || (err != nil) != tc.invalid {
			t.Fatal(tc, got, err)
		}
	}
}

func requestUpgrade(t *testing.T) reply {
	t.Helper()
	exe, err := executablePath()
	if err != nil {
		t.Fatal(err)
	}
	digest, err := binaryHash(exe)
	if err != nil {
		t.Fatal(err)
	}
	path, err := endpoint()
	if err != nil {
		t.Fatal(err)
	}
	c, err := connect(path, false)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(5 * time.Second))
	if err = send(c, request{Op: "upgrade-v1", Release: "v0.0.1", Revision: buildVersion(), Path: exe, Digest: digest}); err != nil {
		t.Fatal(err)
	}
	var msg reply
	if err = json.NewDecoder(c).Decode(&msg); err != nil || msg.Error != "" {
		t.Fatal(msg.Error, err)
	}
	return msg
}

func TestUpdateAcrossAdmission(t *testing.T) {
	t.Setenv("RIPSAW_TEST_HANDOFF", "1")
	srv := startPool(t, 1, "--disk", "off", "--max", "1")
	path, err := endpoint()
	if err != nil {
		t.Fatal(err)
	}
	// A slow submission connects before the idle cut but sends its command
	// afterwards. It must receive an explicit retry or reach the new image.
	c, err := connect(path, false)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(8 * time.Second))
	if !requestUpgrade(t).Reload {
		t.Fatal("idle switch missing")
	}
	dir := filepath.Dir(path)
	r := request{Op: "run", Path: "/bin/sh", Args: []string{"sh", "-ec", "echo once >> marker"}, Dir: dir}
	r.Spec.Count = 1
	r.Spec.Weight = 1
	r.Spec.Label = "example:cut"
	r.Spec.Project = "example"
	code := call(c, r, false)
	c.Close()
	if code == retryHandoff {
		next, err := connect(path, false)
		if err != nil {
			t.Fatal(err)
		}
		defer next.Close()
		next.SetDeadline(time.Now().Add(5 * time.Second))
		code = call(next, r, false)
	}
	b, err := os.ReadFile(filepath.Join(dir, "marker"))
	if code != 0 || err != nil || string(b) != "once\n" {
		t.Fatalf("code=%d, file=%s, err=%v", code, b, err)
	}
	v := until(t, func(v snapshot) bool { return v.PoolRelease == "v0.0.1" })
	if v.PID != srv.Process.Pid || v.Limit != 1 || v.Budget != 1 || v.Interval != 50 || v.Starts == nil || *v.Starts != 1 {
		t.Fatal(v)
	}
	if out := check(t, 0, "version"); strings.Contains(out, "switching") {
		t.Fatal(out)
	}
}

func TestUpdateRefusesUnrelatedTarget(t *testing.T) {
	s := server{executable: "/a/ripsaw"}
	if s.scheduleUpgrade(request{Path: "/b/ripsaw", Release: "v1.2.3"}).Code == 0 || s.upgrade.Release != "" {
		t.Fatal("unrelated executable armed")
	}
}

func TestBundledCommand(t *testing.T) {
	for _, tc := range []struct{ exe, app, dir string }{
		{"/Applications/Ripsaw.app/Contents/Helpers/ripsaw", "/Applications/Ripsaw.app", "/Applications"},
		{"/Users/a b/Applications/Ripsaw.app/Contents/Helpers/ripsaw", "/Users/a b/Applications/Ripsaw.app", "/Users/a b/Applications"},
		{"/Users/a/.local/bin/ripsaw", "", "/Users/a/.local/bin"},
		{"/Applications/Other.app/Contents/Helpers/ripsaw", "", "/Applications/Other.app/Contents/Helpers"},
	} {
		if app, dir := bundledApp(tc.exe), installDir(tc.exe); app != tc.app || dir != tc.dir {
			t.Fatal(tc, app, dir)
		}
	}
}

// A pool started from ~/.local/bin/ripsaw keeps that path after the installer
// turns it into a link to the command inside the app.
func TestCommandNamesFollowLinks(t *testing.T) {
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	// A home folder reached through a link: a pool knows the real path.
	alias := filepath.Join(t.TempDir(), "home")
	if err := os.Symlink(home, alias); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", alias)
	exe := filepath.Join(home, "Ripsaw.app", "Contents", "Helpers", "ripsaw")
	link := filepath.Join(home, ".local", "bin", "ripsaw")
	for _, dir := range []string{filepath.Dir(exe), filepath.Dir(link)} {
		if err := os.MkdirAll(dir, 0755); err != nil {
			t.Fatal(err)
		}
	}
	for _, file := range []string{exe, link} {
		if err := os.WriteFile(file, []byte("x"), 0755); err != nil {
			t.Fatal(err)
		}
	}
	if names := commandNames(exe); len(names) != 1 || names[0] != exe {
		t.Fatal("named a separate command:", names)
	}
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(exe, link); err != nil {
		t.Fatal(err)
	}
	if names := commandNames(exe); len(names) != 2 || names[0] != exe || names[1] != link {
		t.Fatal(names)
	}
}
