package detect

import (
	"testing"

	"goconc/internal/trace"
)

const (
	main_ = 0
	a     = 1
	b     = 2
)

// build assembles a trace with tasks main, a, b and the given objects.
func build(objs []trace.Obj, evs ...trace.Event) *trace.Trace {
	for i := range evs {
		evs[i].Step = i
	}
	return &trace.Trace{Tasks: []string{"main", "a", "b"}, Objs: objs, Events: evs}
}

var (
	varX  = trace.Obj{Kind: trace.VarObj, Name: "x"}
	mutM  = trace.Obj{Kind: trace.MutexObj, Name: "m"}
	chBuf = trace.Obj{Kind: trace.ChanObj, Name: "c", Cap: 1}
	chUn  = trace.Obj{Kind: trace.ChanObj, Name: "c", Cap: 0}
)

func ev(task int, k trace.Kind, obj, aux int) trace.Event {
	return trace.Event{Task: task, Kind: k, Obj: obj, Aux: aux}
}

func TestUnorderedWritesRace(t *testing.T) {
	tr := build([]trace.Obj{varX},
		ev(main_, trace.Fork, -1, a),
		ev(main_, trace.Fork, -1, b),
		ev(a, trace.Write, 0, 0),
		ev(b, trace.Write, 0, 0),
	)
	races := Races(tr)
	if len(races) != 1 {
		t.Fatalf("got %d races, want 1: %v", len(races), races)
	}
	if r := races[0]; r.Var != "x" || r.First.Task != "a" || r.Second.Task != "b" {
		t.Fatalf("unexpected race %v", r)
	}
}

func TestReadWriteRaceBothDirections(t *testing.T) {
	// read then write, and write then read, are both races
	rw := build([]trace.Obj{varX},
		ev(main_, trace.Fork, -1, a), ev(main_, trace.Fork, -1, b),
		ev(a, trace.Read, 0, 0), ev(b, trace.Write, 0, 0))
	wr := build([]trace.Obj{varX},
		ev(main_, trace.Fork, -1, a), ev(main_, trace.Fork, -1, b),
		ev(a, trace.Write, 0, 0), ev(b, trace.Read, 0, 0))
	for name, tr := range map[string]*trace.Trace{"read-write": rw, "write-read": wr} {
		if n := len(Races(tr)); n != 1 {
			t.Errorf("%s: got %d races, want 1", name, n)
		}
	}
}

func TestConcurrentReadsDoNotRace(t *testing.T) {
	tr := build([]trace.Obj{varX},
		ev(main_, trace.Fork, -1, a), ev(main_, trace.Fork, -1, b),
		ev(a, trace.Read, 0, 0), ev(b, trace.Read, 0, 0))
	if n := len(Races(tr)); n != 0 {
		t.Fatalf("two reads reported as %d races", n)
	}
}

func TestMutexOrdersAccesses(t *testing.T) {
	tr := build([]trace.Obj{varX, mutM},
		ev(main_, trace.Fork, -1, a), ev(main_, trace.Fork, -1, b),
		ev(a, trace.Lock, 1, 0), ev(a, trace.Write, 0, 0), ev(a, trace.Unlock, 1, 0),
		ev(b, trace.Lock, 1, 0), ev(b, trace.Write, 0, 0), ev(b, trace.Unlock, 1, 0))
	if r := Races(tr); len(r) != 0 {
		t.Fatalf("protected accesses reported as racy: %v", r)
	}
}

func TestDifferentMutexesDoNotOrder(t *testing.T) {
	m2 := trace.Obj{Kind: trace.MutexObj, Name: "m2"}
	tr := build([]trace.Obj{varX, mutM, m2},
		ev(main_, trace.Fork, -1, a), ev(main_, trace.Fork, -1, b),
		ev(a, trace.Lock, 1, 0), ev(a, trace.Write, 0, 0), ev(a, trace.Unlock, 1, 0),
		ev(b, trace.Lock, 2, 0), ev(b, trace.Write, 0, 0), ev(b, trace.Unlock, 2, 0))
	if r := Races(tr); len(r) != 1 {
		t.Fatalf("got %d races, want 1", len(r))
	}
}

func TestForkOrdersParentBeforeChild(t *testing.T) {
	tr := build([]trace.Obj{varX},
		ev(main_, trace.Write, 0, 0),
		ev(main_, trace.Fork, -1, a),
		ev(a, trace.Write, 0, 0))
	if r := Races(tr); len(r) != 0 {
		t.Fatalf("write before fork should be ordered: %v", r)
	}
}

func TestWriteAfterForkRaces(t *testing.T) {
	tr := build([]trace.Obj{varX},
		ev(main_, trace.Fork, -1, a),
		ev(main_, trace.Write, 0, 0),
		ev(a, trace.Write, 0, 0))
	if r := Races(tr); len(r) != 1 {
		t.Fatalf("got %d races, want 1", len(r))
	}
}

func TestJoinOrdersChildBeforeParent(t *testing.T) {
	tr := build([]trace.Obj{varX},
		ev(main_, trace.Fork, -1, a),
		ev(a, trace.Write, 0, 0),
		ev(a, trace.Done, -1, 0),
		ev(main_, trace.Join, -1, a),
		ev(main_, trace.Read, 0, 0))
	if r := Races(tr); len(r) != 0 {
		t.Fatalf("read after join should be ordered: %v", r)
	}
}

func TestBufferedChannelOrdersSendBeforeRecv(t *testing.T) {
	tr := build([]trace.Obj{varX, chBuf},
		ev(main_, trace.Fork, -1, a), ev(main_, trace.Fork, -1, b),
		ev(a, trace.Write, 0, 0), ev(a, trace.Send, 1, 0),
		ev(b, trace.Recv, 1, 1), ev(b, trace.Read, 0, 0))
	if r := Races(tr); len(r) != 0 {
		t.Fatalf("send->recv should order the accesses: %v", r)
	}
}

func TestReadWithoutReceiveRaces(t *testing.T) {
	tr := build([]trace.Obj{varX, chBuf},
		ev(main_, trace.Fork, -1, a), ev(main_, trace.Fork, -1, b),
		ev(a, trace.Write, 0, 0), ev(a, trace.Send, 1, 0),
		ev(b, trace.Read, 0, 0), ev(b, trace.Recv, 1, 1))
	if r := Races(tr); len(r) != 1 {
		t.Fatalf("got %d races, want 1", len(r))
	}
}

func TestUnbufferedReceiveOrdersBeforeSendCompletes(t *testing.T) {
	// b writes x, then receives from a; a's later read of x is ordered after
	// that write because on an unbuffered channel the receive happens before
	// the send completes.
	tr := build([]trace.Obj{varX, chUn},
		ev(main_, trace.Fork, -1, a), ev(main_, trace.Fork, -1, b),
		ev(b, trace.Write, 0, 0),
		ev(a, trace.Send, 1, 0), ev(b, trace.Recv, 1, 1), // rendezvous
		ev(a, trace.Read, 0, 0))
	if r := Races(tr); len(r) != 0 {
		t.Fatalf("unbuffered rendezvous should order both ways: %v", r)
	}
}

func TestCloseOrdersBeforeObservingReceive(t *testing.T) {
	tr := build([]trace.Obj{varX, chBuf},
		ev(main_, trace.Fork, -1, a), ev(main_, trace.Fork, -1, b),
		ev(a, trace.Write, 0, 0), ev(a, trace.Close, 1, 0),
		ev(b, trace.Recv, 1, 0), ev(b, trace.Read, 0, 0))
	if r := Races(tr); len(r) != 0 {
		t.Fatalf("close->recv should order the accesses: %v", r)
	}
}

func TestAtomicsAreNotRaces(t *testing.T) {
	tr := build([]trace.Obj{varX},
		ev(main_, trace.Fork, -1, a), ev(main_, trace.Fork, -1, b),
		ev(a, trace.AtomicAdd, 0, 0), ev(b, trace.AtomicAdd, 0, 0),
		ev(a, trace.AtomicLoad, 0, 0))
	if r := Races(tr); len(r) != 0 {
		t.Fatalf("atomic operations reported as racy: %v", r)
	}
}

func TestRepeatedRaceIsReportedOnce(t *testing.T) {
	tr := build([]trace.Obj{varX},
		ev(main_, trace.Fork, -1, a), ev(main_, trace.Fork, -1, b),
		ev(a, trace.Write, 0, 0), ev(b, trace.Write, 0, 0),
		ev(a, trace.Write, 0, 0), ev(b, trace.Write, 0, 0))
	if r := Races(tr); len(r) != 1 {
		t.Fatalf("got %d reports, want the duplicate collapsed to 1: %v", len(r), r)
	}
}
