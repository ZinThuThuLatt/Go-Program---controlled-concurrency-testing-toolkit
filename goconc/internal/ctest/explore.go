package ctest

// StrategyFactory builds a fresh strategy for one run. estSteps is the longest
// run seen so far, which PCT uses to place its priority change points.
type StrategyFactory func(seed int64, estSteps int) Strategy

// RandomFactory builds Random strategies.
func RandomFactory(seed int64, _ int) Strategy { return NewRandom(seed) }

// PCTFactory returns a factory for PCT strategies of the given depth.
func PCTFactory(depth int) StrategyFactory {
	return func(seed int64, estSteps int) Strategy { return NewPCT(seed, depth, estSteps) }
}

// Report summarises many runs of one program.
type Report struct {
	Strategy  string
	Runs      int
	BuggyRuns int            // runs that exposed at least one bug
	FirstSeed int64          // seed of the first buggy run (0 if none)
	First     *Result        // that run's result
	ByKind    map[string]int // number of runs exposing each bug kind
	Truncated int            // runs that hit the step limit
	Errors    int            // runs with a harness error
}

// Explore runs p once for each seed 1..runs and aggregates the outcomes.
// Seeds are fixed, so the same call always gives the same report.
func Explore(p Program, runs int, mk StrategyFactory, base Options) *Report {
	rep := &Report{Runs: runs, ByKind: map[string]int{}}
	est := 20
	for seed := int64(1); seed <= int64(runs); seed++ {
		o := base
		o.Strategy = mk(seed, est)
		if rep.Strategy == "" {
			rep.Strategy = o.Strategy.Name()
		}
		res := Run(p, o)
		est = max(est, len(res.Schedule))
		if res.Err != nil {
			rep.Errors++
		}
		if res.Truncated {
			rep.Truncated++
		}
		if res.Buggy() {
			rep.BuggyRuns++
			if rep.First == nil {
				rep.First, rep.FirstSeed = res, seed
			}
		}
		for _, k := range res.Kinds() {
			rep.ByKind[k]++
		}
	}
	return rep
}
