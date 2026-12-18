# goconc: a small controlled-concurrency testing toolkit in Go

`goconc` is a from-scratch, standard-library-only project about **finding
concurrency bugs by controlling the scheduler**. It was built as a
study project around the problems of testing and bug detection
for concurrent Go programs - controlled scheduling, before/after race
detection, benchmark suites with seeded bugs, and measuring how well different
tools find them.

It is an independent project. 

```
go 1.24, no third-party dependencies
```

## Quick start

```sh
make test          # unit + integration tests
make race          # the same tests under Go's built-in race detector (TSan-based)
make bench         # score every benchmark under both strategies
go run ./cmd/goconc list
```

## Layout

```
cmd/goconc/            CLI (list, run, bench, scan)
internal/vc/           vector clocks
internal/trace/        event/trace types and pretty-printer
internal/detect/       happens-before race detector
internal/ctest/        controlled scheduler, strategies, exploration harness
internal/suite/        14 benchmark programs with seeded bugs
internal/scan/         AST-based static checks (+ testdata/bad_sync.go demo)
```

### A race is reported even when the output is correct

```
$ goconc run -prog flag-publish -seed 1 -trace
   0  main       fork producer
   1  producer   write       data <- 42
   2  producer   write       flag <- 1
   ...
   4  consumer   read        flag -> 1
   6  consumer   read        data -> 42

result:   BUG (race)
  data race on "flag": write by producer (step 2) is unordered with read by consumer (step 4)
  data race on "data": write by producer (step 1) is unordered with read by consumer (step 6)
```

The consumer saw the right value in this schedule, but nothing orders the
producer's writes before the consumer's reads, so a happens-before detector
flags it. That is the main advantage over "run it and check the output".

### Static scan

```
$ goconc scan internal/scan/testdata/bad_sync.go
bad_sync.go:15:2: GC002: c.mu.Lock() has no matching Unlock() in Put; use `defer c.mu.Unlock()` or unlock on every path
bad_sync.go:24:4: GC001: wg.Add is called inside the goroutine it counts; call Add before the go statement so Wait cannot return early
bad_sync.go:32:15: GC003: sync.Mutex is passed by value to Snapshot; pass a pointer instead
```

## How it works

### 1. Controlled execution

A test program is written against the `*ctest.T` API instead of using real
goroutines and `sync` types:

```go
func lostUpdate(t *ctest.T) {
    x, mu := t.NewVar("balance", 0), t.NewMutex("mu")
    deposit := func(w *ctest.T) {
        w.Lock(mu);   v := w.Read(x);  w.Unlock(mu)   // each access is locked...
        w.Lock(mu);   w.Write(x, v+1); w.Unlock(mu)   // ...but not together
    }
    a, b := t.Spawn("w1", deposit), t.Spawn("w2", deposit)
    t.Join(a); t.Join(b)
    t.Assert(t.Read(x) == 2, "lost an update")
}
```

Every `*T` method submits an *operation* to the scheduler and blocks. When all
live tasks are blocked on a pending operation, the scheduler computes which
operations are **enabled** (a `Lock` is enabled only if the mutex is free, a
`Recv` only if the buffer is non-empty, a `Join` only if the target finished,
...), asks the strategy to pick one, executes it, and lets that single task run
to its next operation. Because only one goroutine ever runs between two
scheduling steps, runs are deterministic given the strategy's seed.

If no task is enabled but some are alive, that is a **deadlock**. If a task
never reaches another modelled operation (it blocks on a real channel, say),
the run fails with a harness error after a timeout.

Unbuffered channels are modelled as a rendezvous: a send is enabled only when
a receiver is waiting, and both sides advance together.

### 2. Happens-before race detection

The recorded trace is replayed through a vector-clock analysis (in the style of
DJIT+/FastTrack). Per task it keeps a clock; synchronization events merge
clocks:

- **fork / join**: child starts with the parent's clock; joiner absorbs the child's final clock
- **mutex**: `Unlock` publishes the clock, the next `Lock` absorbs it
- **channels**: send â matching receive; the k-th receive â the (k+cap)-th send; for unbuffered channels the receive also happens before the send completes; close â a receive that observes it
- **atomics**: atomic operations on one variable synchronize with each other and are never reported as races

Two plain accesses to a variable, at least one a write, with incomparable
clocks are a data race. Reports are de-duplicated per (variable, task pair,
access kinds).

### 3. Scheduling strategies

- **Random**: pick uniformly among enabled tasks. Simple and strong on small programs.
- **PCT**: random distinct priorities; the highest-priority enabled task always runs; at `d-1` random steps the running task is demoted. Designed to find bugs that need only `d` ordering constraints with a provable probability even in long executions.
- **Replay**: follow a recorded schedule exactly.

## Results on the benchmark suite

`goconc bench -seeds 300`: each program is run under 300 fixed seeds per
strategy. The RANDOM/PCT columns count schedules that exposed *any* bug.

```
PROGRAM               EXPECTED  RANDOM   PCT(d=3)  FOUND        STATUS
racy-counter          race      300/300  300/300   assert,race  ok
mutex-counter         none      0/300    0/300     -            ok
atomic-counter        none      0/300    0/300     -            ok
lost-update           assert    144/300  73/300    assert       ok
lock-order            deadlock  113/300  21/300    deadlock     ok
missing-unlock        deadlock  215/300  193/300   deadlock     ok
philosophers-naive    deadlock  58/300   10/300    deadlock     ok
philosophers-ordered  none      0/300    0/300     -            ok
flag-publish          race      300/300  300/300   race         ok
chan-publish          none      0/300    0/300     -            ok
unbuffered-handoff    none      0/300    0/300     -            ok
worker-pool           none      0/300    0/300     -            ok
worker-pool-tight     deadlock  300/300  300/300   deadlock     ok
send-on-closed        panic     151/300  119/300   panic        ok

14/14 programs behaved as expected
```

What the table shows:

- **No false alarms** on the six correct programs, including ones that are subtle for a naive detector (publication through a channel, unbuffered request/response, ordered lock acquisition).
- **Races are found in every schedule** (300/300), because detection is based on missing happens-before edges, not on a bad outcome.
- **Schedule-dependent bugs** (lost update, lock-order deadlock, dining philosophers, send-on-closed) are found only by some schedules, so *how* you explore matters. `lost-update` is race-free, so a pure race detector would never report it; only the assertion does.
- **PCT did worse than uniform random here.** This is a result, not a bug to hide: the programs are tiny (tens of steps), where random interleaving at every step is already effective, while PCT keeps one task running until a change point. A depth sweep on `philosophers-naive` agrees with the theory (that bug needs several preemptions): PCT finds it in 0, 2, 10 and 16 of 300 schedules for depth 1, 2, 3 and 5, against 58 for random. PCT is meant for long executions where uniform random's chance of hitting a specific ordering collapses; this suite does not exercise that regime.


## Testing

`make test` runs 75 tests (counting subtests), including:

- hand-built traces for each happens-before rule in the detector (and its negative case);
- determinism and exact replay of buggy schedules;
- deadlock descriptions, channel semantics (FIFO, blocking when full, close, rendezvous), runaway programs, and tasks blocked outside the model;
- a table-driven check that every benchmark is classified correctly by both strategies, and that the project's own code is clean under `goconc scan`.

Run `make race` to execute everything under Go's race detector as well.

## Limitations (deliberate, to keep it small)

- **Sequentially consistent model.** Weak-memory effects (reordering a store past a load) are not modelled, so the `flag-publish` race is detected as a missing happens-before edge, not as a stale read.
- **Shared state is `int` variables only**, and only operations made through `*ctest.T` are scheduling points. Programs must be rewritten against the API; real Go code is not instrumented. There is no `select`, `sync.WaitGroup`, `RWMutex`, `Cond`, or timers.
- **Exploration is sampling, not systematic.** There is no exhaustive search, partial-order reduction, or bounded-preemption enumeration, so "not found" never means "correct".
- **Detector scope.** Races are reported per variable; no lock-set analysis and no race-free proof.
- **Scanner is syntactic and name-based.** It resolves `sync` types by declared names, not by type checking. `GC002` only asks whether *some* matching unlock exists in the function, so a lock released on only some paths is not caught. Expect false positives and negatives.

## Ideas for extending it

1. **Instrument real Go code**: use `go/ast` rewriting or the compiler toolchain to turn `sync.Mutex`, channels and `go` statements into scheduler calls, so ordinary Go programs can be explored.
2. **Systematic exploration**: add bounded-preemption search and a happens-before-based partial-order reduction, then compare against random and PCT on the same suite.
3. **Formalize the model**: state the happens-before rules above and the detector's soundness claim ("every reported pair is concurrent") in a proof assistant such as Lean, Rocq or Isabelle/HOL.
4. **More bug classes**: `select`, `WaitGroup` misuse, send/receive mismatches, and context-cancellation races.
5. **LLM-assisted workflows**: use a model to propose reduced test programs or explanations for a recorded failing schedule, and score its output against this suite.
