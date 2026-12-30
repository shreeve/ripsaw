package meter

import "time"

// Self time and time inherited from waited-for children are different
// counters. Only the latter can include work we saw in another process.
type usage struct {
	start          uint64
	self, children time.Duration
	order          int // root first, then the actual order of process reads
}

type family map[int]usage

func (r *Reading) addCPU(root, pid int, u usage) {
	if r.sessions[root] == nil {
		r.sessions[root] = make(family)
	}
	u.order = len(r.sessions[root])
	r.sessions[root][pid] = u
	r.CPU[root] += u.self + u.children
}

// Session tracks one attempt. A worker whose parent exited first may be
// reaped outside its session. Then its time vanishes from the family sum.
// Delegated cgroups have a cumulative counter and bypass this path.
type Session struct {
	last                    family
	total, carried, pending time.Duration
	Rebases                 uint64
}

func (s *Session) Read(r Reading, root int) (time.Duration, bool) {
	gone := departed
	if len(r.unreadable) > 0 {
		gone = func(pid int, start uint64) bool { return r.unreadable[pid] || departed(pid, start) }
	}
	return s.read(root, r.sessions[root], r.CPU[root], gone)
}

// Confirming reports a possible loss of reaped CPU after a member left.
func (s *Session) Confirming() bool { return s.pending > 0 }

// Final counts work between the last scan and Wait. The root's final
// time can include a pending transfer. Only add confirmed losses.
func (s *Session) Final(wait time.Duration) time.Duration {
	return max(s.total, wait+s.carried)
}

func (s *Session) read(root int, now family, sum time.Duration, gone func(int, uint64) bool) (time.Duration, bool) {
	self, ok := now.delta(root, s.last, gone)
	if !ok {
		s.pending = 0 // missing evidence breaks the confirmation pair
		return 0, false
	}
	s.last = now
	return s.reconcile(sum, self)
}

func (s *Session) reconcile(sum, self time.Duration) (time.Duration, bool) {
	// A disappearing child cannot erase work measured directly in its
	// siblings. The family sum can also include short, unseen children.
	reported := sum + s.carried
	s.total = max(reported, s.total+self)

	// A wait between the parent's and child's reads can make one scan
	// short. Leave the first drop to the pool's miss rule. Carry only the
	// deficit still present on the next complete scan. This also handles
	// several workers disappearing on successive ticks.
	short := s.total - reported
	confirmed := min(s.pending, short)
	s.pending = short - confirmed
	if confirmed > 0 {
		s.carried += confirmed
		s.Rebases++
	} else if short > 0 {
		return 0, false
	}
	return s.total, true
}

// delta counts only directly observed work. Never infer an exit from a
// missing PID alone, or compare two processes that reused a PID.
func (now family) delta(root int, old family, gone func(int, uint64) bool) (time.Duration, bool) {
	if now[root].start == 0 || (old != nil && now[root].start != old[root].start) {
		return 0, false
	}
	var self time.Duration
	var lastWait int
	var oldestParent uint64
	for pid, b := range now {
		if b.start == 0 {
			return 0, false
		}
		a := old[pid]
		if a.start != b.start {
			a = usage{}
		}
		// Inherited time may fall: macOS clears it when a process that has
		// collected children calls exec. reconcile carries what was cleared.
		if b.self < a.self {
			return 0, false
		}
		if b.children > a.children && b.order > 1 {
			lastWait = max(lastWait, b.order)
			if oldestParent == 0 || b.start < oldestParent {
				oldestParent = b.start
			}
		}
		self += b.self - a.self
	}
	// A nested parent may have reaped a worker we already read. If a
	// possible child disappeared, the sum may contain its CPU twice.
	// Reject this scan before it changes the baseline or creates a carry.
	// The root is read first and cannot have collected an earlier member.
	if lastWait != 0 {
		for pid, u := range now {
			if pid != root && u.order < lastWait && u.start >= oldestParent &&
				(u.self > 0 || u.children > 0) && gone(pid, u.start) {
				return 0, false
			}
		}
	}
	for pid, a := range old {
		if _, ok := now[pid]; !ok && !gone(pid, a.start) {
			return 0, false
		}
	}
	return self, true
}
