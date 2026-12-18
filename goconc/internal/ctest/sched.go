package ctest

import (
	"fmt"
	"time"

	"goconc/internal/trace"
)

type opKind int

const (
	opSpawn opKind = iota
	opJoin
	opRead
	opWrite
	opLoad
	opAdd
	opLock
	opUnlock
	opSend
	opRecv
	opClose
)

// op is a pending operation a task has submitted and is waiting to execute.
type op struct {
	kind   opKind
	obj    int
	val    int
	target int      // join: task to wait for
	name   string   // spawn: child name
	fn     func(*T) // spawn: child body
}

// reply is what the scheduler hands back when it lets a task proceed.
type reply struct {
	val      int
	ok       bool
	panicMsg string // make the task panic with this message
	abort    bool   // unwind the task silently (the run is over)
}

// event is what a task sends to the scheduler: its next operation, or "done".
type event struct {
	tk       *task
	op       *op
	done     bool
	panicMsg string
}

type task struct {
	id      int
	name    string
	resume  chan reply
	pending *op
	done    bool
}

// object is the state of a variable, mutex or channel.
type object struct {
	kind   trace.ObjKind
	name   string
	val    int   // variable value
	owner  int   // mutex holder, -1 when free
	cap    int   // channel capacity
	buf    []int // channel buffer
	closed bool
}

// abortSignal unwinds a task goroutine when the run ends while it is blocked.
type abortSignal struct{}

// sched is the scheduler. Invariant: whenever the scheduler is deciding what
// to run, every live task is blocked on a pending operation, so exactly one
// goroutine ever runs between two scheduling steps.
type sched struct {
	opts     Options
	strat    Strategy
	events   chan event
	tasks    []*task
	objs     []*object
	tr       trace.Trace
	res      *Result
	step     int
	aborting bool
	fatal    bool // a task panicked; Go would crash the process
}

func (s *sched) newTask(name string) *task {
	tk := &task{id: len(s.tasks), name: name, resume: make(chan reply, 1)}
	s.tasks = append(s.tasks, tk)
	s.tr.Tasks = append(s.tr.Tasks, name)
	return tk
}

func (s *sched) newObj(kind trace.ObjKind, name string, capacity int) int {
	s.objs = append(s.objs, &object{kind: kind, name: name, owner: -1, cap: capacity})
	s.tr.Objs = append(s.tr.Objs, trace.Obj{Kind: kind, Name: name, Cap: capacity})
	return len(s.objs) - 1
}

func (s *sched) emit(tk *task, k trace.Kind, obj, val, aux int) {
	s.tr.Events = append(s.tr.Events, trace.Event{
		Step: s.step, Task: tk.id, Kind: k, Obj: obj, Val: val, Aux: aux,
	})
}

// launch starts the task's goroutine. It runs until its first operation (or
// completion); the caller must then await it.
func (s *sched) launch(tk *task, fn func(*T)) {
	go func() {
		var pm string
		defer func() {
			if r := recover(); r != nil {
				if _, ok := r.(abortSignal); !ok {
					pm = fmt.Sprint(r)
				}
			}
			s.events <- event{tk: tk, done: true, panicMsg: pm}
		}()
		fn(&T{s: s, tk: tk})
	}()
}

// await waits for tk to reach its next operation or finish. It returns false
// if the run must stop because of a harness error.
func (s *sched) await(tk *task) bool {
	select {
	case ev := <-s.events:
		if ev.tk != tk {
			s.res.Err = fmt.Errorf("internal error: event from %q while waiting for %q", ev.tk.name, tk.name)
			return false
		}
		if !ev.done {
			tk.pending = ev.op
			return true
		}
		tk.done = true
		tk.pending = nil
		if !s.aborting {
			s.emit(tk, trace.Done, -1, 0, 0)
			if ev.panicMsg != "" {
				s.res.Panics = append(s.res.Panics, fmt.Sprintf("task %s panicked: %s", tk.name, ev.panicMsg))
				s.fatal = true
			}
		}
		return true
	case <-time.After(s.opts.Timeout):
		s.res.Err = fmt.Errorf("task %q did not reach a modelled operation within %v "+
			"(blocked on a real channel/lock, or looping without scheduling points?)", tk.name, s.opts.Timeout)
		return false
	}
}

func (s *sched) wake(tk *task, r reply) bool {
	tk.resume <- r
	return s.await(tk)
}

func (s *sched) live() []*task {
	var out []*task
	for _, tk := range s.tasks {
		if !tk.done {
			out = append(out, tk)
		}
	}
	return out
}

func (s *sched) loop(p Program) {
	main := s.newTask("main")
	s.launch(main, p)
	if !s.await(main) {
		return
	}
	for s.res.Err == nil {
		live := s.live()
		if len(live) == 0 {
			return
		}
		if s.fatal {
			s.abortAll(live)
			return
		}
		enabled := s.enabled(live)
		if len(enabled) == 0 {
			s.res.Deadlock = s.describeDeadlock(live)
			s.abortAll(live)
			return
		}
		if s.step >= s.opts.MaxSteps {
			s.res.Truncated = true
			s.abortAll(live)
			return
		}
		id := s.strat.Pick(s.step, enabled)
		if !containsInt(enabled, id) {
			s.res.Err = fmt.Errorf("strategy %s picked task %d, which is not enabled %v", s.strat.Name(), id, enabled)
			return
		}
		s.res.Schedule = append(s.res.Schedule, id)
		s.execute(s.tasks[id])
		s.step++
	}
}

// abortAll unwinds every live task so no goroutines leak.
func (s *sched) abortAll(live []*task) {
	s.aborting = true
	for _, tk := range live {
		if !tk.done && !s.wake(tk, reply{abort: true}) {
			return
		}
	}
}

func (s *sched) enabled(live []*task) []int {
	var ids []int
	for _, tk := range live {
		if s.isEnabled(tk) {
			ids = append(ids, tk.id)
		}
	}
	return ids
}

func (s *sched) isEnabled(tk *task) bool {
	o := tk.pending
	switch o.kind {
	case opLock:
		return s.objs[o.obj].owner == -1
	case opJoin:
		return s.tasks[o.target].done
	case opSend:
		c := s.objs[o.obj]
		switch {
		case c.closed:
			return true // will panic
		case c.cap > 0:
			return len(c.buf) < c.cap
		default:
			return s.partner(tk, opRecv, o.obj) != nil
		}
	case opRecv:
		c := s.objs[o.obj]
		switch {
		case c.closed:
			return true
		case c.cap > 0:
			return len(c.buf) > 0
		default:
			return s.partner(tk, opSend, o.obj) != nil
		}
	}
	return true
}

// partner finds another task waiting on the opposite end of an unbuffered
// channel (the lowest task ID, for determinism).
func (s *sched) partner(tk *task, kind opKind, obj int) *task {
	for _, other := range s.tasks {
		if other != tk && !other.done && other.pending != nil &&
			other.pending.kind == kind && other.pending.obj == obj {
			return other
		}
	}
	return nil
}

// execute performs tk's pending operation, then lets tk (and, for an
// unbuffered rendezvous, its partner) run until their next operation.
func (s *sched) execute(tk *task) {
	o := tk.pending
	tk.pending = nil
	var r, pr reply
	var peer *task
	switch o.kind {
	case opSpawn:
		child := s.newTask(o.name)
		s.emit(tk, trace.Fork, -1, 0, child.id)
		s.launch(child, o.fn)
		if !s.await(child) {
			return
		}
		r.val = child.id
	case opJoin:
		s.emit(tk, trace.Join, -1, 0, o.target)
	case opRead:
		v := s.objs[o.obj]
		r.val = v.val
		s.emit(tk, trace.Read, o.obj, v.val, 0)
	case opWrite:
		s.objs[o.obj].val = o.val
		s.emit(tk, trace.Write, o.obj, o.val, 0)
	case opLoad:
		v := s.objs[o.obj]
		r.val = v.val
		s.emit(tk, trace.AtomicLoad, o.obj, v.val, 0)
	case opAdd:
		v := s.objs[o.obj]
		v.val += o.val
		r.val = v.val
		s.emit(tk, trace.AtomicAdd, o.obj, v.val, 0)
	case opLock:
		s.objs[o.obj].owner = tk.id
		s.emit(tk, trace.Lock, o.obj, 0, 0)
	case opUnlock:
		m := s.objs[o.obj]
		if m.owner != tk.id {
			r.panicMsg = fmt.Sprintf("unlock of mutex %s that this task does not hold", m.name)
			break
		}
		m.owner = -1
		s.emit(tk, trace.Unlock, o.obj, 0, 0)
	case opSend:
		c := s.objs[o.obj]
		switch {
		case c.closed:
			r.panicMsg = "send on closed channel " + c.name
		case c.cap > 0:
			c.buf = append(c.buf, o.val)
			s.emit(tk, trace.Send, o.obj, o.val, 0)
		default: // unbuffered: rendezvous with a waiting receiver
			rcv := s.partner(tk, opRecv, o.obj)
			s.emit(tk, trace.Send, o.obj, o.val, 0)
			s.emit(rcv, trace.Recv, o.obj, o.val, 1)
			rcv.pending = nil
			peer, pr = rcv, reply{val: o.val, ok: true}
		}
	case opRecv:
		c := s.objs[o.obj]
		switch {
		case c.cap > 0 && len(c.buf) > 0:
			v := c.buf[0]
			c.buf = c.buf[1:]
			s.emit(tk, trace.Recv, o.obj, v, 1)
			r.val, r.ok = v, true
		case c.closed:
			s.emit(tk, trace.Recv, o.obj, 0, 0)
		default: // unbuffered: rendezvous with a waiting sender
			snd := s.partner(tk, opSend, o.obj)
			v := snd.pending.val
			s.emit(snd, trace.Send, o.obj, v, 0)
			s.emit(tk, trace.Recv, o.obj, v, 1)
			snd.pending = nil
			r.val, r.ok = v, true
			peer = snd
		}
	case opClose:
		c := s.objs[o.obj]
		if c.closed {
			r.panicMsg = "close of closed channel " + c.name
			break
		}
		c.closed = true
		s.emit(tk, trace.Close, o.obj, 0, 0)
	}
	if !s.wake(tk, r) {
		return
	}
	if peer != nil {
		s.wake(peer, pr)
	}
}

func (s *sched) describeDeadlock(live []*task) []string {
	var lines []string
	for _, tk := range live {
		o := tk.pending
		var what string
		switch o.kind {
		case opLock:
			holder := "nobody"
			if h := s.objs[o.obj].owner; h >= 0 {
				holder = s.tasks[h].name
			}
			what = fmt.Sprintf("blocked on Lock(%s), held by %s", s.objs[o.obj].name, holder)
		case opJoin:
			what = fmt.Sprintf("blocked joining %s", s.tasks[o.target].name)
		case opSend:
			what = fmt.Sprintf("blocked on Send(%s)", s.objs[o.obj].name)
		case opRecv:
			what = fmt.Sprintf("blocked on Recv(%s)", s.objs[o.obj].name)
		default:
			what = "blocked"
		}
		lines = append(lines, fmt.Sprintf("%s %s", tk.name, what))
	}
	return lines
}

func containsInt(xs []int, x int) bool {
	for _, v := range xs {
		if v == x {
			return true
		}
	}
	return false
}
