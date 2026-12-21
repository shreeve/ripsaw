package main

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"text/tabwriter"
	"time"
)

// A host is one entry of the host list the Mac app also reads and writes:
// ~/.config/ripsaw/config.json "targets". The app keeps fields it does not
// know, so the placement fields live beside its own.
type host struct {
	Name   string   `json:"name"`
	SSH    string   `json:"ssh,omitempty"` // ssh alias; empty for the local host
	Local  bool     `json:"local,omitempty"`
	Paused bool     `json:"paused,omitempty"`
	Tags   []string `json:"tags,omitempty"`   // beside the OS and architecture the host reports
	Root   string   `json:"root,omitempty"`   // where placed work runs when the caller's directory is absent there
	Env    string   `json:"env,omitempty"`    // a file sourced before a remote command
	Ripsaw string   `json:"ripsaw,omitempty"` // the remote executable, default ~/.local/bin/ripsaw
}

const defaultRemoteRipsaw = "~/.local/bin/ripsaw"

func hostsPath() (string, error) {
	home, err := os.UserHomeDir()
	return filepath.Join(home, ".config", "ripsaw", "config.json"), err
}

// loadHosts reads the host list. Without a file there is just this host.
func loadHosts() ([]host, error) {
	path, err := hostsPath()
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		data = []byte("{}")
	} else if err != nil {
		return nil, err
	}
	hosts, err := parseHosts(data)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return hosts, nil
}

// parseHosts follows the app's rules (app/Core/Targets.swift): the local
// host comes first and is added if missing, every other entry has a plain
// ssh alias, and names and aliases are unique regardless of case.
func parseHosts(data []byte) ([]host, error) {
	var doc struct {
		Targets []struct {
			host
			Active   *bool `json:"active"`
			Inactive bool  `json:"inactive"`
		} `json:"targets"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		return nil, err
	}
	var hosts []host
	if len(doc.Targets) == 0 || !doc.Targets[0].Local {
		name, _ := os.Hostname()
		name, _, _ = strings.Cut(name, ".")
		hosts = append(hosts, host{Name: cmp.Or(name, "local"), Local: true})
	}
	seen := map[string]bool{}
	for _, h := range hosts {
		seen[strings.ToLower(h.Name)] = true
	}
	for i, row := range doc.Targets {
		h := row.host
		h.Name = strings.TrimSpace(cmp.Or(h.Name, h.SSH))
		h.Paused = h.Paused || row.Inactive || (row.Active != nil && !*row.Active)
		for i, tag := range h.Tags {
			h.Tags[i] = strings.ToLower(strings.TrimSpace(tag))
		}
		valid := h.Name != "" && !strings.ContainsAny(h.Name, "\r\n") && !strings.EqualFold(h.Name, "auto")
		if i == 0 && h.Local {
			valid = valid && h.SSH == ""
		} else {
			valid = valid && !h.Local && validAlias(h.SSH)
		}
		key, alias := strings.ToLower(h.Name), strings.ToLower(h.SSH)
		if !valid || seen[key] || (alias != "" && seen["ssh "+alias]) {
			return nil, fmt.Errorf("invalid target %q: use unique names (not auto), one local host first and a plain ssh alias for each remote", cmp.Or(h.Name, h.SSH))
		}
		seen[key], seen["ssh "+alias] = true, alias != ""
		hosts = append(hosts, h)
	}
	return hosts, nil
}

// validAlias is the app's rule: a plain ssh alias, never an option.
func validAlias(s string) bool {
	if s == "" || s[0] == '-' || len(s) > 253 {
		return false
	}
	for _, c := range s {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '.' || c == '_' || c == '-') {
			return false
		}
	}
	return true
}

// hostShell runs a POSIX shell script on a remote host. Tests replace it.
var hostShell = func(ctx context.Context, h host, script string) *exec.Cmd {
	return exec.CommandContext(ctx, "ssh", "-T", "-o", "BatchMode=yes", "-o", "ConnectTimeout=5",
		"-o", "ServerAliveInterval=10", "-o", "ServerAliveCountMax=3", h.SSH, "sh -c "+shellQuote(script))
}

// hostsTimeout bounds one round of questions to every host.
const hostsTimeout = 10 * time.Second

// hostView is one host's row in ripsaw hosts, and what --host auto weighs.
type hostView struct {
	Name      string   `json:"name"`
	SSH       string   `json:"ssh,omitempty"`
	Local     bool     `json:"local,omitempty"`
	State     string   `json:"state"` // ok, idle (no pool running), paused, unreachable or error
	Error     string   `json:"error,omitempty"`
	OS        string   `json:"os,omitempty"`
	Arch      string   `json:"arch,omitempty"`
	Tags      []string `json:"tags,omitempty"` // the configured tags plus OS and architecture
	CPUs      int      `json:"cpus,omitempty"` // the pool's budget, or the host's CPUs without a pool
	Busy      *float64 `json:"busy,omitempty"` // CPUs in use on the host, Ripsaw's or not
	Available float64  `json:"available"`
	// Free memory less what running tasks with a need set aside.
	Headroom *uint64 `json:"memory_headroom_bytes,omitempty"`
	Waiting  int     `json:"waiting"`
	Running  int     `json:"running"`
	Solo     string  `json:"solo,omitempty"`
	Version  string  `json:"version,omitempty"`
	Score    float64 `json:"score"` // available less waiting tasks
	QueryMS  int64   `json:"query_ms"`

	host     host
	soloWide bool // a solo holds the whole host
}

// queryHosts asks every host that is not paused for its status at once.
func queryHosts(hosts []host, timeout time.Duration) []hostView {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	views := make([]hostView, len(hosts))
	var wg sync.WaitGroup
	for i, h := range hosts {
		views[i] = hostView{Name: h.Name, SSH: h.SSH, Local: h.Local, Tags: h.Tags, host: h}
		if h.Paused {
			views[i].State = "paused"
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			views[i].query(ctx, timeout)
		}()
	}
	wg.Wait()
	return views
}

// A remote host reports its OS, architecture and CPUs ahead of its status,
// so a host without a running pool can still be placed on.
func statusScript(h host) string {
	var b strings.Builder
	b.WriteString(sourceEnv(h, " >/dev/null"))
	fmt.Fprintf(&b, "uname -sm\ngetconf _NPROCESSORS_ONLN 2>/dev/null || echo 0\nexec %s status --json\n", shellPath(cmp.Or(h.Ripsaw, defaultRemoteRipsaw)))
	return b.String()
}

// sourceEnv reads the host's env file into the remote shell. A missing file
// is an error, not a silent change of tools.
func sourceEnv(h host, redirect string) string {
	if h.Env == "" {
		return ""
	}
	return fmt.Sprintf("f=%s\n[ -r \"$f\" ] || { echo %s >&2; exit 125; }\n. \"$f\"%s\n", shellPath(h.Env),
		shellQuote(fmt.Sprintf("ripsaw: %s cannot read its env file %s", h.Name, h.Env)), redirect)
}

func (v *hostView) query(ctx context.Context, timeout time.Duration) {
	start := time.Now()
	h := v.host
	var cmd *exec.Cmd
	if h.Local {
		self, err := os.Executable()
		if err != nil {
			v.State, v.Error = "error", err.Error()
			return
		}
		cmd = exec.CommandContext(ctx, self, "status", "--json")
		v.OS, v.Arch, v.CPUs = runtime.GOOS, runtime.GOARCH, runtime.NumCPU()
	} else {
		cmd = hostShell(ctx, h, statusScript(h))
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr, cmd.WaitDelay = &stdout, &stderr, time.Second
	err := cmd.Run()
	v.QueryMS = time.Since(start).Milliseconds()
	out := stdout.Bytes()
	if !h.Local {
		uname, rest, _ := bytes.Cut(out, []byte("\n"))
		cpus, rest, _ := bytes.Cut(rest, []byte("\n"))
		out = rest
		if f := strings.Fields(string(uname)); len(f) == 2 {
			v.OS, v.Arch = strings.ToLower(f[0]), goArch(f[1])
		}
		v.CPUs, _ = strconv.Atoi(strings.TrimSpace(string(cpus)))
	}
	for _, tag := range []string{v.OS, v.Arch} {
		if tag != "" && !slices.Contains(v.Tags, tag) {
			v.Tags = append(slices.Clip(v.Tags), tag)
		}
	}
	why := lastLine(stderr.String())
	var exit *exec.ExitError
	var s snapshot
	// From v0.5.1, status without a pool exits 0 with "running": false.
	// Older clients send no running field with a pool.
	var probe struct {
		Running *bool `json:"running"`
	}
	switch {
	case ctx.Err() != nil:
		v.State, v.Error = "unreachable", fmt.Sprintf("no answer within %s", timeout)
	case err == nil && json.Unmarshal(out, &probe) == nil && probe.Running != nil && !*probe.Running:
		v.State, v.Available = "idle", float64(v.CPUs)
	case err == nil && json.Unmarshal(out, &s) == nil:
		v.State = "ok"
		v.fill(s)
	case err == nil:
		v.State, v.Error = "error", "unreadable status"
	case strings.Contains(why, "no running pool"):
		v.State, v.Available = "idle", float64(v.CPUs)
	case !h.Local && errors.As(err, &exit) && exit.ExitCode() == 255:
		v.State, v.Error = "unreachable", cmp.Or(why, "ssh failed")
	default:
		v.State, v.Error = "error", cmp.Or(why, err.Error())
	}
	v.Score = roundAt(v.Available-float64(v.Waiting), 100)
}

func (v *hostView) fill(s snapshot) {
	v.CPUs, v.Available = s.Budget, s.Available
	if s.Host != nil {
		busy := s.Host.Busy
		v.Busy = &busy
	}
	if s.MemoryFree != nil {
		room := *s.MemoryFree - min(s.MemoryReserved, *s.MemoryFree)
		v.Headroom = &room
	}
	for _, j := range s.Jobs {
		v.Waiting += j.Waiting
		v.Running += j.Running
	}
	if s.Solo != nil {
		v.Solo = fmt.Sprintf("run %d %s", s.Solo.ID, s.Solo.State)
		v.soloWide = s.Solo.OthersBudget == nil
	}
	v.Version = s.PoolRelease
	if v.Version == "" && len(s.PoolVersion) >= 7 {
		v.Version = s.PoolVersion[:7]
	}
}

// goArch names an architecture as Go does, so tags match on every host.
func goArch(machine string) string {
	switch machine {
	case "x86_64":
		return "amd64"
	case "aarch64":
		return "arm64"
	}
	return strings.ToLower(machine)
}

func lastLine(s string) string {
	s = strings.TrimSpace(s)
	return strings.TrimPrefix(s[strings.LastIndexByte(s, '\n')+1:], "ripsaw: ")
}

func hostsCLI(f *flag.FlagSet, args []string) int {
	asJSON := f.Bool("json", false, "print machine-readable rows")
	if code := parse(f, args); code >= 0 {
		return code
	}
	if f.NArg() != 0 {
		return fail(2, "usage: ripsaw hosts [--json]")
	}
	hosts, err := loadHosts()
	if err != nil {
		return fail(1, err)
	}
	views := queryHosts(hosts, hostsTimeout)
	if *asJSON {
		if err := json.NewEncoder(os.Stdout).Encode(views); err != nil {
			return fail(1, err)
		}
		return 0
	}
	writeHosts(os.Stdout, views)
	return 0
}

func writeHosts(w io.Writer, views []hostView) {
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "HOST\tSTATE\tCPUS\tBUSY\tAVAILABLE\tMEMORY\tWAITING\tRUNNING\tSOLO\tVERSION\tTAGS\t")
	dash := func(ok bool, s string) string {
		if !ok {
			return "-"
		}
		return s
	}
	for _, v := range views {
		known := v.State == "ok" || v.State == "idle"
		busy, room := "-", "-"
		if v.Busy != nil {
			busy = decimal(*v.Busy)
		}
		if v.Headroom != nil {
			room = bytesText(*v.Headroom)
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n", v.Name, v.State,
			dash(v.CPUs > 0, strconv.Itoa(v.CPUs)), busy, dash(known, decimal(v.Available)), room,
			dash(known, strconv.Itoa(v.Waiting)), dash(known, strconv.Itoa(v.Running)), cmp.Or(v.Solo, "-"),
			cmp.Or(v.Version, "-"), dash(len(v.Tags) > 0, strings.Join(v.Tags, ",")), v.Error)
	}
	tw.Flush()
}

// shellQuote quotes s for a POSIX shell.
func shellQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

// shellPath quotes a path for the remote shell, expanding a leading ~ to
// that host's home.
func shellPath(p string) string {
	if p == "~" {
		return `"$HOME"`
	}
	if rest, ok := strings.CutPrefix(p, "~/"); ok {
		return `"$HOME"/` + shellQuote(rest)
	}
	return shellQuote(p)
}
