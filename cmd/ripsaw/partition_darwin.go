package main

import (
	"github.com/shreeve/ripsaw/internal/cpuset"
	"github.com/shreeve/ripsaw/internal/pool"
)

// macOS has no CPU pinning, so a solo with --on stays host-wide.
func ownCPUs() cpuset.Set { return nil }

// Without a process scan, a family is its root.
func (s *server) families(tasks []*pool.Task) map[*pool.Task][]int {
	out := make(map[*pool.Task][]int, len(tasks))
	for _, t := range tasks {
		if r := s.procs[t]; r != nil {
			out[t] = []int{r.pid}
		}
	}
	return out
}

func moveOff([]int, cpuset.Set, map[int]cpuset.Set) (int, error) { return 0, errAffinity }

func moveBack([]int, cpuset.Set, cpuset.Set, map[int]cpuset.Set) {}
