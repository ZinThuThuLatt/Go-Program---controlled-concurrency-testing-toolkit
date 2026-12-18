package ctest

import (
	"fmt"
	"math/rand"
	"slices"
)

// Strategy decides which enabled task runs at each scheduling step.
type Strategy interface {
	Name() string
	// Pick returns one element of enabled (a non-empty, ascending list of task
	// IDs) for the given step.
	Pick(step int, enabled []int) int
}

// --- Random ---------------------------------------------------------------

type random struct{ rng *rand.Rand }

// NewRandom picks uniformly among the enabled tasks at every step.
func NewRandom(seed int64) Strategy { return &random{rand.New(rand.NewSource(seed))} }

func (r *random) Name() string { return "random" }

func (r *random) Pick(_ int, enabled []int) int { return enabled[r.rng.Intn(len(enabled))] }

// --- PCT ------------------------------------------------------------------

// pct is a simplified version of Probabilistic Concurrency Testing
// (Burckhardt et al., ASPLOS 2010). Tasks get random distinct priorities and
// the highest-priority enabled task always runs; at depth-1 randomly chosen
// steps the task that would run has its priority dropped below everyone
// else's. Bugs that need only d ordering constraints are found with
// probability at least 1/(n * k^(d-1)) for n tasks and k steps.
type pct struct {
	rng    *rand.Rand
	depth  int
	prio   map[int]int
	change map[int]int // step -> low priority assigned at that step
}

// NewPCT returns a PCT strategy for bugs of the given depth. estSteps is an
// estimate of the run length used to place the priority change points.
func NewPCT(seed int64, depth, estSteps int) Strategy {
	depth = max(depth, 1)
	estSteps = max(estSteps, 1)
	p := &pct{
		rng:    rand.New(rand.NewSource(seed)),
		depth:  depth,
		prio:   map[int]int{},
		change: map[int]int{},
	}
	for i := 1; i < depth && len(p.change) < estSteps; i++ {
		for {
			s := p.rng.Intn(estSteps)
			if _, dup := p.change[s]; !dup {
				p.change[s] = i // lower than every initial priority (> depth)
				break
			}
		}
	}
	return p
}

func (p *pct) Name() string { return fmt.Sprintf("pct(d=%d)", p.depth) }

func (p *pct) best(enabled []int) int {
	best := enabled[0]
	for _, id := range enabled[1:] {
		if p.prio[id] > p.prio[best] {
			best = id
		}
	}
	return best
}

func (p *pct) Pick(step int, enabled []int) int {
	for _, id := range enabled {
		if _, ok := p.prio[id]; !ok {
			p.prio[id] = p.depth + 1 + p.rng.Intn(1<<20)
		}
	}
	best := p.best(enabled)
	if low, ok := p.change[step]; ok {
		p.prio[best] = low
		best = p.best(enabled)
	}
	return best
}

// --- Replay ---------------------------------------------------------------

// Replay re-executes a recorded schedule (Result.Schedule). If the program is
// deterministic the run is identical to the original. If the recorded choice
// is not available at some step, Replay falls back to the lowest enabled task
// and sets Diverged.
type Replay struct {
	Schedule []int
	Diverged bool
}

// NewReplay returns a strategy that follows schedule.
func NewReplay(schedule []int) *Replay { return &Replay{Schedule: schedule} }

func (r *Replay) Name() string { return "replay" }

func (r *Replay) Pick(step int, enabled []int) int {
	if step < len(r.Schedule) && slices.Contains(enabled, r.Schedule[step]) {
		return r.Schedule[step]
	}
	r.Diverged = true
	return enabled[0]
}
