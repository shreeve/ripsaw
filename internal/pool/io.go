package pool

import "time"

// Disk pacing can postpone another launch, never an existing process.
// Limit a matching label to one new start per second during sustained
// pressure. A missing, stale or reset sensor cannot renew a hold.
const (
	DiskTrial  = time.Second
	DiskExpiry = 1250 * time.Millisecond
	DiskWait   = "disk I/O"
)

type pace struct {
	members     int
	since, next time.Time
}

// ObserveIO takes only live attempts independently matched to a stall.
// A changed direction, different contributor or gap restarts confirmation.
// Nil means no evidence. No pressure state is carried by an idle pool.
func (p *Pool) ObserveIO(at time.Time, active map[*Task]string) {
	p.AdvanceIO(at)
	for _, group := range p.paced {
		group.members = 0
	}
	for task := range p.Live {
		direction := active[task]
		task.paced = !task.Job.Solo && direction != "" && task.ioLast == direction
		task.ioLast = direction
		if !task.paced {
			continue
		}
		label := task.Job.Label
		if p.paced == nil {
			p.paced = make(map[string]*pace)
		}
		group := p.paced[label]
		if group == nil {
			group = &pace{since: at, next: at.Add(DiskTrial)}
			p.paced[label] = group
		}
		group.members++
	}
	for label, group := range p.paced {
		if group.members == 0 {
			delete(p.paced, label)
		}
	}
	p.ioExpires = time.Time{}
	if len(active) > 0 {
		p.ioExpires = at.Add(DiskExpiry)
	}
}

// AdvanceIO is driven by the scheduling clock even if the I/O reader hangs.
// It never depends on a status query or on the writer finishing.
func (p *Pool) AdvanceIO(now time.Time) {
	if !p.ioExpires.IsZero() && !now.Before(p.ioExpires) {
		p.ioExpires = time.Time{}
		p.paced = nil
		for t := range p.Live {
			t.ioLast = ""
			t.paced = false
		}
	}
	for _, g := range p.paced {
		if !now.Before(g.next) {
			g.next = time.Time{}
		}
	}
}

func (p *Pool) releaseIO(t *Task) {
	if t.paced {
		group := p.paced[t.Job.Label]
		group.members--
		if group.members == 0 {
			delete(p.paced, t.Job.Label)
		}
	}
	if len(p.Live) == 0 {
		p.ioExpires = time.Time{}
		p.paced = nil
	}
}

func (p *Pool) IOPacing(t *Task) (since, next time.Time) {
	if t.paced {
		if g := p.paced[t.Job.Label]; g != nil {
			return g.since, g.next
		}
	}
	return time.Time{}, time.Time{}
}
