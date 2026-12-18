// Package ctest is a small controlled-concurrency testing runtime.
//
// A Program is written against the *T API instead of using real goroutines,
// sync.Mutex or channels. Every visible operation (shared reads and writes,
// lock/unlock, channel operations, spawn/join) is a scheduling point. The
// runtime executes exactly one task at a time and lets a Strategy decide which
// enabled task runs next, so an interleaving is fully determined by the
// strategy's seed and can be replayed exactly.
//
// Each run records a trace, which is then analysed for data races
// (internal/detect). The runtime itself detects deadlocks, assertion failures
// and panics.
//
// Model limitations: the memory model is sequentially consistent, shared
// state is limited to int variables, and only operations made through *T are
// scheduling points.
package ctest

import (
	"fmt"
	"slices"
	"time"

	"goconc/internal/detect"
	"goconc/internal/trace"
)

// Bug kinds reported by Result.Kinds.
const (
	KindRace     = "race"
	KindDeadlock = "deadlock"
	KindAssert   = "assert"
	KindPanic    = "panic"
)

// Program is the entry point of a test program; it runs as task "main".
type Program func(t *T)

// Options configure a single run.
type Options struct {
	Strategy Strategy      // scheduling strategy (default: Random with seed 1)
	MaxSteps int           // abort after this many scheduling steps (default 10000)
	Timeout  time.Duration // max wall time a task may run between operations (default 2s)
}

// Result is the outcome of one run.
type Result struct {
	Trace     trace.Trace
	Schedule  []int         // task chosen at each step; feed to NewReplay to reproduce
	Races     []detect.Race // data races found in the trace
	Deadlock  []string      // one line per blocked task, empty if no deadlock
	Failures  []string      // failed assertions
	Panics    []string      // tasks that panicked (including misuse such as unlocking an unlocked mutex)
	Truncated bool          // run stopped at MaxSteps
	Err       error         // harness problem, e.g. a task blocked on something outside the model
}

// Kinds lists the kinds of bug exposed by this run.
func (r *Result) Kinds() []string {
	var k []string
	if len(r.Races) > 0 {
		k = append(k, KindRace)
	}
	if len(r.Deadlock) > 0 {
		k = append(k, KindDeadlock)
	}
	if len(r.Failures) > 0 {
		k = append(k, KindAssert)
	}
	if len(r.Panics) > 0 {
		k = append(k, KindPanic)
	}
	return k
}

// Buggy reports whether the run exposed any bug.
func (r *Result) Buggy() bool { return len(r.Kinds()) > 0 }

// Has reports whether the run exposed a bug of the given kind.
func (r *Result) Has(kind string) bool { return slices.Contains(r.Kinds(), kind) }

// Typed handles keep variables, mutexes and channels from being mixed up.
type (
	Var    struct{ id int }
	Mutex  struct{ id int }
	Chan   struct{ id int }
	Handle struct{ id int } // a spawned task
)

// T is a task's view of the runtime. Each task receives its own *T and must
// not share it with other tasks.
type T struct {
	s  *sched
	tk *task
}

// Name returns the task's name.
func (t *T) Name() string { return t.tk.name }

// call submits an operation and blocks until the scheduler executes it.
func (t *T) call(o *op) reply {
	t.s.events <- event{tk: t.tk, op: o}
	r := <-t.tk.resume
	if r.abort {
		panic(abortSignal{})
	}
	if r.panicMsg != "" {
		panic(r.panicMsg)
	}
	return r
}

// NewVar creates a shared integer variable. Creating objects is not a
// scheduling point.
func (t *T) NewVar(name string, init int) Var {
	id := t.s.newObj(trace.VarObj, name, 0)
	t.s.objs[id].val = init
	return Var{id}
}

// NewMutex creates a mutex.
func (t *T) NewMutex(name string) Mutex { return Mutex{t.s.newObj(trace.MutexObj, name, 0)} }

// NewChan creates a channel; capacity 0 means unbuffered.
func (t *T) NewChan(name string, capacity int) Chan {
	if capacity < 0 {
		panic("ctest: negative channel capacity")
	}
	return Chan{t.s.newObj(trace.ChanObj, name, capacity)}
}

// Spawn starts a new task, like `go fn()`.
func (t *T) Spawn(name string, fn func(*T)) Handle {
	r := t.call(&op{kind: opSpawn, name: name, fn: fn})
	return Handle{r.val}
}

// Join blocks until the task has finished (like waiting on a WaitGroup).
func (t *T) Join(h Handle) { t.call(&op{kind: opJoin, target: h.id}) }

// Read is a plain (unsynchronized) read of v.
func (t *T) Read(v Var) int { return t.call(&op{kind: opRead, obj: v.id}).val }

// Write is a plain (unsynchronized) write of x to v.
func (t *T) Write(v Var, x int) { t.call(&op{kind: opWrite, obj: v.id, val: x}) }

// AtomicLoad reads v atomically.
func (t *T) AtomicLoad(v Var) int { return t.call(&op{kind: opLoad, obj: v.id}).val }

// AtomicAdd atomically adds d to v and returns the new value.
func (t *T) AtomicAdd(v Var, d int) int { return t.call(&op{kind: opAdd, obj: v.id, val: d}).val }

// Lock acquires m, blocking while another task holds it. Mutexes are not
// reentrant.
func (t *T) Lock(m Mutex) { t.call(&op{kind: opLock, obj: m.id}) }

// Unlock releases m. Unlocking a mutex the task does not hold panics, as in Go.
func (t *T) Unlock(m Mutex) { t.call(&op{kind: opUnlock, obj: m.id}) }

// Send sends x on c, blocking while the buffer is full (or, for an unbuffered
// channel, until a receiver is waiting). Sending on a closed channel panics.
func (t *T) Send(c Chan, x int) { t.call(&op{kind: opSend, obj: c.id, val: x}) }

// Recv receives from c. ok is false if c is closed and drained.
func (t *T) Recv(c Chan) (v int, ok bool) {
	r := t.call(&op{kind: opRecv, obj: c.id})
	return r.val, r.ok
}

// Close closes c. Closing a closed channel panics.
func (t *T) Close(c Chan) { t.call(&op{kind: opClose, obj: c.id}) }

// Assert records a failure (without stopping the task) if cond is false.
func (t *T) Assert(cond bool, format string, args ...any) {
	if !cond {
		t.Failf(format, args...)
	}
}

// Failf records a failure without stopping the task.
func (t *T) Failf(format string, args ...any) {
	t.s.res.Failures = append(t.s.res.Failures,
		fmt.Sprintf("%s: %s", t.tk.name, fmt.Sprintf(format, args...)))
}

// Run executes p once under the given options.
func Run(p Program, o Options) *Result {
	if o.MaxSteps <= 0 {
		o.MaxSteps = 10000
	}
	if o.Timeout <= 0 {
		o.Timeout = 2 * time.Second
	}
	if o.Strategy == nil {
		o.Strategy = NewRandom(1)
	}
	s := &sched{opts: o, strat: o.Strategy, events: make(chan event), res: &Result{}}
	s.loop(p)
	s.res.Trace = s.tr
	s.res.Races = detect.Races(&s.res.Trace)
	return s.res
}
