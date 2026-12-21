package main

import (
	"fmt"
	"time"

	"github.com/shreeve/ripsaw/internal/pool"
)

type soloView struct {
	ID    int    `json:"id"`
	Label string `json:"label"`
	Name  string `json:"name,omitempty"` // run --name
	State string `json:"state"`
	Turns int    `json:"ordinary_turns,omitempty"`
	// Time left in the interlude, when ordinary work runs as usual before
	// this solo may take the pool. State is then "waiting": a v0.4.11
	// viewer knows no other phase for a solo that waits, and its app drops
	// the feed on an unknown one. A v0.5 client shows the interlude.
	InterludeMS int64  `json:"interlude_ms,omitempty"`
	Draining    int    `json:"draining,omitempty"`
	Why         string `json:"why,omitempty"`
	// While draining: the oldest task the solo waits for, and its job.
	OldestStartMS int64 `json:"oldest_start_ms,omitempty"`
	OldestJob     int   `json:"oldest_job,omitempty"`
	drainInfo

	// A partitioned solo: the CPUs it reserves, the CPUs and budget left to
	// everyone else, and how many running tasks were moved off its CPUs.
	CPUs         string `json:"cpus,omitempty"`
	OthersCPUs   string `json:"others_cpus,omitempty"`
	OthersBudget *int   `json:"others_budget,omitempty"`
	Moved        int    `json:"moved_tasks,omitempty"`
	// A solo given --on that still has the whole pool, and why.
	Requested string `json:"requested_cpus,omitempty"`
	HostWide  string `json:"host_wide,omitempty"`
}

// What a draining solo waits for, worst case. A task's limit is its run -t,
// counted from its own start. One task without a limit leaves no bound.
type drainInfo struct {
	OldestLabel     string `json:"oldest_label,omitempty"`
	OldestTimeoutMS int64  `json:"oldest_timeout_ms,omitempty"`
	WaitUpToMS      *int64 `json:"wait_up_to_ms,omitempty"`
	NoLimit         int    `json:"no_limit_tasks,omitempty"`
	NoLimitJob      int    `json:"no_limit_job,omitempty"` // the oldest such task's job
	Wait            string `json:"wait,omitempty"`         // the same as the submit-time warning
}

func (s *server) soloStatus() *soloView {
	j := s.pool.Solo()
	if j == nil {
		return nil
	}
	drain := s.pool.Draining(j)
	v := &soloView{ID: j.ID, Label: j.Label, Name: j.Name, State: "active", Draining: len(drain)}
	if b := s.jobs[j]; b != nil {
		v.Why = b.client.Why
		if b.hostWide != "" {
			v.Requested, v.HostWide = b.client.Reserve, b.hostWide
		}
	}
	now := time.Now()
	if ends := s.pool.InterludeEnds(now); !ends.IsZero() {
		v.State, v.InterludeMS, v.Turns, v.Draining = "waiting", max(1, ends.Sub(now).Milliseconds()), s.pool.Turns(), 0
		return v
	}
	if n := s.pool.Turns(); n > 0 {
		v.State, v.Turns, v.Draining = "waiting", n, 0
		return v
	}
	if r := s.pool.Reserved(); r != nil {
		v.CPUs = r.String()
		others := s.pool.Budget - s.pool.ReservedBudget()
		v.OthersBudget = &others
		if s.part.cpus.Equal(r) {
			v.OthersCPUs = s.part.base.Minus(r).String()
		}
		v.Moved = s.movedTasks()
	}
	if j.Cancelled {
		v.State = "ending"
	} else if v.Draining > 0 {
		v.State = "draining"
		v.OldestStartMS, v.OldestJob = drain[0].Started.UnixMilli(), drain[0].Job.ID
		v.drainInfo = s.drainInfo(drain, v.CPUs, now)
	}
	return v
}

func (s *server) timeout(t *pool.Task) time.Duration {
	if b := s.jobs[t.Job]; b != nil {
		return b.client.Timeout
	}
	return 0
}

// drainInfo expects tasks oldest first, as pool.Draining returns them.
func (s *server) drainInfo(tasks []*pool.Task, cpus string, now time.Time) drainInfo {
	oldest := tasks[0]
	d := drainInfo{OldestLabel: oldest.Job.Label, OldestTimeoutMS: s.timeout(oldest).Milliseconds()}
	var bound time.Duration
	var unlimited *pool.Task
	for _, t := range tasks {
		limit := s.timeout(t)
		if limit == 0 {
			if d.NoLimit++; unlimited == nil {
				unlimited, d.NoLimitJob = t, t.Job.ID
			}
		} else {
			bound = max(bound, limit-now.Sub(t.Started))
		}
	}
	if d.NoLimit == 0 {
		ms := bound.Milliseconds()
		d.WaitUpToMS = &ms
	}
	where := ""
	if cpus != "" {
		where = " on CPUs " + cpus
	}
	d.Wait = fmt.Sprintf("solo waits for %s%s; oldest is %s run %d, running %s", count(len(tasks), "running task"), where,
		oldest.Job.Label, oldest.Job.ID, minutes(now.Sub(oldest.Started)))
	switch limit := s.timeout(oldest); {
	case limit == 0:
		d.Wait += ", no time limit"
	case d.NoLimit == 1:
		d.Wait += fmt.Sprintf(", limit %s (no bound: %s run %d has no time limit)", minutes(limit),
			unlimited.Job.Label, unlimited.Job.ID)
	case d.NoLimit > 1:
		d.Wait += fmt.Sprintf(", limit %s (no bound: %d tasks have no time limit, the oldest %s run %d)", minutes(limit),
			d.NoLimit, unlimited.Job.Label, unlimited.Job.ID)
	default:
		d.Wait += fmt.Sprintf(", limit %s (may wait up to %s)", minutes(limit), upTo(bound))
	}
	return d
}

// soloWarning is printed once, at submission, when a new solo must wait for
// running work before its first start.
func (s *server) soloWarning(j *pool.Job, now time.Time) string {
	switch owner := s.pool.Solo(); {
	case !j.Solo || j.Prerequisite() != nil || owner == nil:
		return ""
	case owner != j:
		return fmt.Sprintf("solo waits behind SOLO job %d (%s)", owner.ID, owner.Label)
	case s.pool.Turns() > 0 || !s.pool.InterludeEnds(now).IsZero():
		return "" // notifySolo says why it waits
	}
	drain := s.pool.Draining(j)
	if len(drain) == 0 {
		return ""
	}
	return s.drainInfo(drain, s.pool.Reserved().String(), now).Wait
}

func count(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	return fmt.Sprintf("%d %ss", n, noun)
}

// Ages and limits in whole minutes, as -t is usually given.
func minutes(d time.Duration) string {
	if d < time.Minute {
		return fmt.Sprintf("%ds", int(max(0, d.Seconds())))
	}
	return fmt.Sprintf("%dm", int(d.Minutes()))
}

// A worst case rounds up.
func upTo(d time.Duration) string {
	if d < time.Minute {
		return fmt.Sprintf("%ds", int(max(0, (d+time.Second-1)/time.Second)))
	}
	m := int((d + time.Minute - 1) / time.Minute)
	if m < 60 {
		return fmt.Sprintf("%dm", m)
	}
	if m%60 == 0 {
		return fmt.Sprintf("%dh", m/60)
	}
	return fmt.Sprintf("%dh%dm", m/60, m%60)
}

// The SOLO lines keep their v0.4 words ("SOLO job N", "Only this job")
// through v0.5.x: harnesses match them.
func (v *soloView) title() string {
	title := fmt.Sprintf("SOLO job %d (%s)", v.ID, v.Label)
	switch {
	case v.CPUs != "":
		title += " on CPUs " + v.CPUs
	case v.Requested != "":
		title += fmt.Sprintf(" on all CPUs (--on %s %s)", v.Requested, v.HostWide)
	}
	if v.Why != "" {
		title += " [" + v.Why + "]"
	}
	return title
}

// named ends a solo line with the run's --name, after the state, so a
// harness matching "SOLO job N (JOB) <state>" still matches.
func (v *soloView) named(line string) string {
	if v.Name == "" {
		return line
	}
	return fmt.Sprintf("%s Name: %q.", line, v.Name)
}

func (v *soloView) message() string { return v.named(v.state()) }

func (v *soloView) state() string {
	elsewhere := " Other jobs keep running"
	if v.OthersCPUs != "" {
		elsewhere += " on CPUs " + v.OthersCPUs
	}
	elsewhere += "."
	switch {
	case v.InterludeMS > 0:
		return fmt.Sprintf("%s waits for the interlude (%s left) so other work can run.", v.title(), v.left())
	case v.State == "waiting":
		return fmt.Sprintf("%s waiting. Remaining ordinary starts before draining: %d.", v.title(), v.Turns)
	case v.State == "draining" && v.CPUs != "":
		return fmt.Sprintf("%s draining. Waiting for %s that cannot leave those CPUs.%s", v.title(), count(v.Draining, "running task"), elsewhere)
	case v.State == "draining" && v.Draining == 1:
		return v.title() + " draining. New starts paused until the last running task finishes."
	case v.State == "draining":
		return fmt.Sprintf("%s draining. New starts paused until %d running tasks finish.", v.title(), v.Draining)
	case v.State == "ending":
		return v.title() + " ending. Waiting for its tasks to exit."
	case v.CPUs != "":
		return v.title() + " active. Only this job may start tasks on those CPUs." + elsewhere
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
			notice = prev.named(prev.title() + " ended. Normal scheduling resumed.")
		case prev != nil && prev.ID == next.ID && prev.phase() == next.phase():
			continue
		case next.ID != j.ID && j.Waiting() == 0:
			continue
		case next.CPUs != "" && next.ID != j.ID && prev == nil && !j.Pinned.Overlaps(s.pool.Reserved()):
			// A partitioned solo does not hold this job back.
			continue
		default:
			notice = next.message()
		}
		b.solo = next
		b.client.out <- reply{More: true, Notice: notice}
	}
}

// phase is the solo's state, with the interlude told apart from the
// ordinary turns, which share "waiting" on the wire.
func (v *soloView) phase() string {
	if v.InterludeMS > 0 {
		return "interlude"
	}
	return v.State
}

// left is the time left in the interlude, to the second.
func (v *soloView) left() string {
	return (time.Duration(v.InterludeMS) * time.Millisecond).Round(time.Second).String()
}
