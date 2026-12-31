package php

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
)

// Only exceptions carry this storage. The previous object stays local to
// this PHP session. A snapshot crossing into Go never owns a PHP handle.
type throwable struct {
	data     Error
	previous Value
}

const maxTrace = 32
const maxPrevious = 64

func (e *Error) snapshot() *Error {
	root := *e
	out := &root
	for i := 0; ; i++ {
		out.Trace = slices.Clone(out.Trace)
		if detail, ok := out.Cause.(*LimitError); ok && detail != nil {
			clone := *detail
			out.Cause = &clone
		}
		if out.thrown.IsNull() {
			// A second copy (LastError, observer) must also detach every
			// previously materialized node, not just the outer stack.
			if out.Previous == nil || i >= maxPrevious {
				out.Previous = nil
				break
			}
			prev := *out.Previous
			out.Previous = &prev
			out = &prev
			continue
		}
		prev := out.thrown.obj().exception.previous
		out.thrown = Null()
		if prev.IsNull() || i >= maxPrevious {
			break
		}
		next := prev.obj().exception.data
		next.thrown = prev
		out.Previous = &next
		out = &next
	}
	return &root
}

// Capture the call sites, including generators while they are running.
// An exception may cross several handlers or be rethrown at another site.
func (e *Error) locate(f *frame) {
	if e.Line == 0 && e.File == "" {
		e.File, e.Line = f.fn.file, f.line
	}
	if e.Trace != nil || e.fatal() {
		return
	}
	n := 0
	for p := f; p.caller != nil && n < maxTrace; p = p.caller {
		n++
	}
	e.Trace = make([]TraceFrame, n)
	for i := range e.Trace {
		parent := f.caller
		t := &e.Trace[i]
		t.File, t.Line, t.Function = parent.fn.file, parent.line, f.fn.name
		if f.class != nil {
			t.Class, t.Type = f.class.name, "::"
			if f.self.kind == KindObject {
				t.Type = "->"
			}
		}
		f = parent
	}
}

func (r *run) attachThrowable(o *object, data Error) {
	r.alloc(224 + 80*len(data.Trace))
	data.thrown, data.fromPHP = Null(), true
	o.exception = &throwable{data: data}
}

func (r *run) initThrowable(o *object, a arguments, f *frame) {
	if len(a.values) > 3 {
		fail("ArgumentCountError", "%s::__construct() expects at most 3 arguments", o.class.name)
	}
	var seen [3]bool
	var values [3]Value
	named := false
	for i, v := range a.values {
		param := i
		switch name := a.name(i); name {
		case "":
			if a.named(i) {
				fail("Error", "unknown empty named parameter")
			}
			if named {
				fail("Error", "positional argument after named argument")
			}
		case "message":
			named, param = true, 0
		case "code":
			named, param = true, 1
		case "previous":
			named, param = true, 2
		default:
			fail("Error", "unknown named parameter $%s", name)
		}
		if seen[param] {
			fail("Error", "duplicate exception constructor argument")
		}
		values[param], seen[param] = v, true
	}
	ex := o.exception
	strict := !a.callback && f != nil && f.fn.strict
	message, code := ex.data.Message, ex.data.Code
	if seen[0] {
		if values[0].kind == KindObject && !strict {
			message = r.text(values[0])
		} else {
			message = r.coerce(values[0], "string", strict, f).str()
		}
	}
	if seen[1] {
		code = r.coerce(values[1], "int", strict, f).Int()
	}
	if prev := values[2]; !prev.IsNull() {
		if prev.kind != KindObject || !prev.obj().class.throwable {
			fail("TypeError", "previous must be a Throwable or null")
		}
		// A repeated constructor call can otherwise create a cycle.
		if o == prev.obj() {
			fail("Error", "cyclic previous exception")
		}
		if ex.previous != prev {
			for p := prev.obj().exception.previous; !p.IsNull(); p = p.obj().exception.previous {
				r.step(1)
				if p.obj() == o {
					fail("Error", "cyclic previous exception")
				}
			}
			ex.previous = prev
		}
	}
	ex.data.Message, ex.data.Code = message, code
}

func (r *run) throwableMethod(o *object, name string, a arguments, f *frame) (Value, bool) {
	ex := o.exception
	switch name {
	case "__construct":
		r.initThrowable(o, a, f)
		return Null(), true
	case "__tostring", "getmessage", "getcode", "getfile", "getline", "getprevious", "gettrace", "gettraceasstring":
		if len(a.values) != 0 {
			fail("ArgumentCountError", "%s::%s() expects 0 arguments", o.class.name, name)
		}
	default:
		return Null(), false
	}
	switch name {
	case "getmessage":
		return String(ex.data.Message), true
	case "getcode":
		return Int(ex.data.Code), true
	case "getfile":
		return String(ex.data.File), true
	case "getline":
		return Int(int64(ex.data.Line)), true
	case "getprevious":
		return ex.previous, true
	case "gettrace":
		return r.traceArray(ex.data.Trace), true
	case "__tostring":
		return r.throwableString(o), true
	default:
		var b strings.Builder
		r.writeTrace(&b, ex.data.Trace)
		return String(b.String()), true
	}
}

func (r *run) writeTrace(b *strings.Builder, trace []TraceFrame) {
	for i, t := range trace {
		r.alloc(64 + len(t.File) + len(t.Class) + len(t.Function))
		r.byteWork(len(t.File) + len(t.Class) + len(t.Function))
		fmt.Fprintf(b, "#%d ", i)
		r.writeCharged(b, t.File)
		fmt.Fprintf(b, "(%d): ", t.Line)
		r.writeCharged(b, t.Class)
		b.WriteString(t.Type)
		r.writeCharged(b, t.Function)
		b.WriteString("()\n")
	}
	r.alloc(32)
	fmt.Fprintf(b, "#%d {main}", len(trace))
}

// Use only script-visible fields. In particular never format Error.Cause,
// Go callback arguments or host stack frames. Walk previous iteratively.
func (r *run) throwableString(o *object) Value {
	var chain []*object
	for {
		r.step(1)
		r.alloc(8)
		chain = append(chain, o)
		prev := o.exception.previous
		if prev.IsNull() {
			break
		}
		o = prev.obj()
	}
	var out strings.Builder
	for i := len(chain) - 1; i >= 0; i-- {
		r.step(1)
		if i != len(chain)-1 {
			r.writeText(&out, "\n\nNext ")
		}
		e := &chain[i].exception.data
		r.writeText(&out, chain[i].class.name)
		if e.Message != "" {
			r.writeText(&out, ": ")
			r.writeText(&out, e.Message)
		}
		r.writeText(&out, " in ")
		r.writeText(&out, e.File)
		r.writeText(&out, ":"+strconv.Itoa(e.Line)+"\nStack trace:\n")
		r.writeTrace(&out, e.Trace)
	}
	return String(out.String())
}

func (r *run) traceArray(trace []TraceFrame) Value {
	r.entries(len(trace))
	result := makeArray(len(trace))
	for _, t := range trace {
		n := 3
		if t.Class != "" {
			n = 5
		}
		r.entries(n)
		row := makeArray(n)
		a := row.arr()
		a.insertString("file", String(t.File))
		a.insertString("line", Int(int64(t.Line)))
		a.insertString("function", String(t.Function))
		if t.Class != "" {
			a.insertString("class", String(t.Class))
			a.insertString("type", String(t.Type))
		}
		result.arr().append(row)
	}
	return result
}

// Propagate an explicit PHP throw as a result until the nearest handler.
func phpThrown(v Value) *Error {
	if v.kind != KindObject || v.obj().exception == nil {
		fail("Error", "only Throwable objects can be thrown")
	}
	e := v.obj().exception.data
	e.thrown = v
	return &e
}

func (f *frame) thrown(v Value) *Error {
	e := phpThrown(v)
	if e.Trace == nil {
		// A Throwable created with VM.NewObject has no PHP call site.
		e.locate(f)
		data := &v.obj().exception.data
		data.File, data.Line, data.Trace = e.File, e.Line, e.Trace
	}
	if f.r.vm.noFast {
		panic(e)
	}
	return e
}

func (r *run) exception(e *Error) Value {
	if e.thrown.kind == KindObject {
		return e.thrown
	}
	c := r.vm.classNamed(lower(e.Kind))
	if c == nil || !c.throwable {
		c = r.vm.classNamed("error")
	}
	v := r.allocate(c)
	r.attachThrowable(v.obj(), *e)
	e.thrown = v
	return v
}

// An exception raised during finally replaces the pending exception.
// Append it to the previous chain unless the two already intersect.
func (r *run) chainFinally(replacement, pending *Error) {
	if pending == nil || replacement == nil {
		return
	}
	head, prev := r.exception(replacement), r.exception(pending)
	tail := head
	for !tail.obj().exception.previous.IsNull() {
		r.step(1)
		tail = tail.obj().exception.previous
	}
	end := prev
	for !end.obj().exception.previous.IsNull() {
		r.step(1)
		end = end.obj().exception.previous
	}
	if tail != end {
		tail.obj().exception.previous = prev
	}
}
