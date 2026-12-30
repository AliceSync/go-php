package php

import (
	"encoding/binary"
	"sort"
	"strings"
)

// All lengths and integers use the standard library's varint encoding.
// Strings are counted bytes (PHP strings need not be valid UTF-8). No
// reflect, unsafe memory layouts, executable pointers, or Go type names.
type imageWriter struct {
	imageMeter
	buf []byte
}

func (w *imageWriter) typeName(s string) {
	if strings.Contains(s, "&") {
		w.features |= imageIntersections
	}
	w.str(s)
}
func (w *imageWriter) room(n int) {
	if n > MaxOpcodeSize-imageTrailer-len(w.buf) {
		invalid("image too large")
	}
}
func (w *imageWriter) byte(v byte) { w.room(1); w.buf = append(w.buf, v) }
func (w *imageWriter) flags(bs ...bool) {
	var b byte
	for i, on := range bs {
		if on {
			b |= 1 << i
		}
	}
	w.byte(b)
}
func (w *imageWriter) integer(v int64)   { w.buf = binary.AppendVarint(w.buf, v); w.room(0) }
func (w *imageWriter) num(v int)         { w.integer(int64(v)) }
func (w *imageWriter) count(n, unit int) { w.bill(n, unit); w.num(n) }
func (w *imageWriter) str(s string) {
	w.text(len(s))
	w.num(len(s))
	w.room(len(s))
	w.buf = append(w.buf, s...)
}
func (w *imageWriter) names(a []string) {
	w.count(len(a), 24)
	for _, s := range a {
		w.str(s)
	}
}
func (w *imageWriter) program(p *Program) {
	w.str(p.main.file)
	w.fn(p.main, 0)
	w.count(len(p.funcs), 48)
	for _, f := range p.funcs {
		w.fn(f, 0)
	}
	w.count(len(p.classes), 48)
	for _, c := range p.classes {
		w.class(c, 0)
	}
}
func (w *imageWriter) class(c *classDef, depth int) {
	requireImage(depth < maxImageDepth, "declarations too deep")
	w.bill(1, 256)
	w.str(c.kind)
	w.str(c.name)
	w.str(c.parent)
	w.str(c.backing)
	w.num(c.line)
	w.flags(c.final, c.readonly, c.abstract)
	w.names(c.interfaces)
	w.names(c.traits)
	w.count(len(c.members), 144)
	for _, m := range c.members {
		w.str(m.name)
		w.typeName(m.typ)
		w.str(m.access)
		w.num(m.line)
		w.flags(m.static, m.constant, m.final, m.abstract, m.readonly, m.enumCase, m.method != nil, m.init != nil)
		if m.method != nil {
			w.fn(m.method, depth+1)
		}
		if m.init != nil {
			w.fn(m.init, depth+1)
		}
	}
}
func (w *imageWriter) fn(f *function, depth int) {
	requireImage(depth < maxImageDepth, "declarations too deep")
	w.bill(1, 320)
	w.str(f.name)
	w.typeName(f.ret)
	w.num(f.line)
	w.flags(f.strict, f.generator)
	w.count(f.size, 32)
	w.num(f.bodyStart)
	w.count(len(f.vars), 96)
	names := make([]string, 0, len(f.vars))
	for n := range f.vars {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		w.str(n)
		w.num(f.vars[n])
	}
	w.count(len(f.params), 128)
	for _, p := range f.params {
		w.str(p.name)
		w.typeName(p.typ)
		w.num(p.slot)
		w.flags(p.ref, p.optional, p.variadic)
	}
	w.count(len(f.captures), 32)
	for _, c := range f.captures {
		w.str(c.name)
		w.flags(c.ref)
	}
	w.count(len(f.code), 128)
	for _, x := range f.code {
		w.byte(byte(x.op))
		w.num(x.line)
		w.num(x.a)
		w.num(x.b)
		w.num(x.c)
		w.instruction(x, depth)
	}
}
func (w *imageWriter) access(a access) { w.str(a.op); w.str(a.name); w.num(a.key) }
func (w *imageWriter) place(p *place) {
	w.num(p.base)
	w.count(len(p.path), 48)
	for _, a := range p.path {
		w.access(a)
	}
}
func (w *imageWriter) registers(slots []int) {
	w.count(len(slots), 8)
	for _, s := range slots {
		w.num(s)
	}
}
func (w *imageWriter) span(s span) { w.num(s.lo); w.num(s.hi) }
func (w *imageWriter) instruction(x instruction, depth int) {
	switch x.op {
	case opConst:
		v := x.aux.(Value)
		w.byte(byte(v.kind))
		switch v.kind {
		case KindNull:
		case KindString:
			w.str(v.str())
		case KindBool, KindInt, KindFloat:
			w.integer(v.n)
		default:
			invalid("non-scalar constant")
		}
	case opName:
		pair := x.aux.([2]string)
		w.str(pair[0])
		w.str(pair[1])
	case opBranchLT, opBranchLE:
		if x.c < 0 {
			w.integer(x.aux.(int64))
		}
	case opReadPlace, opWrite, opInc, opUnset, opAddRef:
		w.place(x.aux.(*place))
	case opUpdate:
		u := x.aux.(*updateSite)
		w.str(u.op)
		w.place(u.target)
	case opAlias:
		for _, l := range x.aux.([2]*place) {
			w.place(l)
		}
	case opProp, opPropTest:
		w.access(x.aux.(access))
	case opIndex:
		w.flags(x.aux == true)
	case opUnary, opBinary, opStatic, opClassConst, opGlobal, opDefine, opPromote:
		w.str(x.aux.(string))
	case opCheck:
		w.typeName(x.aux.(string))
	case opSort:
		w.str(x.aux.(*callSite).name)
	case opCall:
		s := x.aux.(*callSite)
		w.str(s.op)
		w.str(s.name)
		w.str(s.fallback)
		w.flags(s.firstClass)
		w.num(s.target)
		w.num(s.dynamic)
		w.count(len(s.args), 96)
		for _, a := range s.args {
			w.num(a.src)
			w.str(a.name)
			w.flags(a.spread, a.ref != nil)
			if a.ref != nil {
				w.place(a.ref)
			}
		}
	case opClosure:
		s := x.aux.(*closureSite)
		w.flags(s.static)
		w.registers(s.slots)
		w.fn(s.fn, depth+1)
	case opIter, opNext:
		s := x.aux.(*iterSite)
		w.num(s.key)
		w.num(s.val)
		w.flags(s.byRef)
		if s.byRef {
			w.place(s.source)
		}
	case opDeclareType:
		w.class(x.aux.(*classDef), depth+1)
	case opDeclare:
		switch d := x.aux.(type) {
		case *function:
			w.byte(1)
			w.fn(d, depth+1)
		case *classDef:
			w.byte(2)
			w.class(d, depth+1)
		default:
			invalid("bad declaration")
		}
	case opTry:
		t := x.aux.(*tryBlock)
		w.span(t.body)
		w.span(t.finally)
		w.num(t.end)
		w.count(len(t.catches), 48)
		for _, c := range t.catches {
			w.str(c.typ)
			w.num(c.dest)
			w.span(c.span)
		}
	case opJoin:
		w.registers(x.aux.([]int))
	case opAdd, opSub, opMul, opLT, opLE:
		// Operator text is unambiguous and is reconstructed from the opcode.
	default:
		requireImage(x.aux == nil && x.op <= opPrepareUnpack, "unknown opcode data")
	}
}
