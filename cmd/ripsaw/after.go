package main

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/shreeve/ripsaw/internal/pool"
)

// How a prerequisite named by run --after ended. A failed or cancelled
// prerequisite still releases its dependants: --after orders work, it does
// not gate on success.
type afterResult struct {
	ID      int    `json:"id"`
	Label   string `json:"label"`
	Outcome string `json:"outcome"` // succeeded, failed or cancelled
	Code    int    `json:"code"`
}

// Outcomes of recently finished jobs, so a late --after can say what it
// missed. IDs are sequential, so the oldest entry is easy to drop.
const historyLimit = 4096

func (s *server) remember(id int, outcome string) {
	if s.history == nil {
		s.history = make(map[int]string)
	}
	s.history[id] = outcome
	delete(s.history, id-historyLimit)
}

func outcome(b *batch) string {
	switch {
	case b.result.Code == 130 && strings.HasPrefix(b.result.Error, "cancelled"):
		return "cancelled"
	case b.failed():
		return "failed"
	}
	return "succeeded"
}

// failed reports a nonzero result that is not a single task's run
// --ok-exit code, which the client exits with although the run succeeded.
func (b *batch) failed() bool {
	return b.result.Code != 0 && (b.okCode == 0 || b.result.Code != b.okCode)
}

// checkAfter rejects an ID this pool never issued. A job that already
// finished needs no wait; say so and how it ended, if still known.
func (s *server) checkAfter(after []int) (notes []string, err error) {
	for _, id := range after {
		if s.pool.Outstanding(id) != nil {
			continue
		}
		if id <= 0 || id > s.pool.JobSequence() {
			return nil, fmt.Errorf("unknown run %d for --after", id)
		}
		how := "finished"
		if o, ok := s.history[id]; ok {
			how = o
		}
		notes = append(notes, fmt.Sprintf("run %d already %s; not waiting for it", id, how))
	}
	return notes, nil
}

// afterNote describes a new job's hold, or "" if it can start now.
func afterNote(j *pool.Job) string {
	k := j.Prerequisite()
	if k == nil {
		return ""
	}
	waiting := j.AfterIDs()
	note := fmt.Sprintf("run %d held after run %d (%s)", j.ID, k.ID, k.Label)
	if len(waiting) > 1 {
		ids := make([]string, len(waiting))
		for i, id := range waiting {
			ids[i] = strconv.Itoa(id)
		}
		note = fmt.Sprintf("run %d held after runs %s", j.ID, strings.Join(ids, ", "))
	}
	return note + "; it starts once they have finished, whatever their outcome"
}

// released tells every dependant of j how j ended. Called once j has no
// work and no live attempts.
func (s *server) released(j *pool.Job, b *batch) {
	r := afterResult{ID: j.ID, Label: j.Label, Outcome: outcome(b), Code: b.result.Code}
	s.remember(j.ID, r.Outcome)
	for k, kb := range s.jobs {
		if k == j || !k.DependsOn(j) {
			continue
		}
		kb.after = append(kb.after, r)
		if !kb.client.Notices || k.Cancelled || len(kb.client.out) >= cap(kb.client.out)-1 {
			continue
		}
		notice := fmt.Sprintf("run %d (%s) %s", j.ID, j.Label, r.Outcome)
		if r.Outcome == "failed" {
			notice += fmt.Sprintf(" (exit %d)", r.Code)
		}
		if next := k.Prerequisite(); next != nil {
			notice += fmt.Sprintf("; run %d still waits for run %d", k.ID, next.ID)
		} else if r.Outcome == "succeeded" {
			notice += fmt.Sprintf("; run %d released", k.ID)
		} else {
			notice += fmt.Sprintf("; run %d released anyway", k.ID)
		}
		kb.client.out <- reply{More: true, Notice: notice}
	}
}
