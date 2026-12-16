package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func TestCPUMask(t *testing.T) {
	got, err := parseMask("0-1,3,63-65,95,8191")
	if err != nil {
		t.Fatal(err)
	}
	var want cpuMask
	for _, cpu := range []int{0, 1, 3, 63, 64, 65, 95, 8191} {
		want[cpu/strconv.IntSize] |= 1 << (cpu % strconv.IntSize)
	}
	if got != want {
		t.Fatal("incorrect CPU set")
	}
	for _, s := range []string{"", "-1", "1-0", "0,0", "2-4,4", "0,", "1-2-3", "+5", "8192", "1-99999999"} {
		if _, err := parseMask(s); err == nil {
			t.Errorf("accepted %q", s)
		}
	}
}

func TestLinuxPlacement(t *testing.T) {
	startPool(t, 1)
	base := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", base)
	if err := os.Mkdir(filepath.Join(base, "ripsaw"), 0700); err != nil {
		t.Fatal(err)
	}
	readMask := `awk '/^Cpus_allowed_list:/ {print $2}' /proc/self/status`
	allowed := strings.TrimSpace(check(t, 0, "run", "--", "sh", "-c", readMask))
	first := strings.FieldsFunc(allowed, func(c rune) bool { return c == ',' || c == '-' })[0]
	cfg := fmt.Sprintf(`{"timing":%q}`, first)
	if err := os.WriteFile(filepath.Join(base, "ripsaw/cpus.json"), []byte(cfg), 0600); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{first, "timing"} {
		got := check(t, 0, "run", "--on", name, "--", "sh", "-c",
			`echo "$RIPSAW_CPUS"; `+readMask+`; echo "$1"`, "worker", "literal $arg")
		if got != first+"\n"+first+"\nliteral $arg\n" {
			t.Fatalf("placement or arguments changed: %q", got)
		}
	}
	check(t, 2, "run", "--on", "unknown", "--", "true")
	if got := strings.TrimSpace(check(t, 0, "run", "--", "sh", "-c", readMask)); got != allowed {
		t.Fatalf("placement leaked into next task: %s, want %s", got, allowed)
	}
}
