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
