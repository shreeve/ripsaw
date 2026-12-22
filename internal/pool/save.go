package pool

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/shreeve/ripsaw/internal/cpuset"
)

// Saved is the whole admission state, for an update handover that replaces
// the program image while jobs are queued and tasks are running. Disk
// evidence is left out: it expires within 1,250 ms and a fresh reading
// must establish it again.
type Saved struct {
	NextID     int             `json:"next_id"`
	Jobs       []SavedJob      `json:"jobs"`
	Tasks      []SavedTask     `json:"tasks"`
	Projects   []SavedProject  `json:"projects"`
	Solo       int             `json:"solo,omitempty"`         // job ID of the barrier owner
	Limits     map[string]int  `json:"label_limits,omitempty"` // standing set --label limits
	Idle       [2]float64      `json:"idle"`
	IdleKnown  bool            `json:"idle_known,omitempty"`
	LastSample time.Time       `json:"last_sample"`
	PoolAfter  time.Time       `json:"pool_after"` // end of the rest after memory pressure
	Pressed    bool            `json:"pressed,omitempty"`
	PassSince  time.Time       `json:"pass_since"`         // when tasks began to pass the memory queue
	Standing   *Standing       `json:"standing,omitempty"` // absent from pools before v0.5.0
	Interlude  *SavedInterlude `json:"interlude,omitempty"`
}

// SavedInterlude is an interlude between solos: pending until the next
// dispatch after the release, then open until Ends.
type SavedInterlude struct {
	Pending bool      `json:"pending,omitempty"`
	Began   time.Time `json:"began"`
	Ends    time.Time `json:"ends"`
}

type SavedJob struct {
	Spec
	ID        int            `json:"id"`
	Running   int            `json:"running"`
	Done      int            `json:"done"`
	Failed    int            `json:"failed"`
	Retried   int            `json:"retried"`
	Cancelled bool           `json:"cancelled,omitempty"`
	Next      int            `json:"next"`
	Retry     []SavedAttempt `json:"retry,omitempty"`
	Service   float64        `json:"service"`
	Warm      bool           `json:"warm,omitempty"`
	Turn      bool           `json:"turn,omitempty"` // owed an ordinary start after a solo
	Dropped   int            `json:"dropped,omitempty"`
	HandedOff int            `json:"handed_off,omitempty"`   // left out by set --run --last
	Peak      uint64         `json:"memory_peak,omitempty"`  // largest memory peak of any task
	Peaks     []uint64       `json:"memory_peaks,omitempty"` // recent tasks' peaks, oldest first
	Own       []uint64       `json:"own_peaks,omitempty"`    // recent clean tasks' peaks, oldest first
	Strict    bool           `json:"strict,omitempty"`       // lost the memory turn as too large
	Trimmed   bool           `json:"trimmed,omitempty"`
	Asked     int            `json:"asked_weight,omitempty"`
	Began     time.Time      `json:"began"`           // its first start
	Waits     []int          `json:"waits,omitempty"` // prerequisites still outstanding
	// The server's own placement, never read from a client.
	Reserved cpuset.Set `json:"reserved,omitempty"`
	Pinned   cpuset.Set `json:"pinned,omitempty"`
}

type SavedAttempt struct {
	Index int `json:"index"`
	Try   int `json:"try"`
}

type SavedTask struct {
	Job             int           `json:"job"`
	Index           int           `json:"index"`
	Try             int           `json:"try"`
	Started         time.Time     `json:"started"`
	CPU             time.Duration `json:"cpu"`
	Rate            float64       `json:"rate"`
	Previous        float64       `json:"previous"`
	Pending         bool          `json:"pending,omitempty"`
	PreviousPending bool          `json:"previous_pending,omitempty"`
	Misses          int           `json:"misses,omitempty"`
	Quiet           int           `json:"quiet,omitempty"`
	Wide            bool          `json:"wide,omitempty"`
	LastRead        time.Time     `json:"last_read"`
	Away            bool          `json:"away,omitempty"`
	Peak            uint64        `json:"memory_peak,omitempty"` // absent from pools before v0.5.0
	Passed          bool          `json:"passed,omitempty"`
}

type SavedProject struct {
	Name    string  `json:"name"`
	Service float64 `json:"service"`
	Weight  int     `json:"weight"`
	Asked   int     `json:"asked_weight,omitempty"`
}

// Save copies the state in queue order. Live tasks follow the order of
// the tasks argument so the caller can pair them with its own records.
func (p *Pool) Save(tasks []*Task) Saved {
	changed := p.changed
	standing := p.Standing()
	p.changed = changed
	s := Saved{NextID: p.nextID, Idle: p.idle, IdleKnown: p.idleKnown, LastSample: p.lastSample, PoolAfter: p.poolAfter, Pressed: p.pressed, PassSince: p.passSince, Limits: p.StandingLimits(), Standing: &standing}
	for _, j := range p.Jobs {
		v := SavedJob{Spec: j.Spec, ID: j.ID, Running: j.Running, Done: j.Done, Failed: j.Failed, Retried: j.Retried,
			Cancelled: j.Cancelled, Next: j.next, Service: j.service, Warm: j.warm, Turn: p.turn[j],
			Dropped: j.Dropped, HandedOff: j.HandedOff, Peak: j.peaks.top, Peaks: j.peaks.list(), Own: slices.Clone(j.own.list), Strict: j.strict, Trimmed: j.trimmed, Asked: j.Asked, Began: j.began, Waits: j.AfterIDs(), Reserved: j.Reserve, Pinned: j.Pinned}
		for _, a := range j.retry {
			v.Retry = append(v.Retry, SavedAttempt(a))
		}
		s.Jobs = append(s.Jobs, v)
	}
	for _, t := range tasks {
		s.Tasks = append(s.Tasks, SavedTask{Job: t.Job.ID, Index: t.Index, Try: t.Try, Started: t.Started, CPU: t.CPU,
			Rate: t.Rate, Previous: t.previous, Pending: t.Pending, PreviousPending: t.previousPending,
			Misses: t.Misses, Quiet: t.quietSamples, Wide: t.wide, LastRead: t.lastRead, Away: t.Away, Peak: t.Peak, Passed: t.passed})
	}
	for name, pr := range p.projects {
		s.Projects = append(s.Projects, SavedProject{Name: name, Service: pr.service, Weight: pr.weight, Asked: pr.asked})
	}
	if p.solo != nil {
		s.Solo = p.solo.ID
	}
	if g := p.gap; g.open() {
		s.Interlude = &SavedInterlude{g.pending, g.began, g.ends}
	}
	return s
}

// Restore loads a saved state into a new pool with its own settings. It
// returns the jobs by ID and the live tasks in saved order. Each restored
// task takes its next reading as a new baseline: a meter that starts
// mid-task cannot see corrections the previous one carried. Until then
// its last two rates keep the charge continuous.
func (p *Pool) Restore(s Saved) (map[int]*Job, []*Task, error) {
	if len(p.Jobs) != 0 || len(p.Live) != 0 {
		return nil, nil, errors.New("restore needs an empty pool")
	}
	p.nextID = max(p.nextID, s.NextID)
	if s.Standing != nil {
		if err := p.SetStanding(*s.Standing); err != nil {
			return nil, nil, err
		}
	}
	p.idle, p.idleKnown, p.lastSample = s.Idle, s.IdleKnown, s.LastSample
	p.clock, p.poolAfter, p.pressed, p.passSince = s.LastSample, s.PoolAfter, s.Pressed, s.PassSince
	for _, v := range s.Projects {
		p.projects[v.Name] = &project{service: v.Service, weight: max(1, v.Weight), asked: asked(v.Asked, v.Weight)}
	}
	for label, n := range s.Limits {
		if n <= 0 {
			return nil, nil, fmt.Errorf("invalid job limit %d for %q", n, label)
		}
	}
	p.standing = maps.Clone(s.Limits)
	jobs := make(map[int]*Job, len(s.Jobs))
	for _, v := range s.Jobs {
		if v.ID <= 0 || v.ID > p.nextID || jobs[v.ID] != nil || v.Count < 1 || v.Next < 0 || v.Next > v.Count {
			return nil, nil, fmt.Errorf("invalid saved run %d", v.ID)
		}
		pr := p.projects[v.Project]
		if pr == nil {
			pr = &project{weight: max(1, v.Weight), asked: asked(v.Asked, v.Weight)}
			p.projects[v.Project] = pr
		}
		pr.refs++
		j := &Job{Spec: v.Spec, ID: v.ID, Asked: asked(v.Asked, v.Weight), began: v.Began, Done: v.Done, Failed: v.Failed, Retried: v.Retried, Cancelled: v.Cancelled,
			next: v.Next, service: v.Service, project: pr, warm: v.Warm, Dropped: v.Dropped, HandedOff: v.HandedOff, trimmed: v.Trimmed, label: p.profile(v.Label)}
		for _, peak := range v.Peaks[max(0, len(v.Peaks)-peakWindow):] {
			j.peaks.add(peak)
		}
		j.peaks.top = max(j.peaks.top, v.Peak)
		j.strict = v.Strict
		for _, peak := range v.Own {
			j.own.add(min(peak, MaxMemoryNeed))
		}
		j.Reserve, j.Pinned = v.Reserved, v.Pinned
		// Prerequisites come earlier in the queue. One that has finished
		// is no longer saved and needs no wait.
		for _, id := range v.Waits {
			k := jobs[id]
			if k == nil {
				return nil, nil, fmt.Errorf("run %d waits for run %d, which is not queued before it", v.ID, id)
			}
			j.after = append(j.after, k)
		}
		for _, a := range v.Retry {
			j.retry = append(j.retry, attempt(a))
		}
		jobs[v.ID] = j
		p.Jobs = append(p.Jobs, j)
		p.includeLimit(j)
		if v.Turn {
			if p.turn == nil {
				p.turn = make(map[*Job]bool)
			}
			p.turn[j] = true
		}
	}
	if g := s.Interlude; g != nil {
		p.gap = interlude{g.Pending, g.Began, g.Ends}
	}
	if s.Solo != 0 {
		if p.solo = jobs[s.Solo]; p.solo == nil {
			return nil, nil, fmt.Errorf("solo job %d missing", s.Solo)
		}
	}
	tasks := make([]*Task, 0, len(s.Tasks))
	for _, v := range s.Tasks {
		j := jobs[v.Job]
		if j == nil || v.Index < 1 || v.Index > j.Count || v.Try < 1 {
			return nil, nil, fmt.Errorf("invalid saved task of run %d", v.Job)
		}
		t := &Task{attempt: attempt{v.Index, v.Try}, Job: j, Started: v.Started, CPU: v.CPU, Rate: v.Rate,
			Pending: v.Pending, Misses: v.Misses, previous: v.Previous, previousPending: v.PreviousPending,
			quietSamples: v.Quiet, wide: v.Wide, lastRead: v.LastRead, rebase: true, handed: true, Away: v.Away,
			Peak: min(v.Peak, MaxMemoryNeed), partial: v.Peak == 0, passed: v.Passed}
		p.Live[t] = struct{}{}
		j.Running++
		if t.Pending {
			j.pending++
		}
		if t.wide {
			j.wide++
		}
		tasks = append(tasks, t)
	}
	for _, v := range s.Jobs {
		if j := jobs[v.ID]; j.Running != v.Running {
			return nil, nil, fmt.Errorf("run %d has %d saved tasks, expected %d", v.ID, j.Running, v.Running)
		}
	}
	// A pool before v0.5.0 knew no --max-weight, and a project's weight
	// changes otherwise only once it has nothing outstanding: Emdb, always
	// submitting at 60, would keep 60 for good (v0.5.0 review).
	for name, pr := range p.projects {
		p.reweigh(name, pr)
	}
	return jobs, tasks, nil
}

// asked is a saved request, or for a pool before v0.5.0 the weight in force.
func asked(request, weight int) int {
	if request > 0 {
		return request
	}
	return max(1, weight)
}
