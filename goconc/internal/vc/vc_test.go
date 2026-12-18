package vc

import "testing"

func TestGetOutOfRangeIsZero(t *testing.T) {
	v := VC{1, 2}
	if v.Get(5) != 0 || v.Get(-1) != 0 {
		t.Fatalf("out-of-range Get should be 0")
	}
}

func TestJoinIsPointwiseMax(t *testing.T) {
	got := VC{1, 5}.Join(VC{3, 2, 4})
	want := VC{3, 5, 4}
	if got.String() != want.String() {
		t.Fatalf("Join = %v, want %v", got, want)
	}
}

func TestIncDoesNotMutateReceiver(t *testing.T) {
	a := VC{1}
	b := a.Inc(2)
	if a.String() != "[1]" || b.String() != "[1,0,1]" {
		t.Fatalf("a=%v b=%v", a, b)
	}
}

func TestOrdering(t *testing.T) {
	a := VC{1, 0}
	b := VC{1, 1}
	c := VC{0, 2}
	if !a.LEQ(b) || b.LEQ(a) {
		t.Fatalf("a should be strictly before b")
	}
	if !b.Concurrent(c) || !c.Concurrent(b) {
		t.Fatalf("b and c should be concurrent")
	}
	if a.Concurrent(b) {
		t.Fatalf("ordered clocks are not concurrent")
	}
}

func TestCloneIsIndependent(t *testing.T) {
	a := VC{1, 2}
	b := a.Clone()
	b[0] = 9
	if a[0] != 1 {
		t.Fatalf("Clone aliases the original")
	}
}
