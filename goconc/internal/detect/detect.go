// Package detect finds data races in a recorded trace using a vector-clock
// happens-before analysis (in the style of DJIT+/FastTrack).
//
// Happens-before edges follow the Go memory model:
//
//   - program order within a task
//   - fork: everything before `go` happens before the child starts
//   - join: a task's last event happens before the joiner continues
//   - mutex: Unlock happens before the next Lock of the same mutex
//   - channels: a send happens before the matching receive completes; the
//     k-th receive happens before the (k+cap)-th send completes (for an
//     unbuffered channel, the receive happens before the send completes);
//     close happens before a receive that observes the close
//   - atomics: every atomic operation on a variable synchronizes with the next
//
// Two plain accesses to the same variable, at least one a write, that are not
// ordered by these edges form a data race.
package detect

import (
	"fmt"
	"maps"
	"slices"

	"goconc/internal/trace"
	"goconc/internal/vc"
)

// Access describes one side of a race.
type Access struct {
	Step int
	Task string
	Kind trace.Kind
}

// Race is a pair of unordered conflicting accesses to one variable.
type Race struct {
	Var    string
	First  Access // the earlier access in the trace
	Second Access // the later access in the trace
}

func (r Race) String() string {
	return fmt.Sprintf("data race on %q: %s by %s (step %d) is unordered with %s by %s (step %d)",
		r.Var, r.First.Kind, r.First.Task, r.First.Step,
		r.Second.Kind, r.Second.Task, r.Second.Step)
}

// epoch is a (task, clock) pair identifying a single earlier access.
type epoch struct{ task, clock, step int }

type varState struct {
	write *epoch
	reads map[int]epoch // last read per task since the last write
}

type msg struct {
	task int
	clk  vc.VC
}

type chanState struct {
	queue      []msg   // messages sent but not yet received
	sends      int     // number of sends so far
	recvClocks []vc.VC // clock of each receive, in order
	closed     vc.VC   // clock of the close, if any
}

type detector struct {
	tr     *trace.Trace
	clock  map[int]vc.VC // current clock per task
	final  map[int]vc.VC // clock of each finished task
	locks  map[int]vc.VC // clock of the last Unlock per mutex
	atomic map[int]vc.VC // clock of the last atomic op per variable
	vars   map[int]*varState
	chans  map[int]*chanState
	seen   map[string]bool
	races  []Race
}

// Races analyses tr and returns the data races it contains, in trace order.
// Each distinct (variable, task pair, access kinds) combination is reported
// once.
func Races(tr *trace.Trace) []Race {
	d := &detector{
		tr:     tr,
		clock:  map[int]vc.VC{},
		final:  map[int]vc.VC{},
		locks:  map[int]vc.VC{},
		atomic: map[int]vc.VC{},
		vars:   map[int]*varState{},
		chans:  map[int]*chanState{},
		seen:   map[string]bool{},
	}
	for _, e := range tr.Events {
		d.handle(e)
	}
	return d.races
}

// c returns the current clock of a task, creating the initial clock lazily.
func (d *detector) c(task int) vc.VC {
	if v, ok := d.clock[task]; ok {
		return v
	}
	v := vc.VC(nil).Inc(task)
	d.clock[task] = v
	return v
}

func (d *detector) ch(obj int) *chanState {
	cs := d.chans[obj]
	if cs == nil {
		cs = &chanState{}
		d.chans[obj] = cs
	}
	return cs
}

func (d *detector) handle(e trace.Event) {
	t := e.Task
	c := d.c(t)
	switch e.Kind {
	case trace.Fork:
		d.clock[e.Aux] = c.Inc(e.Aux) // child inherits the parent's history
		d.clock[t] = c.Inc(t)
	case trace.Done:
		d.final[t] = c
	case trace.Join:
		d.clock[t] = c.Join(d.final[e.Aux])
	case trace.Lock:
		d.clock[t] = c.Join(d.locks[e.Obj])
	case trace.Unlock:
		d.locks[e.Obj] = c
		d.clock[t] = c.Inc(t)
	case trace.AtomicLoad:
		d.clock[t] = c.Join(d.atomic[e.Obj])
	case trace.AtomicAdd:
		c = c.Join(d.atomic[e.Obj])
		d.atomic[e.Obj] = c
		d.clock[t] = c.Inc(t)
	case trace.Send:
		d.send(e, c)
	case trace.Recv:
		d.recv(e, c)
	case trace.Close:
		d.ch(e.Obj).closed = c
		d.clock[t] = c.Inc(t)
	case trace.Read, trace.Write:
		d.access(e, c)
	}
}

func (d *detector) send(e trace.Event, c vc.VC) {
	cs := d.ch(e.Obj)
	capacity := d.tr.Objs[e.Obj].Cap
	n := cs.sends
	cs.sends++
	// The (n-cap)-th receive happens before this send completes.
	if capacity > 0 && n >= capacity && n-capacity < len(cs.recvClocks) {
		c = c.Join(cs.recvClocks[n-capacity])
	}
	cs.queue = append(cs.queue, msg{task: e.Task, clk: c})
	d.clock[e.Task] = c.Inc(e.Task)
}

func (d *detector) recv(e trace.Event, c vc.VC) {
	cs := d.ch(e.Obj)
	t := e.Task
	if e.Aux == 0 { // receive observed a closed channel
		d.clock[t] = c.Join(cs.closed).Inc(t)
		return
	}
	if len(cs.queue) == 0 { // malformed trace; be lenient
		return
	}
	m := cs.queue[0]
	cs.queue = cs.queue[1:]
	pre := c
	c = c.Join(m.clk)
	if d.tr.Objs[e.Obj].Cap == 0 {
		// Unbuffered: the receive happens before the send completes.
		d.clock[m.task] = d.c(m.task).Join(pre)
	}
	cs.recvClocks = append(cs.recvClocks, c)
	d.clock[t] = c.Inc(t)
}

func (d *detector) access(e trace.Event, c vc.VC) {
	t := e.Task
	vs := d.vars[e.Obj]
	if vs == nil {
		vs = &varState{reads: map[int]epoch{}}
		d.vars[e.Obj] = vs
	}
	cur := epoch{task: t, clock: c.Get(t), step: e.Step}
	// An earlier access by another task is ordered before us only if our clock
	// has already seen its epoch.
	if w := vs.write; w != nil && w.task != t && w.clock > c.Get(w.task) {
		d.report(e, *w, trace.Write)
	}
	if e.Kind == trace.Write {
		for _, rt := range slices.Sorted(maps.Keys(vs.reads)) {
			if r := vs.reads[rt]; rt != t && r.clock > c.Get(rt) {
				d.report(e, r, trace.Read)
			}
		}
		vs.write = &cur
		vs.reads = map[int]epoch{}
	} else {
		vs.reads[t] = cur
	}
}

func (d *detector) report(e trace.Event, prev epoch, prevKind trace.Kind) {
	a, b := prev.task, e.Task
	if a > b {
		a, b = b, a
	}
	key := fmt.Sprintf("%d/%d/%d/%v/%v", e.Obj, a, b, prevKind, e.Kind)
	if d.seen[key] {
		return
	}
	d.seen[key] = true
	d.races = append(d.races, Race{
		Var:    d.tr.ObjName(e.Obj),
		First:  Access{Step: prev.step, Task: d.tr.TaskName(prev.task), Kind: prevKind},
		Second: Access{Step: e.Step, Task: d.tr.TaskName(e.Task), Kind: e.Kind},
	})
}
