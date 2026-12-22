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
			c.finish(reply{Error: fmt.Sprintf("unknown or finished run %d", c.ID), Code: 1})
			return
		}
		// A need above the hard limit could never be used.
		if d.JobNeed != nil && j.MemoryCap > 0 && *d.JobNeed > j.MemoryCap {
			c.finish(reply{Error: fmt.Sprintf("--memory-need cannot exceed run %d's --memory-max of %s", j.ID, bytesText(j.MemoryCap)), Code: 2})
			return
		}
		if d.JobMax != nil {
			j.SetMax(*d.JobMax)
			s.tell(j, fmt.Sprintf("run %d --max is now %s", j.ID, limitText(j.Max)))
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
		s.saveStanding()
		text := fmt.Sprintf("--max-job for %s is now %s", label, limitText(n))
		for _, j := range s.pool.Jobs {
			if j.Label == label {
				s.tell(j, text)
			}
		}
		// A typo would otherwise leave a silent limit on a job nobody runs.
		if found == 0 && n > 0 {
			notice = text + "; no outstanding run has this job name, so it applies to later runs until set to none"
		}
	default:
		c.finish(reply{Error: "invalid run or job change", Code: 2})
		return
	}
	c.finish(reply{Notice: notice, Status: s.status()})
}

// needText says what a job's tasks may now need, and why when that is not
// the declared need.
func needText(j *pool.Job) string {
	text := fmt.Sprintf("run %d --memory-need is now none", j.ID)
	if j.MemoryNeed > 0 {
		text = fmt.Sprintf("run %d --memory-need is now %s", j.ID, bytesText(j.MemoryNeed))
	}
	switch need, from := j.NeedSource(); from {
	case "pinned", "declared", "":
	case "learned":
		text += fmt.Sprintf(", but its job's tasks need %s (learned), so that applies; pin with %s!", bytesText(need), bytesText(max(j.MemoryNeed, need)))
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
		notice = text + "; no outstanding run has this project, so it applies to later runs until set to none"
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
		c.finish(reply{Error: fmt.Sprintf("unknown or finished run %d", c.ID), Code: 1})
		return
	case c.Spec.Label != "" && c.Spec.Label != j.Label:
		c.finish(reply{Error: fmt.Sprintf("run %d is %s, not %s", j.ID, j.Label, c.Spec.Label), Code: 1})
		return
	}
	n := s.pool.Withdraw(j)
	if n > 0 {
		s.jobs[j].cancelBy(c)
	}
	notice := fmt.Sprintf("%s of run %d cancelled; %d running continue", count(n, "waiting task"), j.ID, j.Running)
	s.tell(j, notice)
	if s.cfg.trace {
		s.record("withdraw", nil, 0, fmt.Sprintf(" job=%d dropped=%d", j.ID, n))
	}
	s.complete(j)
	c.finish(reply{Notice: notice})
}

// handoffView answers set --run --last: what the run will no longer start
// and the flags that submit exactly those tasks elsewhere.
type handoffView struct {
	Run        int    `json:"run"`
	Last       int    `json:"last"`                 // the highest RIPSAW_INDEX it may still start
	Dropped    int    `json:"dropped"`              // waiting tasks it will never start
	From       int    `json:"from,omitempty"`       // the first RIPSAW_INDEX left out
	To         int    `json:"to,omitempty"`         // the last
	CountTotal int    `json:"count_total"`          // RIPSAW_COUNT, unchanged
	Started    int    `json:"started_above"`        // tasks above --last already started here
	Running    int    `json:"running_above"`        // of those, still running
	Flags      string `json:"flags,omitempty"`      // --index-base B -n M --count-total N
	HandedOff  int    `json:"handed_off,omitempty"` // all the run has left out so far
}

// setLast stops a run from starting any task whose RIPSAW_INDEX is above
// --last. Waiting tasks above it are left out, counted as handed off, not
// cancelled. Tasks above it that already started, and their retries, carry
// on. The reply names the exact range left out, so it can be submitted
// elsewhere with --index-base, -n and --count-total.
func (s *server) setLast(c *client) {
	j := s.pool.Outstanding(c.ID)
	b := s.jobs[j]
	if j == nil || b == nil || c.Changes.JobLast == nil {
		c.finish(reply{Error: fmt.Sprintf("unknown or finished run %d", c.ID), Code: 1})
		return
	}
	base, k := b.client.IndexBase, *c.Changes.JobLast
	if k < base {
		c.finish(reply{Error: fmt.Sprintf("run %d numbers its tasks from %d (--index-base %d): --last must be at least %d", j.ID, base+1, base, base), Code: 2})
		return
	}
	end := base + j.Count // the run's last index before this change
	v := handoffView{Run: j.ID, CountTotal: b.client.countTotal()}
	if j.Cancelled {
		v.HandedOff = j.HandedOff
		c.finish(reply{Notice: fmt.Sprintf("run %d is cancelled; nothing changed", j.ID), Handoff: &v})
		return
	}
	for t := range s.procs {
		if t.Job == j && base+t.Index > k {
			v.Running++
		}
	}
	v.Dropped, v.Last = s.pool.Last(j, k-base)
	v.Last += base
	v.Started = max(0, v.Last-k)
	v.HandedOff = j.HandedOff
	if v.Dropped > 0 {
		v.From, v.To = v.Last+1, end
		v.Flags = fmt.Sprintf("--index-base %d -n %d --count-total %d", v.Last, v.Dropped, v.CountTotal)
	}
	text := lastText(v, k)
	s.tell(j, text)
	if s.cfg.trace {
		s.record("last", nil, 0, fmt.Sprintf(" job=%d last=%d dropped=%d", j.ID, k, v.Dropped))
	}
	s.complete(j)
	c.finish(reply{Notice: text, Handoff: &v})
}

// lastText says what set --run --last did, ending with the handoff flags.
func lastText(v handoffView, k int) string {
	text := fmt.Sprintf("run %d starts no task above RIPSAW_INDEX %d", v.Run, k)
	switch {
	case v.Dropped > 0:
		text += fmt.Sprintf("; left out %s, %d to %d", count(v.Dropped, "waiting task"), v.From, v.To)
	default:
		text += "; no waiting task was above it"
	}
	if v.Started > 0 {
		text += fmt.Sprintf("; %s above it had already started here (%d to %d, %d running) and carry on", count(v.Started, "task"), k+1, v.Last, v.Running)
	}
	if v.Flags != "" {
		text += "\nsubmit the rest elsewhere with: " + v.Flags
		text += fmt.Sprintf("\na run waiting with --after %d starts when the tasks here end, not the ones submitted elsewhere", v.Run)
	}
	return text
}
