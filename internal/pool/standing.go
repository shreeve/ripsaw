package pool

import (
	"cmp"
	"errors"
	"fmt"
	"maps"
	"math"
	"slices"
)

// Standing is what the pool keeps across restarts, in a file beside its
// socket, and across handovers: the weight, solo gap and set --job limit
// settings, and what each label's tasks used.
type Standing struct {
	MaxWeight int            `json:"max_weight,omitempty"`   // zero for the default
	SoloGap   *int           `json:"solo_gap_pct,omitempty"` // absent for the default
	Weights   map[string]int `json:"project_weights,omitempty"`
	Limits    map[string]int `json:"label_limits,omitempty"` // set --job, absent before v0.5.5
	Memory    []LabelPeaks   `json:"memory,omitempty"`       // least recently used first
	CPU       []LabelCPU     `json:"cpu,omitempty"`          // least recently used first
}

// LabelCPU are the average CPUs of a label's recent clean tasks, and their
// run times in seconds, each oldest first. A task shorter than a sample
// period has only a run time.
type LabelCPU struct {
	Label string    `json:"label"`
	CPUs  []float64 `json:"cpus"`
	Walls []float64 `json:"walls,omitempty"` // absent before v0.5.4
}

// LabelPeaks are a label's recent task peaks in bytes, oldest first, and
// the hard limit each ran under, zero for none.
type LabelPeaks struct {
	Label string   `json:"label"`
	Peaks []uint64 `json:"peaks"`
	Caps  []uint64 `json:"caps"`
	// Needs are the runs' declared needs; absent in early v0.5.0 files,
	// whose peaks then teach only runs that declare no need.
	Needs []uint64 `json:"needs,omitempty"`
}

// Standing copies the standing state and clears Changed.
func (p *Pool) Standing() Standing {
	p.changed = false
	gap := p.soloGap
	s := Standing{MaxWeight: p.maxWeight, SoloGap: &gap, Weights: p.ProjectWeights(), Limits: p.StandingLimits()}
	for label, w := range p.profiles {
		if len(w.ring) > 0 {
			v := LabelPeaks{Label: label}
			for _, x := range w.list() {
				v.Peaks, v.Caps, v.Needs = append(v.Peaks, x.peak), append(v.Caps, x.cap), append(v.Needs, x.need)
			}
			s.Memory = append(s.Memory, v)
		}
		if len(w.cpus.ring)+len(w.walls.ring) > 0 {
			s.CPU = append(s.CPU, LabelCPU{Label: label, CPUs: w.cpus.list(), Walls: w.walls.list()})
		}
	}
	slices.SortFunc(s.Memory, func(a, b LabelPeaks) int {
		return cmp.Compare(p.profiles[a.Label].used, p.profiles[b.Label].used)
	})
	slices.SortFunc(s.CPU, func(a, b LabelCPU) int {
		return cmp.Compare(p.profiles[a.Label].used, p.profiles[b.Label].used)
	})
	return s
}

// Changed reports whether the standing state changed since it was read.
func (p *Pool) Changed() bool { return p.changed }

// SetStanding loads a standing state into a pool with no jobs. An invalid
// value is left out, its default applies, and the error names it; every
// valid value still applies. A label's peaks without their hard limits come
// from a v0.5.0 build that learned from failed tasks too, and are dropped.
func (p *Pool) SetStanding(s Standing) error {
	if len(p.Jobs) != 0 {
		return fmt.Errorf("standing state needs an empty pool")
	}
	var bad []error
	p.maxWeight = DefaultMaxWeight
	if s.MaxWeight < 0 || s.MaxWeight > WeightLimit {
		bad = append(bad, fmt.Errorf("invalid weight limit %d", s.MaxWeight))
	} else {
		p.maxWeight = cmp.Or(s.MaxWeight, DefaultMaxWeight)
	}
	p.soloGap = DefaultSoloGap
	if g := s.SoloGap; g != nil && (*g < 0 || *g > MaxSoloGap) {
		bad = append(bad, fmt.Errorf("invalid solo gap %d%%", *g))
	} else if g != nil {
		p.soloGap = *g
	}
	p.weights = nil
	for _, name := range slices.Sorted(maps.Keys(s.Weights)) {
		if w := s.Weights[name]; w < 1 || w > WeightLimit {
			bad = append(bad, fmt.Errorf("invalid weight %d for project %q", w, name))
		} else {
			if p.weights == nil {
				p.weights = make(map[string]int)
			}
			p.weights[name] = w
		}
	}
	p.standing = nil
	for _, name := range slices.Sorted(maps.Keys(s.Limits)) {
		if n := s.Limits[name]; n < 1 || name == "" {
			bad = append(bad, fmt.Errorf("invalid limit %d for job %q", n, name))
		} else {
			if p.standing == nil {
				p.standing = make(map[string]int)
			}
			p.standing[name] = n
		}
	}
	clear(p.profiles)
	for _, v := range s.Memory[max(0, len(s.Memory)-maxProfiles):] {
		if len(v.Caps) == 0 {
			continue
		}
		if len(v.Caps) != len(v.Peaks) {
			bad = append(bad, fmt.Errorf("%d memory peaks with %d limits for %q", len(v.Peaks), len(v.Caps), v.Label))
			continue
		}
		if len(v.Needs) != 0 && len(v.Needs) != len(v.Peaks) {
			bad = append(bad, fmt.Errorf("%d memory peaks with %d needs for %q", len(v.Peaks), len(v.Needs), v.Label))
			continue
		}
		var keep []sample
		for i, peak := range v.Peaks {
			var need uint64
			if len(v.Needs) != 0 {
				need = v.Needs[i]
			}
			if peak > MaxMemoryNeed || v.Caps[i] > MaxMemoryNeed || need > MaxMemoryNeed {
				bad = append(bad, fmt.Errorf("invalid memory peak %d (limit %d) for %q", peak, v.Caps[i], v.Label))
				continue
			}
			keep = append(keep, sample{peak, v.Caps[i], need})
		}
		if len(keep) == 0 {
			continue
		}
		w := p.profile(v.Label)
		for _, x := range keep[max(0, len(keep)-peakWindow):] {
			w.add(x)
		}
		p.seq++
		w.used = p.seq
	}
	for _, v := range s.CPU[max(0, len(s.CPU)-maxProfiles):] {
		var keep []float64
		for _, c := range v.CPUs {
			if math.IsNaN(c) || c < 0 || c > MaxCPURate {
				bad = append(bad, fmt.Errorf("invalid CPU average %v for %q", c, v.Label))
				continue
			}
			keep = append(keep, c)
		}
		var walls []float64
		for _, c := range v.Walls {
			if math.IsNaN(c) || math.IsInf(c, 0) || c < 0 {
				bad = append(bad, fmt.Errorf("invalid run time %v for %q", c, v.Label))
				continue
			}
			walls = append(walls, c)
		}
		if len(keep)+len(walls) == 0 {
			continue
		}
		w := p.profile(v.Label)
		for _, c := range keep[max(0, len(keep)-peakWindow):] {
			w.cpus.add(c)
		}
		for _, c := range walls[max(0, len(walls)-peakWindow):] {
			w.walls.add(c)
		}
		p.seq++
		w.used = max(w.used, p.seq)
	}
	return errors.Join(bad...)
}
