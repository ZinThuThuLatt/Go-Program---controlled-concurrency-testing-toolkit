// Package vc implements immutable vector clocks indexed by task ID.
//
// A vector clock V assigns every task a logical time. Event a happens before
// event b exactly when V(a) <= V(b) pointwise (and the clocks differ). Two
// events whose clocks are incomparable are concurrent.
package vc

import (
	"strconv"
	"strings"
)

// VC is a vector clock. Entries beyond len(v) are implicitly zero, so clocks
// of different lengths can be compared and joined freely.
type VC []int

// Get returns the component for task i (zero if absent).
func (v VC) Get(i int) int {
	if i < 0 || i >= len(v) {
		return 0
	}
	return v[i]
}

// Clone returns an independent copy of v.
func (v VC) Clone() VC { return append(VC(nil), v...) }

// Join returns the pointwise maximum of v and o as a new clock.
func (v VC) Join(o VC) VC {
	out := make(VC, max(len(v), len(o)))
	for i := range out {
		out[i] = max(v.Get(i), o.Get(i))
	}
	return out
}

// Inc returns a copy of v with component i incremented.
func (v VC) Inc(i int) VC {
	out := make(VC, max(len(v), i+1))
	copy(out, v)
	out[i]++
	return out
}

// LEQ reports whether v <= o pointwise, i.e. v happens before or equals o.
func (v VC) LEQ(o VC) bool {
	for i, x := range v {
		if x > o.Get(i) {
			return false
		}
	}
	return true
}

// Concurrent reports whether neither clock is ordered before the other.
func (v VC) Concurrent(o VC) bool { return !v.LEQ(o) && !o.LEQ(v) }

func (v VC) String() string {
	parts := make([]string, len(v))
	for i, x := range v {
		parts[i] = strconv.Itoa(x)
	}
	return "[" + strings.Join(parts, ",") + "]"
}
