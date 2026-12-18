package main

import (
	"fmt"

	"github.com/shreeve/ripsaw/internal/pool"
)

// Changes to one outstanding job, applied on the event loop between
// dispatches. A start already made stays made; an exit already queued is
// handled after the change.

// tell sends a notice to a job's own attached client, if it has room.
func (s *server) tell(j *pool.Job, notice string) {
	b := s.jobs[j]
	if b == nil || !b.client.Notices || len(b.client.out) >= cap(b.client.out)-1 {
		return
	}
	b.client.out <- reply{More: true, Notice: notice}
}

func limitText(n int) string {
	if n == 0 {
		return "none"
	}
	return fmt.Sprint(n)
}

// setJob changes a running job's --max, or sets a standing --max-label for
// a label, which also replaces the limit of its outstanding submissions.
// Raising starts more on the next dispatch. Lowering only holds new starts.
func (s *server) setJob(c *client) {
	d := c.Changes
	var notice string
	switch {
	case d.JobMax != nil && d.LabelMax == nil && *d.JobMax >= 0:
		j := s.pool.Outstanding(c.ID)
		if j == nil {
			c.finish(reply{Error: fmt.Sprintf("unknown or finished job %d", c.ID), Code: 1})
			return
		}
		j.SetMax(*d.JobMax)
		s.tell(j, fmt.Sprintf("job %d --max is now %s", j.ID, limitText(j.Max)))
	case d.LabelMax != nil && d.JobMax == nil && *d.LabelMax >= 0 && c.Spec.Label != "":
		label, n := c.Spec.Label, *d.LabelMax
		found := s.pool.SetLabelLimit(label, n)
		text := fmt.Sprintf("--max-label for %s is now %s", label, limitText(n))
		for _, j := range s.pool.Jobs {
			if j.Label == label {
				s.tell(j, text)
			}
		}
		// A typo would otherwise leave a silent limit on a label nobody uses.
		if found == 0 && n > 0 {
			notice = text + "; no outstanding job has this label, so it applies to later submissions until set to none"
		}
	default:
		c.finish(reply{Error: "invalid job change", Code: 2})
		return
	}
	c.finish(reply{Notice: notice, Status: s.status()})
}

// cancelWaiting drops a job's unstarted inputs. Running attempts continue
// to completion and the job ends when they exit.
func (s *server) cancelWaiting(c *client) {
	j := s.pool.Outstanding(c.ID)
	switch {
	case j == nil:
		c.finish(reply{Error: fmt.Sprintf("unknown or finished job %d", c.ID), Code: 1})
		return
	case c.Spec.Label != "" && c.Spec.Label != j.Label:
		c.finish(reply{Error: fmt.Sprintf("job %d is %s, not %s", j.ID, j.Label, c.Spec.Label), Code: 1})
		return
	}
	n := s.pool.Withdraw(j)
	notice := fmt.Sprintf("%s of job %d cancelled; %d running continue", count(n, "waiting task"), j.ID, j.Running)
	s.tell(j, notice)
	if s.cfg.trace {
		s.record("withdraw", nil, 0, fmt.Sprintf(" job=%d dropped=%d", j.ID, n))
	}
	s.complete(j)
	c.finish(reply{Notice: notice})
}
