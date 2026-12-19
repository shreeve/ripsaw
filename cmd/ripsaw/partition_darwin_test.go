package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// macOS cannot pin, so --solo --on keeps the whole pool and says so.
func TestSoloOnStaysHostWideOnMac(t *testing.T) {
	startPool(t, 1)
	out := check(t, 0, "run", "--solo", "--on", "0-1", "-l", "bench:mac", "--", "echo", "hi")
	if !strings.Contains(out, "SOLO job 1 (bench:mac) on all CPUs (--on 0-1 needs Linux) active. Only this job may start tasks.") || !strings.Contains(out, "hi\n") {
		t.Fatal(out)
	}
	if out := check(t, 2, "run", "--on", "1", "--", "true"); !strings.Contains(out, "Linux") {
		t.Fatal("--on without --solo still needs Linux:", out)
	}
	if out := check(t, 2, "run", "--solo", "--on", "3-1", "--", "true"); !strings.Contains(out, "invalid CPU list") {
		t.Fatal(out)
	}
	solo := background(t, new(bytes.Buffer), new(bytes.Buffer), "run", "--solo", "--on", "2", "-l", "bench:wait", "--",
		"sh", "-c", `while [ ! -f "$RIPSAW_HOME/go" ]; do [ -d "$RIPSAW_HOME" ] || exit 1; sleep .02; done`)
	until(t, func(v snapshot) bool { return v.Solo != nil && v.Solo.State == "active" })
	var got struct{ Solo map[string]any }
	if err := json.Unmarshal([]byte(check(t, 0, "status", "--json")), &got); err != nil ||
		got.Solo["requested_cpus"] != "2" || got.Solo["host_wide"] != "needs Linux" || got.Solo["cpus"] != nil {
		t.Fatal(err, got.Solo)
	}
	os.WriteFile(filepath.Join(os.Getenv("RIPSAW_HOME"), "go"), nil, 0600)
	if err := solo.Wait(); err != nil {
		t.Fatal(err)
	}
}
