package main

import (
	"cmp"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/shreeve/ripsaw/internal/pool"
)

// held is why the run cannot start another task now, as status names it,
// empty with none waiting or nothing in its way.
func (s *server) held(j *pool.Job) string {
	if j.Waiting() == 0 {
		return ""
	}
	return cmp.Or(s.pool.JobBlocked(j), s.pool.Blocked())
}

// trackWaits adds the time since the last call to what each waiting run is
// held for, so history can say afterwards what a run waited for. Status
// shows it only while it lasts: Rig's stall on burst on 2026-12-22 was over
// before anyone looked. A wait that starts and ends between two calls goes
// unseen.
func (s *server) trackWaits(now time.Time) {
	since := s.waitsAt
	s.waitsAt = now
	if since.IsZero() {
		return
	}
	var turns *turnBook
	for i, j := range s.pool.Jobs {
		if i == 0 {
			turns = s.turns()
		}
		b, why := s.jobs[j], s.held(j)
		if b == nil || why == "" {
			continue
		}
		why, _ = turns.hold(j, why)
		if b.waits == nil {
			b.waits = make(map[string]time.Duration)
		}
		b.waits[waitReason(why)] += max(0, min(now.Sub(since), now.Sub(time.UnixMilli(b.submittedMS))))
	}
}

// waitReason is status's reason without the run it names: a run can wait
// for many others, and one line of history must stay short.
func waitReason(held string) string {
	switch {
	case strings.HasPrefix(held, "after job "):
		return "after another run"
	case strings.HasPrefix(held, "solo job "):
		return "a solo run"
	}
	return heldText(held)
}

func waitsMS(waits map[string]time.Duration) map[string]int64 {
	if len(waits) == 0 {
		return nil
	}
	out := make(map[string]int64, len(waits))
	for why, d := range waits {
		out[why] = d.Milliseconds()
	}
	return out
}

// waitsText lists the reasons, longest first: "memory turn 2m10s, cpu 4s".
func waitsText(waits map[string]int64) string {
	why := slices.SortedFunc(maps.Keys(waits), func(a, b string) int {
		return cmp.Or(cmp.Compare(waits[b], waits[a]), cmp.Compare(a, b))
	})
	for i, w := range why {
		why[i] = fmt.Sprintf("%s %s", w, (time.Duration(waits[w]) * time.Millisecond).Round(time.Second))
	}
	return strings.Join(why, ", ")
}
