package php

import (
	"context"
	"errors"
	"strconv"
	"strings"
)

// Breakpoint matches an executable source line. File is an exact virtual
// path, or empty to match any file. Line numbers start at 1.
type Breakpoint struct {
	File string
	Line int
}

// DebugAction tells the VM how to proceed after a synchronous pause.
type DebugAction uint8

const (
	DebugContinue DebugAction = iota // until the next breakpoint
	DebugStep                        // next executed opcode, including callees
	DebugNext                        // next line in this PHP frame, or return to a caller
	DebugOut                         // return to a caller
	DebugStop                        // abort without running PHP catch or finally
)

// ErrDebugStop and ErrAborted both match an explicit DebugStop.
var ErrDebugStop = errors.New("PHP execution stopped by debugger")

// Debugger runs synchronously in the interpreter. WithDebugger copies the
// configuration. OnPause must honor ctx and must not reenter the VM.
// The same callback can be active concurrently in multiple VMs.
type Debugger struct {
	Entry       bool
	Breakpoints []Breakpoint
	Watch       []string
	OnPause     func(context.Context, DebugEvent) DebugAction
}

// DebugEvent is a detached snapshot taken before the opcode executes. Stack
// starts with the active PHP frame and holds up to 32 frames. Depth is the
// actual PHP stack depth. Treat the entire event as private diagnostic data.
type DebugEvent struct {
	PC         int
	Opcode     string
	Breakpoint bool
	Depth      int
	Stack      []TraceFrame
	Variables  []DebugVariable `json:"-"`
}

// DebugVariable describes one requested local. Text holds scalar values
// only. Strings are raw bytes, truncated after 256 bytes. Length is the
// actual byte count or array length. No executable PHP handle is exposed.
type DebugVariable struct {
	Name, Type, Class  string
	Text               string `json:"-"`
	Length             int
	Defined, Truncated bool
}

type debugConfig struct {
	entry bool
	lines map[int]map[string]bool
	watch []string
	pause func(context.Context, DebugEvent) DebugAction
}

// WithDebugger opts in to baseline bytecode execution and pauses. Only the
// first 64 named watches are examined. A nil OnPause installs no debugger.
func WithDebugger(d Debugger) Option {
	if d.OnPause == nil {
		return func(*VM) {}
	}
	cfg := &debugConfig{entry: d.Entry, pause: d.OnPause, lines: make(map[int]map[string]bool)}
	for _, p := range d.Breakpoints {
		if p.Line <= 0 {
			continue
		}
		if cfg.lines[p.Line] == nil {
			cfg.lines[p.Line] = make(map[string]bool)
		}
		cfg.lines[p.Line][p.File] = true
	}
	for _, name := range d.Watch[:min(64, len(d.Watch))] {
		cfg.watch = append(cfg.watch, strings.TrimPrefix(name, "$"))
	}
	return func(vm *VM) { vm.observation().debug = cfg }
}

func (i *inspection) checkpoint(f *frame, pc int, op opcode) {
	level := len(i.stack)
	current := &i.stack[level-1]
	newLine := current.lastPC < 0 || current.lastLine != f.line || pc <= current.lastPC
	current.lastPC, current.lastLine = pc, f.line
	hit := false
	if newLine {
		files := i.debug.lines[f.line]
		hit = files != nil && (files[""] || files[f.fn.file])
	}
	if !hit {
		switch i.action {
		case DebugStep:
		case DebugNext:
			if level > i.depth || level == i.depth && !newLine {
				return
			}
		case DebugOut:
			if level >= i.depth {
				return
			}
		default:
			return
		}
	}
	r := f.r
	r.poll()
	r.deliverError()
	depth := min(level, maxTrace)
	r.alloc(96 + 80*depth + 96*len(i.debug.watch))
	e := DebugEvent{PC: pc, Opcode: op.String(), Breakpoint: hit, Depth: level,
		Stack: make([]TraceFrame, 0, depth), Variables: make([]DebugVariable, 0, len(i.debug.watch))}
	for p := f; p != nil && len(e.Stack) < depth; p = p.caller {
		t := TraceFrame{File: p.fn.file, Line: p.line, Function: p.fn.name}
		if p.class != nil {
			t.Class = p.class.name
			t.Type = "::"
			if p.self.kind == KindObject {
				t.Type = "->"
			}
		}
		e.Stack = append(e.Stack, t)
	}
	for _, name := range i.debug.watch {
		e.Variables = append(e.Variables, f.inspectLocal(name))
	}
	i.depth = level
	i.action = i.debug.notify(r, e)
	switch i.action {
	case DebugContinue, DebugStep, DebugNext, DebugOut:
	case DebugStop:
		panic(hostFailure("HostError", "debugger stopped execution", Abort(ErrDebugStop)))
	default:
		panic(hostFailure("HostError", "invalid debugger action", Abort(nil)))
	}
	r.poll()
	r.deliverError()
}

func (d *debugConfig) notify(r *run, e DebugEvent) DebugAction {
	active := r.active
	r.active = nil
	defer func() {
		r.active = active
		if x := recover(); x != nil {
			panic(hostPanic("HostError", "Go debugger panic", x))
		}
	}()
	return d.pause(r.context(), e)
}

// Read only raw PHP registers. In particular, do not use share(), create
// references or call conversion hooks on objects while the VM is paused.
func (f *frame) inspectLocal(name string) DebugVariable {
	out := DebugVariable{Name: name, Type: "undefined"}
	v, ok := f.watchValue(name)
	if !ok {
		return out
	}
	v = *v.target()
	if v.kind > KindClosure {
		return out
	}
	out.Type, out.Defined = v.kind.String(), true
	switch v.kind {
	case KindBool:
		out.Text = strconv.FormatBool(v.n != 0)
	case KindInt:
		out.Text = strconv.FormatInt(v.n, 10)
	case KindFloat:
		out.Text = strconv.FormatFloat(v.dbl(), 'g', -1, 64)
	case KindString:
		out.Length = v.Len()
		n := min(out.Length, 256)
		out.Truncated = n < out.Length
		f.r.alloc(n)
		out.Text = strings.Clone(v.str()[:n])
	case KindArray:
		out.Length = v.Len()
	case KindClosure, KindObject:
		out.Class = v.ClassName()
	}
	return out
}

// Included modules share their caller's lexical scope. The active caller
// chain also contains unrelated calls and must not be used for lookup.
func (f *frame) watchValue(name string) (Value, bool) {
	for p := f; p != nil; p = p.parent {
		if slot, ok := p.fn.vars[name]; ok {
			return p.slots[slot], true
		}
		if name == "this" && p.self.kind == KindObject {
			return p.self, true
		}
		if !p.main {
			v, ok := p.extra[name]
			return v, ok
		}
		if p.parent == nil {
			v := p.r.vm.globals.lookup(name)
			return v, v.kind == kindRef
		}
	}
	return Null(), false
}
