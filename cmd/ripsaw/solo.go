package main

import (
	"fmt"

	"github.com/shreeve/ripsaw/internal/pool"
)

type soloView struct {
	ID       int    `json:"id"`
	Label    string `json:"label"`
	State    string `json:"state"`
	Turns    int    `json:"ordinary_turns,omitempty"`
	Draining int    `json:"draining,omitempty"`
	Why      string `json:"why,omitempty"`
	// While draining: the oldest other live task, which the solo is most
	// likely waiting behind, and its job.
	OldestStartMS int64 `json:"oldest_start_ms,omitempty"`
	OldestJob     int   `json:"oldest_job,omitempty"`
}

func (s *server) soloStatus() *soloView {
	j := s.pool.Solo()
	if j == nil {
		return nil
	}
	v := &soloView{ID: j.ID, Label: j.Label, State: "active", Draining: len(s.pool.Live) - j.Running}
	if b := s.jobs[j]; b != nil {
		v.Why = b.client.Why
	}
	if n := s.pool.Turns(); n > 0 {
		v.State, v.Turns, v.Draining = "waiting", n, 0
	} else if j.Cancelled {
		v.State = "ending"
	} else if v.Draining > 0 {
		v.State = "draining"
		var oldest *pool.Task
		for t := range s.pool.Live {
			if t.Job != j && (oldest == nil || t.Started.Before(oldest.Started)) {
				oldest = t
			}
		}
		v.OldestStartMS, v.OldestJob = oldest.Started.UnixMilli(), oldest.Job.ID
	}
	return v
}

func (v *soloView) title() string {
	title := fmt.Sprintf("SOLO job %d (%s)", v.ID, v.Label)
	if v.Why != "" {
		title += " [" + v.Why + "]"
	}
	return title
}

func (v *soloView) message() string {
	switch v.State {
	case "waiting":
		return fmt.Sprintf("%s waiting. Remaining ordinary starts before draining: %d.", v.title(), v.Turns)
	case "draining":
		if v.Draining == 1 {
			return v.title() + " draining. New starts paused until the last running task finishes."
		}
		return fmt.Sprintf("%s draining. New starts paused until %d running tasks finish.", v.title(), v.Draining)
	case "ending":
		return v.title() + " ending. Waiting for its tasks to exit."
	default:
		return v.title() + " active. Only this job may start tasks."
	}
}

// Notify the requesting client and everyone whose next start is held, even
// without --progress. Keep one slot free for the final reply. A slow reader
// must never stall the dispatch loop.
func (s *server) notifySolo() {
	next := s.soloStatus()
	s.watch.solo(next)
	for j, b := range s.jobs {
		if !b.client.Notices || j.Complete() || j.Cancelled || len(b.client.out) >= cap(b.client.out)-1 {
			continue
		}
		prev := b.solo
		var notice string
		switch {
		case next == nil:
			if prev == nil {
				continue
			}
			notice = prev.title() + " ended. Normal scheduling resumed."
		case prev != nil && prev.ID == next.ID && prev.State == next.State:
			continue
		case next.ID != j.ID && j.Waiting() == 0:
			continue
		default:
			notice = next.message()
		}
		b.solo = next
		b.client.out <- reply{More: true, Notice: notice}
	}
}
