package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/shreeve/ripsaw/internal/cpuset"
)

var errAffinity = errors.New("--on requires Linux CPU affinity")

// resolveCPUs turns a CPU list or a named group from cpus.json into a
// validated list. The client resolves names once, so the pool only ever
// sees numbers.
func resolveCPUs(target string) (string, error) {
	cpus := target
	if target[0] < '0' || target[0] > '9' {
		base, err := os.UserConfigDir()
		if err != nil {
			return "", err
		}
		path := filepath.Join(base, "ripsaw", "cpus.json")
		data, err := os.ReadFile(path)
		if err != nil {
			return "", fmt.Errorf("resolve --on %q: %w", target, err)
		}
		var groups map[string]string
		if err := json.Unmarshal(data, &groups); err != nil {
			return "", fmt.Errorf("%s: %w", path, err)
		}
		cpus = groups[target]
		if cpus == "" {
			return "", fmt.Errorf("unknown CPU group %q in %s", target, path)
		}
	}
	if _, err := cpuset.Parse(cpus); err != nil {
		return "", err
	}
	return cpus, nil
}
