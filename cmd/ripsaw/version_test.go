package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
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
	check(t, 0, "status")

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

// status without a pool is normal, not an error: an idle pool exits, and
// none runs after a reboot until the first run. A watcher took dude's
// idle exit (status exiting 1, --json printing nothing) for a host it
// could not reach.
func TestStatusWithoutPool(t *testing.T) {
	private(t)
	if out := check(t, 0, "status"); out != "No pool running; the next ripsaw run starts one.\n" {
		t.Fatalf("%q", out)
	}
	v := readSettings(t, "status")
	if v["running"] != false || v["client_version"] != buildVersion() {
		t.Fatal(v)
	}
	// A hosts or run --host auto before v0.5.1 decodes it as a pool's
	// status: an empty pool of this build with every CPU available.
	var old snapshot
	if err := json.Unmarshal([]byte(check(t, 0, "status", "--json")), &old); err != nil || old.Budget < 1 ||
		old.Available != float64(old.Budget) || old.PoolVersion != buildVersion() || len(old.Jobs) != 0 {
		t.Fatal(err, old)
	}
	if _, err := os.Stat(filepath.Join(os.Getenv("RIPSAW_HOME"), "pool.sock")); !os.IsNotExist(err) {
		t.Fatal("status must not start a pool", err)
	}
	startPool(t, 1)
	if v := readSettings(t, "status"); v["running"] != true || v["pid"] == nil {
		t.Fatal(v)
	}
}
