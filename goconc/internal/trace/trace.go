// Package trace defines the event log produced by a controlled execution.
//
// A trace is a total order of visible operations (the schedule that was
// actually executed). Analyses such as the race detector consume traces and do
// not need to know how they were produced.
package trace

import (
	"fmt"
	"strings"
)

// Kind is the type of a visible operation.
type Kind int

const (
	Fork       Kind = iota // Task starts task Aux
	Join                   // Task waits for task Aux to finish
	Done                   // Task finished
	Read                   // plain read of variable Obj, value Val
	Write                  // plain write of variable Obj, value Val
	AtomicLoad             // atomic load of variable Obj
	AtomicAdd              // atomic add on variable Obj, new value Val
	Lock                   // acquire mutex Obj
	Unlock                 // release mutex Obj
	Send                   // send Val on channel Obj
	Recv                   // receive on channel Obj; Aux=1 value, Aux=0 closed
	Close                  // close channel Obj
)

var kindNames = [...]string{
	"fork", "join", "done", "read", "write", "atomic-load", "atomic-add",
	"lock", "unlock", "send", "recv", "close",
}

func (k Kind) String() string {
	if int(k) < len(kindNames) {
		return kindNames[k]
	}
	return fmt.Sprintf("kind(%d)", int(k))
}

// ObjKind says what sort of shared object an Obj is.
type ObjKind int

const (
	VarObj ObjKind = iota
	MutexObj
	ChanObj
)

// Obj describes a shared object that events refer to by index.
type Obj struct {
	Kind ObjKind
	Name string
	Cap  int // channel capacity (0 = unbuffered)
}

// Event is one visible operation executed by a task.
type Event struct {
	Step int  // scheduling step in which the event happened
	Task int  // executing task
	Kind Kind // what it did
	Obj  int  // object index, or -1
	Val  int  // value read/written/sent/received
	Aux  int  // other task for Fork/Join; ok-flag for Recv
}

// Trace is a recorded execution.
type Trace struct {
	Tasks  []string // task names, indexed by task ID (0 is main)
	Objs   []Obj    // shared objects, indexed by object ID
	Events []Event
}

// TaskName returns the display name of a task.
func (tr *Trace) TaskName(id int) string {
	if id >= 0 && id < len(tr.Tasks) {
		return tr.Tasks[id]
	}
	return fmt.Sprintf("task%d", id)
}

// ObjName returns the display name of an object.
func (tr *Trace) ObjName(id int) string {
	if id >= 0 && id < len(tr.Objs) {
		return tr.Objs[id].Name
	}
	return fmt.Sprintf("obj%d", id)
}

// Format renders one event as a single line.
func (tr *Trace) Format(e Event) string {
	var what string
	switch e.Kind {
	case Fork:
		what = "fork " + tr.TaskName(e.Aux)
	case Join:
		what = "join " + tr.TaskName(e.Aux)
	case Done:
		what = "done"
	case Read:
		what = fmt.Sprintf("read        %s -> %d", tr.ObjName(e.Obj), e.Val)
	case Write:
		what = fmt.Sprintf("write       %s <- %d", tr.ObjName(e.Obj), e.Val)
	case AtomicLoad:
		what = fmt.Sprintf("atomic-load %s -> %d", tr.ObjName(e.Obj), e.Val)
	case AtomicAdd:
		what = fmt.Sprintf("atomic-add  %s = %d", tr.ObjName(e.Obj), e.Val)
	case Lock:
		what = "lock        " + tr.ObjName(e.Obj)
	case Unlock:
		what = "unlock      " + tr.ObjName(e.Obj)
	case Send:
		what = fmt.Sprintf("send        %s <- %d", tr.ObjName(e.Obj), e.Val)
	case Recv:
		if e.Aux == 1 {
			what = fmt.Sprintf("recv        %s -> %d", tr.ObjName(e.Obj), e.Val)
		} else {
			what = fmt.Sprintf("recv        %s -> (closed)", tr.ObjName(e.Obj))
		}
	case Close:
		what = "close       " + tr.ObjName(e.Obj)
	default:
		what = e.Kind.String()
	}
	return fmt.Sprintf("%4d  %-10s %s", e.Step, tr.TaskName(e.Task), what)
}

// String renders the whole trace, one event per line.
func (tr *Trace) String() string {
	lines := make([]string, len(tr.Events))
	for i, e := range tr.Events {
		lines[i] = tr.Format(e)
	}
	return strings.Join(lines, "\n")
}
