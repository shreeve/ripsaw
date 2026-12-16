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
