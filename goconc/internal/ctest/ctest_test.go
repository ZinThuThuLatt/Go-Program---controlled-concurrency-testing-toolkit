package ctest_test

import (
	"reflect"
	"strings"
	"testing"
	"time"

	"goconc/internal/ctest"
)

// lostUpdate is race-free but has an atomicity bug that only some schedules expose.
func lostUpdate(t *ctest.T) {
	x := t.NewVar("x", 0)
	mu := t.NewMutex("mu")
	body := func(w *ctest.T) {
		w.Lock(mu)
		v := w.Read(x)
		w.Unlock(mu)
		w.Lock(mu)
		w.Write(x, v+1)
		w.Unlock(mu)
	}
	a, b := t.Spawn("a", body), t.Spawn("b", body)
	t.Join(a)
	t.Join(b)
	got := t.Read(x)
	t.Assert(got == 2, "x = %d, want 2", got)
}

func TestSameSeedGivesSameExecution(t *testing.T) {
	r1 := ctest.Run(lostUpdate, ctest.Options{Strategy: ctest.NewRandom(7)})
	r2 := ctest.Run(lostUpdate, ctest.Options{Strategy: ctest.NewRandom(7)})
	if !reflect.DeepEqual(r1.Schedule, r2.Schedule) || !reflect.DeepEqual(r1.Trace, r2.Trace) {
		t.Fatalf("same seed produced different executions")
	}
}

func TestDifferentSeedsExploreDifferentSchedules(t *testing.T) {
	seen := map[string]bool{}
	for seed := int64(1); seed <= 30; seed++ {
		r := ctest.Run(lostUpdate, ctest.Options{Strategy: ctest.NewRandom(seed)})
		seen[strings.Join(strings.Fields(r.Trace.String()), " ")] = true
	}
	if len(seen) < 5 {
		t.Fatalf("only %d distinct executions in 30 seeds", len(seen))
	}
}

func TestReplayReproducesABug(t *testing.T) {
	rep := ctest.Explore(lostUpdate, 200, ctest.RandomFactory, ctest.Options{})
	if rep.First == nil {
		t.Fatal("no failing schedule found in 200 seeds")
	}
	replay := ctest.NewReplay(rep.First.Schedule)
	again := ctest.Run(lostUpdate, ctest.Options{Strategy: replay})
	if replay.Diverged {
		t.Fatal("replay diverged")
	}
	if !reflect.DeepEqual(again.Failures, rep.First.Failures) || !reflect.DeepEqual(again.Trace, rep.First.Trace) {
		t.Fatalf("replay differs: %v vs %v", again.Failures, rep.First.Failures)
	}
}

func TestLockedLostUpdateIsNotARace(t *testing.T) {
	rep := ctest.Explore(lostUpdate, 100, ctest.RandomFactory, ctest.Options{})
	if rep.ByKind[ctest.KindRace] != 0 {
		t.Fatalf("fully locked program reported a race")
	}
	if rep.ByKind[ctest.KindAssert] == 0 {
		t.Fatalf("atomicity violation never exposed in 100 seeds")
	}
}

func TestDeadlockIsDetectedAndDescribed(t *testing.T) {
	prog := func(t *ctest.T) {
		a, b := t.NewMutex("A"), t.NewMutex("B")
		w1 := t.Spawn("w1", func(w *ctest.T) { w.Lock(a); w.Lock(b); w.Unlock(b); w.Unlock(a) })
		w2 := t.Spawn("w2", func(w *ctest.T) { w.Lock(b); w.Lock(a); w.Unlock(a); w.Unlock(b) })
		t.Join(w1)
		t.Join(w2)
	}
	rep := ctest.Explore(prog, 100, ctest.RandomFactory, ctest.Options{})
	if rep.ByKind[ctest.KindDeadlock] == 0 {
		t.Fatal("lock-order inversion never deadlocked in 100 seeds")
	}
	joined := strings.Join(rep.First.Deadlock, "\n")
	for _, want := range []string{"w1 blocked on Lock", "w2 blocked on Lock", "main blocked joining"} {
		if !strings.Contains(joined, want) {
			t.Errorf("deadlock report missing %q:\n%s", want, joined)
		}
	}
}

func TestReentrantLockDeadlocks(t *testing.T) {
	res := ctest.Run(func(t *ctest.T) {
		m := t.NewMutex("m")
		t.Lock(m)
		t.Lock(m)
	}, ctest.Options{})
	if !res.Has(ctest.KindDeadlock) {
		t.Fatalf("self-deadlock not detected: %+v", res)
	}
}

func TestUnlockOfUnheldMutexPanics(t *testing.T) {
	res := ctest.Run(func(t *ctest.T) { t.Unlock(t.NewMutex("m")) }, ctest.Options{})
	if !res.Has(ctest.KindPanic) {
		t.Fatalf("expected a panic, got %+v", res)
	}
}

func TestUserPanicIsRecorded(t *testing.T) {
	res := ctest.Run(func(t *ctest.T) {
		var m map[string]int
		m["x"] = 1
	}, ctest.Options{})
	if !res.Has(ctest.KindPanic) {
		t.Fatalf("expected a panic, got %+v", res)
	}
}

func TestUnbufferedChannelTransfersValues(t *testing.T) {
	var got []int
	res := ctest.Run(func(t *ctest.T) {
		c := t.NewChan("c", 0)
		h := t.Spawn("sender", func(w *ctest.T) {
			for i := 1; i <= 3; i++ {
				w.Send(c, i*10)
			}
			w.Close(c)
		})
		for {
			v, ok := t.Recv(c)
			if !ok {
				break
			}
			got = append(got, v)
		}
		t.Join(h)
	}, ctest.Options{Strategy: ctest.NewRandom(3)})
	if res.Buggy() || res.Err != nil {
		t.Fatalf("unexpected result: %+v", res)
	}
	if !reflect.DeepEqual(got, []int{10, 20, 30}) {
		t.Fatalf("received %v", got)
	}
}

func TestBufferedChannelIsFIFOAndBlocksWhenFull(t *testing.T) {
	var got []int
	res := ctest.Run(func(t *ctest.T) {
		c := t.NewChan("c", 2)
		h := t.Spawn("producer", func(w *ctest.T) {
			for i := 1; i <= 5; i++ {
				w.Send(c, i)
			}
			w.Close(c)
		})
		for {
			v, ok := t.Recv(c)
			if !ok {
				break
			}
			got = append(got, v)
		}
		t.Join(h)
	}, ctest.Options{Strategy: ctest.NewRandom(11)})
	if res.Buggy() || !reflect.DeepEqual(got, []int{1, 2, 3, 4, 5}) {
		t.Fatalf("got %v, result %+v", got, res)
	}
}

func TestRecvOnClosedChannelReturnsNotOK(t *testing.T) {
	var v int
	var ok bool
	ctest.Run(func(t *ctest.T) {
		c := t.NewChan("c", 1)
		t.Close(c)
		v, ok = t.Recv(c)
	}, ctest.Options{})
	if v != 0 || ok {
		t.Fatalf("Recv on closed = (%d,%v)", v, ok)
	}
}

func TestSendOnClosedChannelPanics(t *testing.T) {
	res := ctest.Run(func(t *ctest.T) {
		c := t.NewChan("c", 1)
		t.Close(c)
		t.Send(c, 1)
	}, ctest.Options{})
	if !res.Has(ctest.KindPanic) {
		t.Fatalf("expected a panic, got %+v", res)
	}
}

func TestStepLimitTruncatesRunawayPrograms(t *testing.T) {
	res := ctest.Run(func(t *ctest.T) {
		x := t.NewVar("x", 0)
		for {
			t.Write(x, t.Read(x)+1)
		}
	}, ctest.Options{MaxSteps: 50})
	if !res.Truncated || res.Err != nil {
		t.Fatalf("expected a clean truncation, got %+v", res)
	}
	if len(res.Schedule) != 50 {
		t.Fatalf("ran %d steps, want 50", len(res.Schedule))
	}
}

func TestTaskBlockedOutsideTheModelIsReported(t *testing.T) {
	res := ctest.Run(func(t *ctest.T) {
		<-make(chan int) // real blocking call the scheduler cannot see
	}, ctest.Options{Timeout: 50 * time.Millisecond})
	if res.Err == nil {
		t.Fatal("expected a harness error")
	}
}

func TestStrategiesOnlyPickEnabledTasks(t *testing.T) {
	enabled := []int{2, 5, 9}
	strategies := []ctest.Strategy{
		ctest.NewRandom(1), ctest.NewPCT(1, 3, 20), ctest.NewPCT(2, 1, 1), ctest.NewReplay([]int{9, 4}),
	}
	for _, s := range strategies {
		for step := 0; step < 50; step++ {
			got := s.Pick(step, enabled)
			if got != 2 && got != 5 && got != 9 {
				t.Fatalf("%s picked %d at step %d", s.Name(), got, step)
			}
		}
	}
}

func TestReplayReportsDivergence(t *testing.T) {
	r := ctest.NewReplay([]int{7})
	if got := r.Pick(0, []int{1, 2}); got != 1 || !r.Diverged {
		t.Fatalf("got %d, diverged=%v", got, r.Diverged)
	}
}

func TestPCTIsDeterministicPerSeed(t *testing.T) {
	r1 := ctest.Run(lostUpdate, ctest.Options{Strategy: ctest.NewPCT(4, 3, 30)})
	r2 := ctest.Run(lostUpdate, ctest.Options{Strategy: ctest.NewPCT(4, 3, 30)})
	if !reflect.DeepEqual(r1.Schedule, r2.Schedule) {
		t.Fatal("PCT with the same seed gave different schedules")
	}
}

func TestSpawnedTasksGetNamesAndTraceEvents(t *testing.T) {
	res := ctest.Run(func(t *ctest.T) {
		h := t.Spawn("child", func(w *ctest.T) {})
		t.Join(h)
	}, ctest.Options{})
	if got := strings.Join(res.Trace.Tasks, ","); got != "main,child" {
		t.Fatalf("tasks = %s", got)
	}
	out := res.Trace.String()
	for _, want := range []string{"fork child", "join child", "done"} {
		if !strings.Contains(out, want) {
			t.Errorf("trace missing %q:\n%s", want, out)
		}
	}
}
