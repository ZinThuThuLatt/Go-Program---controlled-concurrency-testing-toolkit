package main

import (
	"bytes"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func runCLI(args ...string) (code int, stdout, stderr string) {
	var out, errOut bytes.Buffer
	code = run(args, &out, &errOut)
	return code, out.String(), errOut.String()
}

func TestListShowsAllPrograms(t *testing.T) {
	code, out, _ := runCLI("list")
	if code != 0 || !strings.Contains(out, "lock-order") || !strings.Contains(out, "worker-pool") {
		t.Fatalf("code=%d out=%s", code, out)
	}
}

func TestRunReportsABugAndItsReplayCommand(t *testing.T) {
	code, out, _ := runCLI("run", "-prog", "racy-counter", "-seed", "1")
	if code != 1 || !strings.Contains(out, "BUG") || !strings.Contains(out, "data race on \"counter\"") {
		t.Fatalf("code=%d out=%s", code, out)
	}
	m := regexp.MustCompile(`replay:\s+goconc run -prog racy-counter -schedule (\S+)`).FindStringSubmatch(out)
	if m == nil {
		t.Fatalf("no replay command in output:\n%s", out)
	}
	code2, out2, _ := runCLI("run", "-prog", "racy-counter", "-schedule", m[1])
	if code2 != 1 || strings.Contains(out2, "diverged") {
		t.Fatalf("replay failed: code=%d\n%s", code2, out2)
	}
}

func TestRunCorrectProgramExitsZero(t *testing.T) {
	code, out, _ := runCLI("run", "-prog", "mutex-counter", "-strategy", "pct", "-seed", "3")
	if code != 0 || !strings.Contains(out, "no bug") {
		t.Fatalf("code=%d out=%s", code, out)
	}
}

func TestRunTracePrintsEvents(t *testing.T) {
	_, out, _ := runCLI("run", "-prog", "chan-publish", "-trace")
	if !strings.Contains(out, "send") || !strings.Contains(out, "recv") {
		t.Fatalf("no trace in output:\n%s", out)
	}
}

func TestRunRejectsBadInput(t *testing.T) {
	for _, args := range [][]string{
		{"run", "-prog", "nope"},
		{"run", "-prog", "racy-counter", "-strategy", "magic"},
		{"run", "-prog", "racy-counter", "-schedule", "a,b"},
		{"frobnicate"},
		{},
	} {
		if code, _, _ := runCLI(args...); code != 2 {
			t.Errorf("%v: exit code %d, want 2", args, code)
		}
	}
}

func TestBenchPassesOnTheWholeSuite(t *testing.T) {
	code, out, _ := runCLI("bench", "-seeds", "100")
	if code != 0 || !strings.Contains(out, "14/14") {
		t.Fatalf("code=%d\n%s", code, out)
	}
}

func TestScanFindsProblemsInAFile(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "x.go")
	src := "package p\nimport \"sync\"\nvar mu sync.Mutex\nfunc f() { mu.Lock() }\n"
	if err := os.WriteFile(p, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	code, out, _ := runCLI("scan", p)
	if code != 1 || !strings.Contains(out, "GC002") {
		t.Fatalf("code=%d out=%s", code, out)
	}
	code, out, _ = runCLI("scan", dir+"/...")
	if code != 1 || !strings.Contains(out, "1 finding") {
		t.Fatalf("dir scan: code=%d out=%s", code, out)
	}
}

func TestScanOfThisProjectIsClean(t *testing.T) {
	code, out, _ := runCLI("scan", "../..")
	if code != 0 {
		t.Fatalf("the project's own code has scan findings:\n%s", out)
	}
}
