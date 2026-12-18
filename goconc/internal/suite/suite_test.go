package suite_test

import (
	"testing"

	"goconc/internal/ctest"
	"goconc/internal/suite"
)

// Every benchmark must be classified correctly by both strategies: buggy
// programs expose their seeded bug kind, correct programs are never flagged.
func TestBenchmarkExpectations(t *testing.T) {
	const runs = 300
	for _, c := range suite.All() {
		t.Run(c.Name, func(t *testing.T) {
			reports := map[string]*ctest.Report{
				"random": ctest.Explore(c.Prog, runs, ctest.RandomFactory, ctest.Options{}),
				"pct":    ctest.Explore(c.Prog, runs, ctest.PCTFactory(3), ctest.Options{}),
			}
			found := 0
			for name, rep := range reports {
				if rep.Errors != 0 || rep.Truncated != 0 {
					t.Errorf("%s: %d harness errors, %d truncated runs", name, rep.Errors, rep.Truncated)
				}
				if c.Bug == "" && rep.BuggyRuns != 0 {
					t.Errorf("%s: false alarm on a correct program: %v", name, rep.ByKind)
				}
				found += rep.ByKind[c.Bug]
			}
			if c.Bug != "" && found == 0 {
				t.Errorf("seeded %s bug never found", c.Bug)
			}
		})
	}
}

func TestEveryCaseHasMetadata(t *testing.T) {
	seen := map[string]bool{}
	for _, c := range suite.All() {
		if c.Name == "" || c.Desc == "" || c.Prog == nil {
			t.Errorf("incomplete case %+v", c)
		}
		if seen[c.Name] {
			t.Errorf("duplicate case name %q", c.Name)
		}
		seen[c.Name] = true
		if got, ok := suite.Lookup(c.Name); !ok || got.Name != c.Name {
			t.Errorf("Lookup(%q) failed", c.Name)
		}
	}
}

// A race detector should flag the racy programs even in schedules where the
// output happens to be correct, which is the point of happens-before analysis.
func TestRaceReportedEvenWhenOutputIsCorrect(t *testing.T) {
	c, _ := suite.Lookup("racy-counter")
	for seed := int64(1); seed <= 100; seed++ {
		res := ctest.Run(c.Prog, ctest.Options{Strategy: ctest.NewRandom(seed)})
		if len(res.Failures) == 0 {
			if len(res.Races) == 0 {
				t.Fatalf("seed %d: correct output but no race reported", seed)
			}
			return
		}
	}
	t.Skip("no schedule with correct output among 100 seeds")
}
