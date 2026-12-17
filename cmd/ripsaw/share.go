package main

import "github.com/shreeve/ripsaw/internal/pool"

// A job waiting for CPU while another project is preferred for the next
// start: whose turn it is, and what each side uses now at what weight.
type shareView struct {
	Project      string  `json:"project"`
	CPUs         float64 `json:"cpus"`
	Weight       int     `json:"weight"`
	ShareProject string  `json:"share_project"`
	ShareCPUs    float64 `json:"share_cpus"`
	ShareWeight  int     `json:"share_weight"`
}

// Who gets the next start once CPU frees. Built once per status or
// overview, so naming fair-share waits costs O(1) per job.
type turnBook struct {
	next    *pool.Job
	cpus    map[string]float64 // CPUs each project's running tasks use
	weights map[string]int
}

func (s *server) turns() *turnBook {
	p := s.pool
	if p.Blocked() != "cpu" {
		return nil
	}
	next := p.NextUp()
	if next == nil {
		return nil
	}
	b := &turnBook{next: next, cpus: make(map[string]float64), weights: make(map[string]int)}
	for t := range p.Live {
		b.cpus[t.Job.Project] += t.Rate
	}
	for _, j := range p.Jobs {
		b.weights[j.Project] = j.ProjectWeight()
	}
	return b
}

// A "cpu" hold stays "cpu" for the project that starts next. Every other
// project waits its fair-share turn: nothing can start, and when something
// can, the next project's job goes first.
func (b *turnBook) hold(j *pool.Job, held string) (string, *shareView) {
	if b == nil || held != "cpu" || j.Project == b.next.Project {
		return held, nil
	}
	n := b.next.Project
	return "fair share", &shareView{Project: j.Project, CPUs: b.cpus[j.Project], Weight: b.weights[j.Project],
		ShareProject: n, ShareCPUs: b.cpus[n], ShareWeight: b.weights[n]}
}
