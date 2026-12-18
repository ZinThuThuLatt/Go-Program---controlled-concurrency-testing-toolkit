package trace

import (
	"strings"
	"testing"
)

func sample() *Trace {
	return &Trace{
		Tasks: []string{"main", "w1"},
		Objs: []Obj{
			{Kind: VarObj, Name: "x"},
			{Kind: MutexObj, Name: "mu"},
			{Kind: ChanObj, Name: "ch", Cap: 1},
		},
		Events: []Event{
			{Step: 0, Task: 0, Kind: Fork, Obj: -1, Aux: 1},
			{Step: 1, Task: 1, Kind: Lock, Obj: 1},
			{Step: 2, Task: 1, Kind: Write, Obj: 0, Val: 5},
			{Step: 3, Task: 1, Kind: Send, Obj: 2, Val: 9},
			{Step: 4, Task: 0, Kind: Recv, Obj: 2, Val: 9, Aux: 1},
			{Step: 5, Task: 0, Kind: Recv, Obj: 2, Aux: 0},
		},
	}
}

func TestStringRendersEveryEvent(t *testing.T) {
	out := sample().String()
	for _, want := range []string{
		"fork w1", "lock        mu", "write       x <- 5",
		"send        ch <- 9", "recv        ch -> 9", "recv        ch -> (closed)",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
	if n := strings.Count(out, "\n"); n != 5 {
		t.Errorf("got %d newlines, want 5 (one line per event)", n)
	}
}

func TestNamesFallBackForUnknownIDs(t *testing.T) {
	tr := sample()
	if tr.TaskName(7) != "task7" || tr.ObjName(7) != "obj7" {
		t.Fatalf("got %q, %q", tr.TaskName(7), tr.ObjName(7))
	}
}

func TestKindString(t *testing.T) {
	if Fork.String() != "fork" || AtomicAdd.String() != "atomic-add" || Kind(99).String() != "kind(99)" {
		t.Fatal("unexpected Kind names")
	}
}
