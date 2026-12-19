package main

import (
	"fmt"
	"strings"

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

// setJob changes a running job's --max and --memory-need, or sets a
// standing --max-label for a label, which also replaces the limit of its
// outstanding submissions. Raising --max starts more on the next dispatch.
// Lowering only holds new starts.
func (s *server) setJob(c *client) {
	d := c.Changes
	var notice string
	switch {
	case d.LabelMax == nil && (d.JobMax != nil || d.JobNeed != nil) &&
		(d.JobMax == nil || *d.JobMax >= 0) && (d.JobNeed == nil || *d.JobNeed <= pool.MaxMemoryNeed):
		j := s.pool.Outstanding(c.ID)
		if j == nil {
			c.finish(reply{Error: fmt.Sprintf("unknown or finished job %d", c.ID), Code: 1})
			return
		}
		// A need above the hard limit could never be used.
		if d.JobNeed != nil && j.MemoryCap > 0 && *d.JobNeed > j.MemoryCap {
			c.finish(reply{Error: fmt.Sprintf("--memory-need cannot exceed job %d's --memory-max of %s", j.ID, bytesText(j.MemoryCap)), Code: 2})
			return
		}
		if d.JobMax != nil {
			j.SetMax(*d.JobMax)
			s.tell(j, fmt.Sprintf("job %d --max is now %s", j.ID, limitText(j.Max)))
		}
		if d.JobNeed != nil {
			s.pool.SetMemoryNeed(j, *d.JobNeed, d.JobPinned)
			if b := s.jobs[j]; b != nil {
				b.memoryNotified = false // a new need may wait for a new reason
			}
			s.tell(j, needText(j))
		}
	case d.LabelMax != nil && d.JobMax == nil && d.JobNeed == nil && *d.LabelMax >= 0 && c.Spec.Label != "":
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

// needText says what a job's tasks may now need, and why when that is not
// the declared need.
func needText(j *pool.Job) string {
	text := fmt.Sprintf("job %d --memory-need is now none", j.ID)
	if j.MemoryNeed > 0 {
		text = fmt.Sprintf("job %d --memory-need is now %s", j.ID, bytesText(j.MemoryNeed))
	}
	switch need, from := j.NeedSource(); from {
	case "pinned", "declared", "":
	case "learned":
		text += fmt.Sprintf(", but its label's tasks need %s (learned), so that applies; pin with %s!", bytesText(need), bytesText(max(j.MemoryNeed, need)))
	default:
		text += fmt.Sprintf(", so a task may need its --memory-max of %s", bytesText(need))
	}
	return text
}

// setProject sets or removes a project's standing weight. It applies at
// once to the project's outstanding jobs and to later ones, beats any run
// --weight and is kept across restarts.
func (s *server) setProject(c *client) {
	name, n := c.Spec.Project, *c.Changes.ProjectWeight
	if name == "" || strings.ContainsAny(name, ":\n") || len(name) > 256 || n < 0 || n > pool.WeightLimit {
		c.finish(reply{Error: "invalid project weight", Code: 2})
		return
	}
	found := s.pool.SetProjectWeight(name, n)
	s.reweighGroups()
	s.saveStanding()
	text := fmt.Sprintf("project %s weight is now %s", name, limitText(n))
	if n == 0 {
		text = fmt.Sprintf("project %s weight now follows its submissions", name)
	}
	for _, j := range s.pool.Jobs {
		if j.Project == name {
			s.tell(j, text)
		}
	}
	notice := ""
	if found == 0 && n > 0 {
		notice = text + "; no outstanding job has this project, so it applies to later submissions until set to none"
	}
	c.finish(reply{Notice: notice, Status: s.status()})
}

// reweighGroups gives each project's cgroup the weight in force.
func (s *server) reweighGroups() {
	for _, j := range s.pool.Jobs {
		s.groups.SetWeight(j.Project, j.ProjectWeight())
	}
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
	if n > 0 {
		s.jobs[j].cancelBy(c)
	}
	notice := fmt.Sprintf("%s of job %d cancelled; %d running continue", count(n, "waiting task"), j.ID, j.Running)
	s.tell(j, notice)
	if s.cfg.trace {
		s.record("withdraw", nil, 0, fmt.Sprintf(" job=%d dropped=%d", j.ID, n))
	}
	s.complete(j)
	c.finish(reply{Notice: notice})
}
