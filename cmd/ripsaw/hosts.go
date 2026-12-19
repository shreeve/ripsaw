package main

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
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
