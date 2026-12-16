package main

import (
	"fmt"
	"strings"
	"testing"
)

func TestVersion(t *testing.T) {
	private(t)
	var suffix string
	if releaseTag != "" {
		suffix = "Release " + releaseTag + "\n"
	}
	want := "Client " + buildVersion() + "\nPool   not running\n" + suffix
	for _, arg := range []string{"version", "--version"} {
		if out := check(t, 0, arg); out != want {
			t.Fatalf("got %q, want %q", out, want)
		}
	}
	check(t, 2, "version", "run")
	check(t, 1, "status")

	p := startPool(t, 1)
	want = fmt.Sprintf("Client %s\nPool   %s (PID %d)\n", buildVersion(), buildVersion(), p.Process.Pid) + suffix
	if out := check(t, 0, "version"); out != want {
		t.Fatalf("got %q, want %q", out, want)
	}
	v := readSettings(t, "status")
	if v["pool_version"] != buildVersion() || v["client_version"] != buildVersion() {
		t.Fatal("missing version information", v)
	}
	for _, key := range []string{"client_release", "pool_release"} {
		got, exists := v[key]
		if exists != (releaseTag != "") || (exists && got != releaseTag) {
			t.Fatalf("%s = %v, want release %q", key, got, releaseTag)
		}
	}
}

func TestUnreportedPoolVersion(t *testing.T) {
	v := snapshot{PID: 42}
	if got := v.versionLine(); !strings.Contains(got, "unreported (PID 42)") {
		t.Fatalf("a legacy server cannot be identified from the client's build: %s", got)
	}
	v.PoolVersion = "different-build"
	if got := v.versionLine(); got != "Pool   different-build (PID 42)" {
		t.Fatal(got)
	}
}
