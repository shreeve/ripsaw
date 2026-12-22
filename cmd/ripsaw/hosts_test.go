package main

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// The CLI reads the host list the Mac app writes, with its rules: the local
// host comes first, paused may also be spelled active or inactive, and the
// placement fields are optional.
func TestParseHosts(t *testing.T) {
	hosts, err := parseHosts([]byte(`{"ui":1,"targets":[
		{"name":"pop","local":true,"paused":false},
		{"name":"pup","ssh":"pup","tags":["ZFS"," real-disk "],"root":"~/runs","env":"~/env.sh","ripsaw":"/opt/ripsaw"},
		{"ssh":"burst","active":false},
		{"name":"dude","ssh":"dude.local","inactive":true,"custom":7}]}`))
	if err != nil {
		t.Fatal(err)
	}
	want := []host{
		{Name: "pop", Local: true},
		{Name: "pup", SSH: "pup", Tags: []string{"zfs", "real-disk"}, Root: "~/runs", Env: "~/env.sh", Ripsaw: "/opt/ripsaw"},
		{Name: "burst", SSH: "burst", Paused: true},
		{Name: "dude", SSH: "dude.local", Paused: true},
	}
	if !reflect.DeepEqual(hosts, want) {
		t.Fatalf("got %+v", hosts)
	}

	// Like the app, a list without a local entry gets one first, named for
	// this host; a remote name no hostname has keeps the test from
	// colliding with it (it failed on pup).
	hosts, err = parseHosts([]byte(`{"targets":[{"name":"remote-host.test","ssh":"pup"}]}`))
	if err != nil || len(hosts) != 2 || !hosts[0].Local || hosts[0].Name == "" || hosts[1].Name != "remote-host.test" {
		t.Fatalf("implicit local: %+v %v", hosts, err)
	}
	if hosts, err = parseHosts([]byte(`{}`)); err != nil || len(hosts) != 1 || !hosts[0].Local {
		t.Fatalf("empty: %+v %v", hosts, err)
	}

	for _, bad := range []string{
		`{broken`,
		`{"targets":[{"name":"a","local":true},{"name":"x","ssh":"-oProxyCommand=evil"}]}`,
		`{"targets":[{"name":"a","local":true},{"name":"x","ssh":"two words"}]}`,
		`{"targets":[{"name":"a","local":true},{"name":"A","ssh":"a2"}]}`,
		`{"targets":[{"name":"a","local":true},{"name":"b","ssh":"b"},{"name":"c","ssh":"B"}]}`,
		`{"targets":[{"name":"a","local":true},{"name":"b","local":true}]}`,
		`{"targets":[{"name":"a","local":true},{"name":"auto","ssh":"x"}]}`,
		`{"targets":[{"name":"a","local":true},{"ssh":""}]}`,
	} {
		if _, err := parseHosts([]byte(bad)); err == nil {
			t.Errorf("accepted %s", bad)
		}
	}
}

func TestLoadHostsWithoutConfig(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	hosts, err := loadHosts()
	if err != nil || len(hosts) != 1 || !hosts[0].Local {
		t.Fatalf("%+v %v", hosts, err)
	}
	path := filepath.Join(os.Getenv("HOME"), ".config", "ripsaw", "config.json")
	os.MkdirAll(filepath.Dir(path), 0700)
	os.WriteFile(path, []byte(`{"targets":[{"ssh":"bad alias"}]}`), 0600)
	if _, err := loadHosts(); err == nil || !strings.Contains(err.Error(), path) {
		t.Fatal("an invalid file must name itself:", err)
	}
}

// The test binary stands in for ssh when RIPSAW_TEST_HOSTS names a
// directory: host alias X runs the script with sh and RIPSAW_HOME=DIR/X, and
// an alias without a directory fails as an unreachable host does. A file
// DIR/X.fault puts a connection that breaks in between (see faultySSH).
func init() {
	base := os.Getenv("RIPSAW_TEST_HOSTS")
	if base == "" {
		return
	}
	hostShell = func(ctx context.Context, h host, script string) *exec.Cmd {
		dir := filepath.Join(base, h.SSH)
		if _, err := os.Stat(dir); err != nil {
			return exec.CommandContext(ctx, "sh", "-c", `echo "ssh: connect to host $0 port 22: Connection refused" >&2; exit 255`, h.SSH)
		}
		c := exec.CommandContext(ctx, "sh", "-c", script)
		c.Env = append(os.Environ(), "RIPSAW_HOME="+dir, "RIPSAW_ACTIVE=")
		if fault, err := os.ReadFile(dir + ".fault"); err == nil {
			c = exec.CommandContext(ctx, os.Args[0])
			c.Env = append(os.Environ(), "RIPSAW_HOME="+dir, "RIPSAW_ACTIVE=",
				"RIPSAW_TEST_SSH="+string(fault), "RIPSAW_TEST_SSH_DIR="+dir, "RIPSAW_TEST_SSH_SCRIPT="+script)
		}
		return c
	}
}

// fakeHosts writes a host list for the test binary and returns the base
// directory of the fake remote hosts. Each name in remotes gets a private
// home, so it is reachable; name its pool with hostPool.
func fakeHosts(t *testing.T, targets string, remotes ...string) string {
	t.Helper()
	// Socket paths must stay short, so the hosts live under /tmp.
	home := t.TempDir()
	base, err := os.MkdirTemp("/tmp", "ripsaw-hosts-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(base) })
	for _, name := range remotes {
		if err := os.MkdirAll(filepath.Join(base, name), 0700); err != nil {
			t.Fatal(err)
		}
	}
	config := filepath.Join(home, ".config", "ripsaw", "config.json")
	os.MkdirAll(filepath.Dir(config), 0700)
	targets = strings.ReplaceAll(targets, "RIPSAW", os.Args[0])
	if err := os.WriteFile(config, []byte(`{"targets":`+targets+`}`), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("RIPSAW_TEST_HOSTS", base)
	return base
}

// hostPool starts a pool for a fake remote host.
func hostPool(t *testing.T, base, name string, cpus int) {
	t.Helper()
	dir := filepath.Join(base, name)
	cmd := command("serve", "--sample", "50ms", "--host-idle=false", "--cpus", strconv.Itoa(cpus))
	cmd.Env = append(os.Environ(), "RIPSAW_HOME="+dir)
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cmd.Process.Signal(os.Interrupt)
		cmd.Wait()
	})
	for stop := time.Now().Add(5 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		c := command("status", "--json")
		c.Env = cmd.Env
		if out, err := c.Output(); err == nil && strings.Contains(string(out), `"running":true`) {
			return
		}
		if time.Now().After(stop) {
			t.Fatal("no pool for", name)
		}
	}
}

// ripsaw hosts asks every host at once and reports each as it is: a pool's
// numbers, idle without a pool, unreachable or paused.
func TestHostsQuery(t *testing.T) {
	startPool(t, 2)
	base := fakeHosts(t, `[{"name":"here","local":true,"tags":["home"]},
		{"name":"a","ssh":"a","ripsaw":"RIPSAW","tags":["zfs"]},
		{"name":"quiet","ssh":"quiet","ripsaw":"RIPSAW"},
		{"name":"down","ssh":"down","ripsaw":"RIPSAW"},
		{"name":"off","ssh":"off","paused":true}]`, "a", "quiet", "off")
	hostPool(t, base, "a", 3)

	out := check(t, 0, "hosts", "--json")
	var rows []hostView
	if err := json.Unmarshal([]byte(out), &rows); err != nil {
		t.Fatal(err, out)
	}
	byName := map[string]hostView{}
	for _, r := range rows {
		byName[r.Name] = r
	}
	osTag, archTag := runtime.GOOS, runtime.GOARCH
	if h := byName["here"]; h.State != "ok" || !h.Local || h.CPUs != 2 || h.Available != 2 || !slices.Contains(h.Tags, "home") || !slices.Contains(h.Tags, osTag) {
		t.Errorf("local: %+v", h)
	}
	if h := byName["a"]; h.State != "ok" || h.CPUs != 3 || h.Available != 3 || h.Score != 3 || !slices.Contains(h.Tags, "zfs") || !slices.Contains(h.Tags, archTag) || h.Version == "" {
		t.Errorf("a: %+v", h)
	}
	if h := byName["quiet"]; h.State != "idle" || h.CPUs != runtime.NumCPU() || h.Available != float64(h.CPUs) || !slices.Contains(h.Tags, osTag) {
		t.Errorf("a host without a pool is idle: %+v", h)
	}
	if h := byName["down"]; h.State != "unreachable" || !strings.Contains(h.Error, "Connection refused") {
		t.Errorf("down: %+v", h)
	}
	if h := byName["off"]; h.State != "paused" {
		t.Errorf("paused hosts are not asked: %+v", h)
	}
	if len(rows) != 5 || rows[0].Name != "here" || rows[4].Name != "off" {
		t.Errorf("rows keep the file's order: %s", out)
	}

	text := check(t, 0, "hosts")
	for _, want := range []string{"HOST", "here", "a ", "idle", "unreachable", "Connection refused", "paused"} {
		if !strings.Contains(text, want) {
			t.Errorf("text lacks %q:\n%s", want, text)
		}
	}
}
