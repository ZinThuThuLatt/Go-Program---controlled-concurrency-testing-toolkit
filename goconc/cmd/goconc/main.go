// Command goconc is a command-line front end for the controlled-concurrency
// testing toolkit: run benchmark programs under chosen schedules, explore many
// schedules, and statically scan Go source for concurrency mistakes.
package main

import (
	"flag"
	"fmt"
	"io"
	"os"
	"slices"
	"sort"
	"strconv"
	"strings"
	"text/tabwriter"

	"goconc/internal/ctest"
	"goconc/internal/scan"
	"goconc/internal/suite"
)

const usageText = `goconc - a small controlled-concurrency testing toolkit

Usage:
  goconc list                       list the benchmark programs
  goconc run -prog NAME [flags]     run one program under one schedule
  goconc bench [flags]              explore many schedules of every program
  goconc scan [paths...]            static checks on Go source (default ".")

Run "goconc <command> -h" for the flags of a command.
`

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, out, errOut io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(errOut, usageText)
		return 2
	}
	switch args[0] {
	case "list":
		return cmdList(out)
	case "run":
		return cmdRun(args[1:], out, errOut)
	case "bench":
		return cmdBench(args[1:], out, errOut)
	case "scan":
		return cmdScan(args[1:], out, errOut)
	case "help", "-h", "--help":
		fmt.Fprint(out, usageText)
		return 0
	}
	fmt.Fprintf(errOut, "unknown command %q\n\n%s", args[0], usageText)
	return 2
}

func cmdList(out io.Writer) int {
	tw := tabwriter.NewWriter(out, 0, 8, 2, ' ', 0)
	fmt.Fprintln(tw, "PROGRAM\tBUG\tDESCRIPTION")
	for _, c := range suite.All() {
		bug := c.Bug
		if bug == "" {
			bug = "none"
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\n", c.Name, bug, c.Desc)
	}
	tw.Flush()
	return 0
}

func cmdRun(args []string, out, errOut io.Writer) int {
	fs := flag.NewFlagSet("run", flag.ContinueOnError)
	fs.SetOutput(errOut)
	name := fs.String("prog", "", "program name (see `goconc list`)")
	seed := fs.Int64("seed", 1, "random seed")
	strategy := fs.String("strategy", "random", "scheduling strategy: random or pct")
	depth := fs.Int("depth", 3, "PCT bug depth")
	schedule := fs.String("schedule", "", "replay this comma-separated schedule instead of using a strategy")
	showTrace := fs.Bool("trace", false, "print the full event trace")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	c, ok := suite.Lookup(*name)
	if !ok {
		fmt.Fprintf(errOut, "unknown program %q (try `goconc list`)\n", *name)
		return 2
	}

	var strat ctest.Strategy
	switch {
	case *schedule != "":
		ids, err := parseSchedule(*schedule)
		if err != nil {
			fmt.Fprintln(errOut, err)
			return 2
		}
		strat = ctest.NewReplay(ids)
	case *strategy == "random":
		strat = ctest.NewRandom(*seed)
	case *strategy == "pct":
		est := len(ctest.Run(c.Prog, ctest.Options{Strategy: ctest.NewRandom(1)}).Schedule)
		strat = ctest.NewPCT(*seed, *depth, est)
	default:
		fmt.Fprintf(errOut, "unknown strategy %q (use random or pct)\n", *strategy)
		return 2
	}

	res := ctest.Run(c.Prog, ctest.Options{Strategy: strat})
	printResult(out, c, strat, res, *showTrace)
	if rp, ok := strat.(*ctest.Replay); ok && rp.Diverged {
		fmt.Fprintln(out, "warning: the schedule diverged from the recorded one (wrong program?)")
	}
	if res.Buggy() {
		return 1
	}
	return 0
}

func printResult(out io.Writer, c suite.Case, strat ctest.Strategy, res *ctest.Result, showTrace bool) {
	fmt.Fprintf(out, "program:  %s - %s\n", c.Name, c.Desc)
	fmt.Fprintf(out, "strategy: %s\n", strat.Name())
	fmt.Fprintf(out, "steps:    %d (tasks: %d)\n", len(res.Schedule), len(res.Trace.Tasks))
	if showTrace {
		fmt.Fprintf(out, "\ntrace:\n%s\n\n", res.Trace.String())
	}
	if res.Err != nil {
		fmt.Fprintf(out, "error:    %v\n", res.Err)
	}
	if res.Truncated {
		fmt.Fprintln(out, "note:     run stopped at the step limit")
	}
	if !res.Buggy() {
		fmt.Fprintln(out, "result:   no bug in this schedule")
		return
	}
	fmt.Fprintf(out, "result:   BUG (%s)\n", strings.Join(res.Kinds(), ", "))
	for _, r := range res.Races {
		fmt.Fprintf(out, "  %s\n", r)
	}
	for _, d := range res.Deadlock {
		fmt.Fprintf(out, "  deadlock: %s\n", d)
	}
	for _, f := range res.Failures {
		fmt.Fprintf(out, "  assertion failed: %s\n", f)
	}
	for _, p := range res.Panics {
		fmt.Fprintf(out, "  %s\n", p)
	}
	sched := joinInts(res.Schedule)
	fmt.Fprintf(out, "schedule: %s\n", sched)
	fmt.Fprintf(out, "replay:   goconc run -prog %s -schedule %s\n", c.Name, sched)
}

func cmdBench(args []string, out, errOut io.Writer) int {
	fs := flag.NewFlagSet("bench", flag.ContinueOnError)
	fs.SetOutput(errOut)
	seeds := fs.Int("seeds", 300, "schedules to explore per program and strategy")
	depth := fs.Int("depth", 3, "PCT bug depth")
	only := fs.String("prog", "", "only run this program")
	if err := fs.Parse(args); err != nil {
		return 2
	}

	tw := tabwriter.NewWriter(out, 0, 8, 2, ' ', 0)
	fmt.Fprintf(tw, "PROGRAM\tEXPECTED\tRANDOM\tPCT(d=%d)\tFOUND\tSTATUS\n", *depth)
	total, good := 0, 0
	for _, c := range suite.All() {
		if *only != "" && c.Name != *only {
			continue
		}
		rnd := ctest.Explore(c.Prog, *seeds, ctest.RandomFactory, ctest.Options{})
		pct := ctest.Explore(c.Prog, *seeds, ctest.PCTFactory(*depth), ctest.Options{})

		kinds := map[string]bool{}
		for _, rep := range []*ctest.Report{rnd, pct} {
			for k, n := range rep.ByKind {
				if n > 0 {
					kinds[k] = true
				}
			}
		}
		found := make([]string, 0, len(kinds))
		for k := range kinds {
			found = append(found, k)
		}
		sort.Strings(found)

		status := "ok"
		switch {
		case rnd.Errors+pct.Errors > 0:
			status = "ERROR"
		case c.Bug == "" && len(found) > 0:
			status = "FALSE ALARM"
		case c.Bug != "" && !slices.Contains(found, c.Bug):
			status = "MISSED"
		}
		total++
		if status == "ok" {
			good++
		}
		want, foundStr := c.Bug, strings.Join(found, ",")
		if want == "" {
			want = "none"
		}
		if foundStr == "" {
			foundStr = "-"
		}
		fmt.Fprintf(tw, "%s\t%s\t%d/%d\t%d/%d\t%s\t%s\n",
			c.Name, want, rnd.BuggyRuns, rnd.Runs, pct.BuggyRuns, pct.Runs, foundStr, status)
	}
	tw.Flush()
	fmt.Fprintf(out, "\n%d/%d programs behaved as expected (RANDOM/PCT columns: schedules exposing any bug).\n", good, total)
	if good != total {
		return 1
	}
	return 0
}

func cmdScan(args []string, out, errOut io.Writer) int {
	fs := flag.NewFlagSet("scan", flag.ContinueOnError)
	fs.SetOutput(errOut)
	if err := fs.Parse(args); err != nil {
		return 2
	}
	paths := fs.Args()
	if len(paths) == 0 {
		paths = []string{"."}
	}
	var all []scan.Finding
	for _, p := range paths {
		p = strings.TrimSuffix(p, "/...")
		if p == "" {
			p = "."
		}
		info, err := os.Stat(p)
		if err != nil {
			fmt.Fprintln(errOut, err)
			return 2
		}
		var fnd []scan.Finding
		if info.IsDir() {
			fnd, err = scan.Dir(p)
		} else {
			var src []byte
			if src, err = os.ReadFile(p); err == nil {
				fnd, err = scan.Source(p, src)
			}
		}
		if err != nil {
			fmt.Fprintln(errOut, err)
			return 2
		}
		all = append(all, fnd...)
	}
	for _, f := range all {
		fmt.Fprintln(out, f)
	}
	if len(all) > 0 {
		fmt.Fprintf(out, "\n%d finding(s)\n", len(all))
		return 1
	}
	fmt.Fprintln(out, "no findings")
	return 0
}

func joinInts(xs []int) string {
	parts := make([]string, len(xs))
	for i, x := range xs {
		parts[i] = strconv.Itoa(x)
	}
	return strings.Join(parts, ",")
}

func parseSchedule(s string) ([]int, error) {
	var ids []int
	for _, part := range strings.Split(s, ",") {
		n, err := strconv.Atoi(strings.TrimSpace(part))
		if err != nil || n < 0 {
			return nil, fmt.Errorf("bad schedule entry %q: want comma-separated task IDs", part)
		}
		ids = append(ids, n)
	}
	return ids, nil
}
