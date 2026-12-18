// Package suite is a benchmark of small concurrent programs, some correct and
// some with a seeded bug, used to evaluate the testing tools in this module.
//
// Each Case says which kind of bug (if any) it contains, so a tool's output
// can be scored automatically: a buggy case must be flagged with the right
// kind, a correct case must never be flagged.
package suite

import (
	"fmt"

	"goconc/internal/ctest"
)

// Case is one benchmark program.
type Case struct {
	Name string
	Bug  string // "" for a correct program, else a ctest.Kind* constant
	Desc string
	Prog ctest.Program
}

var cases = []Case{
	{"racy-counter", ctest.KindRace,
		"two workers increment a shared counter with no synchronization", racyCounter},
	{"mutex-counter", "",
		"the same counter, protected by a mutex", mutexCounter},
	{"atomic-counter", "",
		"the same counter, using atomic adds", atomicCounter},
	{"lost-update", ctest.KindAssert,
		"read and write are each locked, but not together: race-free yet wrong", lostUpdate},
	{"lock-order", ctest.KindDeadlock,
		"two workers take mutexes A and B in opposite orders", lockOrder},
	{"missing-unlock", ctest.KindDeadlock,
		"a worker returns while holding the lock another worker needs", missingUnlock},
	{"philosophers-naive", ctest.KindDeadlock,
		"3 dining philosophers, each grabs the left fork first", philosophers(false)},
	{"philosophers-ordered", "",
		"3 dining philosophers acquiring forks in a global order", philosophers(true)},
	{"flag-publish", ctest.KindRace,
		"data published through a plain flag variable", flagPublish},
	{"chan-publish", "",
		"data published through a buffered channel (send happens-before receive)", chanPublish},
	{"unbuffered-handoff", "",
		"request/response over unbuffered channels orders both directions", unbufferedHandoff},
	{"worker-pool", "",
		"worker pool whose result channel is large enough for every job", workerPool(2, 4, 2, 4)},
	{"worker-pool-tight", ctest.KindDeadlock,
		"worker pool whose buffers are too small: deadlocks under every schedule", workerPool(2, 5, 1, 1)},
	{"send-on-closed", ctest.KindPanic,
		"one task closes a channel while another may still send on it", sendOnClosed},
}

// All returns every benchmark case.
func All() []Case { return append([]Case(nil), cases...) }

// Lookup finds a case by name.
func Lookup(name string) (Case, bool) {
	for _, c := range cases {
		if c.Name == name {
			return c, true
		}
	}
	return Case{}, false
}

func joinAll(t *ctest.T, hs ...ctest.Handle) {
	for _, h := range hs {
		t.Join(h)
	}
}

// racyCounter: classic read-modify-write race.
func racyCounter(t *ctest.T) {
	n := t.NewVar("counter", 0)
	inc := func(w *ctest.T) {
		for i := 0; i < 2; i++ {
			w.Write(n, w.Read(n)+1)
		}
	}
	a, b := t.Spawn("w1", inc), t.Spawn("w2", inc)
	joinAll(t, a, b)
	got := t.Read(n)
	t.Assert(got == 4, "counter = %d, want 4", got)
}

func mutexCounter(t *ctest.T) {
	n := t.NewVar("counter", 0)
	mu := t.NewMutex("mu")
	inc := func(w *ctest.T) {
		for i := 0; i < 2; i++ {
			w.Lock(mu)
			w.Write(n, w.Read(n)+1)
			w.Unlock(mu)
		}
	}
	a, b := t.Spawn("w1", inc), t.Spawn("w2", inc)
	joinAll(t, a, b)
	got := t.Read(n)
	t.Assert(got == 4, "counter = %d, want 4", got)
}

func atomicCounter(t *ctest.T) {
	n := t.NewVar("counter", 0)
	inc := func(w *ctest.T) {
		for i := 0; i < 2; i++ {
			w.AtomicAdd(n, 1)
		}
	}
	a, b := t.Spawn("w1", inc), t.Spawn("w2", inc)
	joinAll(t, a, b)
	got := t.AtomicLoad(n)
	t.Assert(got == 4, "counter = %d, want 4", got)
}

// lostUpdate is an atomicity violation: every access is locked (so a race
// detector stays silent) but the read-modify-write is not atomic.
func lostUpdate(t *ctest.T) {
	x := t.NewVar("balance", 0)
	mu := t.NewMutex("mu")
	deposit := func(w *ctest.T) {
		w.Lock(mu)
		v := w.Read(x)
		w.Unlock(mu)
		w.Lock(mu)
		w.Write(x, v+1)
		w.Unlock(mu)
	}
	a, b := t.Spawn("w1", deposit), t.Spawn("w2", deposit)
	joinAll(t, a, b)
	got := t.Read(x)
	t.Assert(got == 2, "balance = %d, want 2", got)
}

func lockOrder(t *ctest.T) {
	a, b := t.NewMutex("A"), t.NewMutex("B")
	shared := t.NewVar("shared", 0)
	w1 := t.Spawn("w1", func(w *ctest.T) {
		w.Lock(a)
		w.Lock(b)
		w.Write(shared, 1)
		w.Unlock(b)
		w.Unlock(a)
	})
	w2 := t.Spawn("w2", func(w *ctest.T) {
		w.Lock(b)
		w.Lock(a)
		w.Write(shared, 2)
		w.Unlock(a)
		w.Unlock(b)
	})
	joinAll(t, w1, w2)
}

func missingUnlock(t *ctest.T) {
	mu := t.NewMutex("mu")
	x := t.NewVar("x", 0)
	w1 := t.Spawn("w1", func(w *ctest.T) {
		w.Lock(mu)
		w.Write(x, 1)
		// BUG: returns without unlocking.
	})
	w2 := t.Spawn("w2", func(w *ctest.T) {
		w.Lock(mu)
		w.Write(x, 2)
		w.Unlock(mu)
	})
	joinAll(t, w1, w2)
}

func philosophers(ordered bool) ctest.Program {
	const n = 3
	return func(t *ctest.T) {
		forks := make([]ctest.Mutex, n)
		for i := range forks {
			forks[i] = t.NewMutex(fmt.Sprintf("fork%d", i))
		}
		meals := t.NewVar("meals", 0)
		var hs []ctest.Handle
		for i := 0; i < n; i++ {
			first, second := i, (i+1)%n
			if ordered && first > second {
				first, second = second, first
			}
			hs = append(hs, t.Spawn(fmt.Sprintf("phil%d", i), func(w *ctest.T) {
				w.Lock(forks[first])
				w.Lock(forks[second])
				w.AtomicAdd(meals, 1)
				w.Unlock(forks[second])
				w.Unlock(forks[first])
			}))
		}
		joinAll(t, hs...)
		got := t.AtomicLoad(meals)
		t.Assert(got == n, "meals = %d, want %d", got, n)
	}
}

// flagPublish: the consumer may see the flag and read data, but nothing
// orders the producer's writes before the consumer's reads.
func flagPublish(t *ctest.T) {
	data, flag := t.NewVar("data", 0), t.NewVar("flag", 0)
	p := t.Spawn("producer", func(w *ctest.T) {
		w.Write(data, 42)
		w.Write(flag, 1)
	})
	c := t.Spawn("consumer", func(w *ctest.T) {
		if w.Read(flag) == 1 {
			got := w.Read(data)
			w.Assert(got == 42, "data = %d, want 42", got)
		}
	})
	joinAll(t, p, c)
}

func chanPublish(t *ctest.T) {
	data := t.NewVar("data", 0)
	ready := t.NewChan("ready", 1)
	p := t.Spawn("producer", func(w *ctest.T) {
		w.Write(data, 42)
		w.Send(ready, 1)
	})
	c := t.Spawn("consumer", func(w *ctest.T) {
		w.Recv(ready)
		got := w.Read(data)
		w.Assert(got == 42, "data = %d, want 42", got)
	})
	joinAll(t, p, c)
}

func unbufferedHandoff(t *ctest.T) {
	data := t.NewVar("data", 0)
	req, resp := t.NewChan("req", 0), t.NewChan("resp", 0)
	server := t.Spawn("server", func(w *ctest.T) {
		w.Recv(req)
		w.Write(data, w.Read(data)+1)
		w.Send(resp, 1)
	})
	client := t.Spawn("client", func(w *ctest.T) {
		w.Write(data, 41)
		w.Send(req, 1)
		w.Recv(resp)
		got := w.Read(data)
		w.Assert(got == 42, "data = %d, want 42", got)
	})
	joinAll(t, server, client)
}

// workerPool sends njobs squares-to-compute to workers and collects the
// results only after all jobs are sent. If the result buffer is smaller than
// the number of jobs, workers can block on Send while main blocks on its own
// Send: a classic channel deadlock.
func workerPool(workers, njobs, jobsCap, resultsCap int) ctest.Program {
	return func(t *ctest.T) {
		jobs := t.NewChan("jobs", jobsCap)
		results := t.NewChan("results", resultsCap)
		var hs []ctest.Handle
		for i := 0; i < workers; i++ {
			hs = append(hs, t.Spawn(fmt.Sprintf("worker%d", i), func(w *ctest.T) {
				for {
					v, ok := w.Recv(jobs)
					if !ok {
						return
					}
					w.Send(results, v*v)
				}
			}))
		}
		want := 0
		for j := 1; j <= njobs; j++ {
			t.Send(jobs, j)
			want += j * j
		}
		t.Close(jobs)
		sum := 0
		for j := 0; j < njobs; j++ {
			v, _ := t.Recv(results)
			sum += v
		}
		joinAll(t, hs...)
		t.Assert(sum == want, "sum = %d, want %d", sum, want)
	}
}

func sendOnClosed(t *ctest.T) {
	events := t.NewChan("events", 2)
	prod := t.Spawn("producer", func(w *ctest.T) {
		w.Send(events, 1)
		w.Send(events, 2)
	})
	closer := t.Spawn("closer", func(w *ctest.T) {
		w.Close(events) // BUG: nobody waits for the producer first.
	})
	joinAll(t, prod, closer)
}
