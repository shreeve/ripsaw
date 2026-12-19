package pool

import (
	"cmp"
	"fmt"
	"maps"
	"slices"
)

// Standing is what the pool keeps across restarts, in a file beside its
// socket, and across handovers: the weight and solo gap settings, and what
// each label's tasks used.
type Standing struct {
	MaxWeight int            `json:"max_weight,omitempty"`   // zero for the default
	SoloGap   *int           `json:"solo_gap_pct,omitempty"` // absent for the default
	Weights   map[string]int `json:"project_weights,omitempty"`
	Memory    []LabelPeaks   `json:"memory,omitempty"` // least recently used first
}

// LabelPeaks are a label's recent task peaks in bytes, oldest first.
type LabelPeaks struct {
	Label string   `json:"label"`
	Peaks []uint64 `json:"peaks"`
}

// Standing copies the standing state and clears Changed.
func (p *Pool) Standing() Standing {
	p.changed = false
	gap := p.soloGap
	s := Standing{MaxWeight: p.maxWeight, SoloGap: &gap, Weights: p.ProjectWeights()}
	for label, w := range p.profiles {
		if len(w.ring) > 0 {
			s.Memory = append(s.Memory, LabelPeaks{label, w.list()})
		}
	}
	slices.SortFunc(s.Memory, func(a, b LabelPeaks) int {
		return cmp.Compare(p.profiles[a.Label].used, p.profiles[b.Label].used)
	})
	return s
}

// Changed reports whether the standing state changed since it was read.
func (p *Pool) Changed() bool { return p.changed }

// SetStanding loads a standing state into a pool with no jobs.
func (p *Pool) SetStanding(s Standing) error {
	if len(p.Jobs) != 0 {
		return fmt.Errorf("standing state needs an empty pool")
	}
	if s.MaxWeight < 0 || s.MaxWeight > WeightLimit {
		return fmt.Errorf("invalid weight limit %d", s.MaxWeight)
	}
	for name, w := range s.Weights {
		if w < 1 || w > WeightLimit {
			return fmt.Errorf("invalid weight %d for project %q", w, name)
		}
	}
	if g := s.SoloGap; g != nil && (*g < 0 || *g > MaxSoloGap) {
		return fmt.Errorf("invalid solo gap %d%%", *g)
	}
	p.soloGap = DefaultSoloGap
	if s.SoloGap != nil {
		p.soloGap = *s.SoloGap
	}
	p.maxWeight = cmp.Or(s.MaxWeight, DefaultMaxWeight)
	p.weights = maps.Clone(s.Weights)
	clear(p.profiles)
	for _, v := range s.Memory[max(0, len(s.Memory)-maxProfiles):] {
		w := p.profile(v.Label)
		for _, peak := range v.Peaks[max(0, len(v.Peaks)-peakWindow):] {
			if peak > MaxMemoryNeed {
				return fmt.Errorf("invalid memory peak %d for %q", peak, v.Label)
			}
			w.add(peak)
		}
		p.seq++
		w.used = p.seq
	}
	return nil
}
