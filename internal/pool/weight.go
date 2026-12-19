package pool

import "maps"

// Project weights. A project's weight divides its recent CPU service when
// the pool picks the next start (less). A submission asks for one with run
// --weight, clamped to the pool's --max-weight, and a new batch sets it
// only when the project has nothing outstanding. A standing weight from
// set --project beats any request and applies at once, even with jobs
// outstanding.

// DefaultMaxWeight bounds a submitted --weight until the host owner sets
// another limit, so no submitter can take most of the host by asking.
const DefaultMaxWeight = 4

// WeightLimit bounds every weight, as the cgroup cpu.weight does.
const WeightLimit = 10000

// weightFor is the weight a project gets: its standing weight, else the
// request clamped to the limit.
func (p *Pool) weightFor(name string, asked int) int {
	if w := p.weights[name]; w > 0 {
		return w
	}
	return min(asked, p.maxWeight)
}

// reweigh applies a project's weight in place. Its service is rescaled as
// for a new batch, so its place in line holds: it neither jumps ahead nor
// stalls, and later starts follow the new weight.
func (p *Pool) reweigh(name string, pr *project) {
	w := p.weightFor(name, pr.asked)
	if w == pr.weight {
		return
	}
	pr.service *= float64(w) / float64(pr.weight)
	pr.weight = w
	for _, j := range p.Jobs {
		if j.project == pr {
			j.Weight = w
		}
	}
}

// SetProjectWeight sets a standing weight for the project (set --project
// --weight), or with zero returns the weight to its submissions. It
// applies at once and reports how many jobs the project has outstanding.
func (p *Pool) SetProjectWeight(name string, n int) int {
	if n == 0 {
		delete(p.weights, name)
	} else {
		if p.weights == nil {
			p.weights = make(map[string]int)
		}
		p.weights[name] = n
	}
	p.changed = true
	pr := p.projects[name]
	if pr == nil {
		return 0
	}
	p.reweigh(name, pr)
	p.chooseFirstHeld()
	return pr.refs
}

// SetMaxWeight changes the limit on submitted weights (set --max-weight).
// Projects without a standing weight follow it at once.
func (p *Pool) SetMaxWeight(n int) {
	p.maxWeight = n
	p.changed = true
	for name, pr := range p.projects {
		p.reweigh(name, pr)
	}
	p.chooseFirstHeld()
}

// MaxWeight is the limit on submitted weights.
func (p *Pool) MaxWeight() int { return p.maxWeight }

// ProjectWeights are the standing weights by project.
func (p *Pool) ProjectWeights() map[string]int { return maps.Clone(p.weights) }
