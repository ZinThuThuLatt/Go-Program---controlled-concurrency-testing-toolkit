package scan

import (
	"os"
	"path/filepath"
	"testing"
)

func rules(t *testing.T, src string) []Finding {
	t.Helper()
	got, err := Source("x.go", []byte(src))
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func TestAddInsideGoroutine(t *testing.T) {
	got := rules(t, `package p
import "sync"
func f() {
	var wg sync.WaitGroup
	go func() {
		wg.Add(1)
		defer wg.Done()
	}()
	wg.Wait()
}`)
	if len(got) != 1 || got[0].Rule != RuleAddInGoroutine || got[0].Line != 6 {
		t.Fatalf("got %v", got)
	}
}

func TestAddBeforeGoroutineIsFine(t *testing.T) {
	got := rules(t, `package p
import "sync"
func f() {
	wg := &sync.WaitGroup{}
	wg.Add(1)
	go func() { defer wg.Done() }()
	wg.Wait()
}`)
	if len(got) != 0 {
		t.Fatalf("false positive: %v", got)
	}
}

func TestAddOnNonWaitGroupIgnored(t *testing.T) {
	got := rules(t, `package p
type counter struct{}
func (counter) Add(int) {}
func f() {
	var c counter
	go func() { c.Add(1) }()
}`)
	if len(got) != 0 {
		t.Fatalf("false positive: %v", got)
	}
}

func TestLockWithoutUnlock(t *testing.T) {
	got := rules(t, `package p
import "sync"
type S struct{ mu sync.Mutex }
func (s *S) bad() {
	s.mu.Lock()
}
func (s *S) good() {
	s.mu.Lock()
	defer s.mu.Unlock()
}
func (s *S) goodExplicit() {
	s.mu.Lock()
	s.mu.Unlock()
}`)
	if len(got) != 1 || got[0].Rule != RuleLockNoUnlock || got[0].Line != 5 {
		t.Fatalf("got %v", got)
	}
}

func TestRLockNeedsRUnlock(t *testing.T) {
	got := rules(t, `package p
import "sync"
var mu sync.RWMutex
func f() {
	mu.RLock()
	mu.Unlock()
}`)
	if len(got) != 1 || got[0].Rule != RuleLockNoUnlock {
		t.Fatalf("got %v", got)
	}
}

func TestLockOnOtherReceiverNotConfused(t *testing.T) {
	got := rules(t, `package p
import "sync"
var a, b sync.Mutex
func f() {
	a.Lock()
	b.Unlock()
}`)
	if len(got) != 1 || got[0].Line != 5 {
		t.Fatalf("got %v", got)
	}
}

func TestCopiedLock(t *testing.T) {
	got := rules(t, `package p
import "sync"
func byValue(mu sync.Mutex) {}
func byPointer(mu *sync.Mutex) {}
func wg(w sync.WaitGroup) {}`)
	if len(got) != 2 || got[0].Rule != RuleCopyLock || got[0].Line != 3 || got[1].Line != 5 {
		t.Fatalf("got %v", got)
	}
}

func TestFindingsAreSortedAndFormatted(t *testing.T) {
	got := rules(t, `package p
import "sync"
var mu sync.Mutex
func b(m sync.Mutex) {}
func a() { mu.Lock() }`)
	if len(got) != 2 || got[0].Line > got[1].Line {
		t.Fatalf("not sorted: %v", got)
	}
	if s := got[0].String(); s[:6] != "x.go:4" {
		t.Fatalf("format = %q", s)
	}
}

func TestSyntaxErrorIsReported(t *testing.T) {
	if _, err := Source("bad.go", []byte("package p\nfunc {")); err == nil {
		t.Fatal("expected a parse error")
	}
}

func TestDirSkipsTestdataAndWalksSubdirs(t *testing.T) {
	root := t.TempDir()
	write := func(rel, body string) {
		p := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	bad := "package p\nimport \"sync\"\nvar mu sync.Mutex\nfunc f() { mu.Lock() }\n"
	write("a/bad.go", bad)
	write("testdata/ignored.go", bad)
	write("notes.txt", "mu.Lock()")
	got, err := Dir(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || filepath.Base(got[0].File) != "bad.go" {
		t.Fatalf("got %v", got)
	}
}
