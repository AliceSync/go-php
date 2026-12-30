package php

import (
	"encoding/binary"
	"strings"
)

// Cursor-style parsing keeps bounds and accounting independent of the
// runtime. Lengths are checked before any corresponding allocation.
type imageReader struct {
	imageMeter
	buf   []byte
	guard *compileGuard
	reads uint32
	file  string
	// Private to this decode. Repeated short identifiers and type names
	// can reuse an immutable, detached string. Every occurrence is billed.
	symbols [128]string
	layouts [32]map[string]int
}

func (d *imageReader) byte() byte {
	if len(d.buf) == 0 {
		invalid("truncated opcode image")
	}
	b := d.buf[0]
	d.buf = d.buf[1:]
	return b
}
func (d *imageReader) flags(width int) byte {
	b := d.byte()
	if b>>width != 0 {
		invalid("reserved flags")
	}
	return b
}
func (d *imageReader) integer() int64 {
	d.reads++
	if d.reads&255 == 0 {
		d.guard.poll()
	}
	// Lines, slots, lengths and flags generally use a single byte.
	// Keep all wider, truncated and noncanonical cases on the checked path.
	if len(d.buf) > 0 && d.buf[0] < 128 {
		b := d.buf[0]
		d.buf = d.buf[1:]
		return int64(b>>1) ^ -int64(b&1)
	}
	n, k := binary.Varint(d.buf)
	if k <= 0 || k > 1 && d.buf[k-1] == 0 {
		invalid("invalid integer encoding")
	}
	d.buf = d.buf[k:]
	return n
}
func (d *imageReader) num() int {
	n := d.integer()
	if n < -1 || n > maxImageText {
		invalid("operand out of range")
	}
	return int(n)
}
func (d *imageReader) count(unit int) int {
	n := d.num()
	d.bill(n, unit)
	if n > len(d.buf) {
		invalid("truncated sequence")
	}
	return n
}
func (d *imageReader) str() string {
	n := d.num()
	d.text(n)
	if n > len(d.buf) {
		invalid("truncated string")
	}
	data := d.buf[:n]
	d.buf = d.buf[n:]
	if n < 2 || n > 64 {
		return string(data)
	}
	// A collision evicts only this slot. Always compare the entire name
	// before reuse, and never retain a slice of the input or plaintext.
	i := (n*31 + int(data[0])*7 + int(data[n-1])) % len(d.symbols)
	if s := d.symbols[i]; s == string(data) {
		return s
	}
	s := string(data)
	d.symbols[i] = s
	return s
}
func (d *imageReader) name() string {
	s := d.str()
	requireImage(s != "" && !strings.ContainsRune(s, 0), "empty or invalid symbol")
	return s
}
func (d *imageReader) typeName() string {
	s := d.str()
	if s == "" {
		return s
	}
	// v1 previously allowed two 1024-byte paths to be joined, plus
	// a separator and the implicit null suffix for default arguments.
	requireImage(len(s) <= 2*maxTypeName+8 && !strings.ContainsRune(s, 0), "invalid type name")
	if !strings.ContainsAny(s, "&()") {
		return s
	}
	requireImage(len(s) <= maxTypeName+7, "compound type too long")
	d.features |= imageIntersections
	union := strings.Contains(s, "|")
	for alt := range strings.SplitSeq(s, "|") {
		if strings.Contains(alt, "&") {
			if union {
				requireImage(len(alt) >= 5 && alt[0] == '(' && alt[len(alt)-1] == ')', "invalid intersection")
				alt = alt[1 : len(alt)-1]
			}
			for atom := range strings.SplitSeq(alt, "&") {
				requireImage(qualifiedName(atom) && classAtom(lower(atom)), "invalid intersection type")
			}
		} else {
			requireImage(qualifiedName(alt), "invalid union type")
		}
	}
	return s
}

func (d *imageReader) line() int {
	n := d.num()
	requireImage(n > 0, "invalid line")
	return n
}
func (d *imageReader) names() []string {
	v := make([]string, d.count(24))
	for i := range v {
		v[i] = d.name()
	}
	return v
}
func (d *imageReader) program(module bool) *Program {
	d.file = d.str()
	p := &Program{main: d.fn(0, mainRole)}
	p.main.module = module
	p.funcs = make([]*function, d.count(48))
	seen := make(map[string]bool, len(p.funcs))
	for i := range p.funcs {
		f := d.fn(0, namedRole)
		if len(p.funcs) > 1 {
			k := lower(f.name)
			requireImage(!seen[k], "duplicate function")
			seen[k] = true
		}
		p.funcs[i] = f
	}
	p.classes = make([]*classDef, d.count(48))
	clear(seen)
	for i := range p.classes {
		c := d.class(0)
		if len(p.classes) > 1 {
			k := lower(c.name)
			requireImage(!seen[k], "duplicate class")
			seen[k] = true
		}
		p.classes[i] = c
	}
	return p
}
func (d *imageReader) class(depth int) *classDef {
	requireImage(depth < maxImageDepth, "declarations too deep")
	d.bill(1, 256)
	c := &classDef{file: d.file, kind: d.name(), name: d.name(), parent: d.str(), backing: d.str(), line: d.line()}
	switch c.kind {
	case "class", "interface", "trait", "enum":
	default:
		invalid("invalid class kind")
	}
	requireImage(c.backing == "" || c.kind == "enum" && (c.backing == "string" || c.backing == "int"), "invalid enum backing")
	fl := d.flags(3)
	c.final, c.readonly, c.abstract = fl&1 != 0, fl&2 != 0, fl&4 != 0
	c.interfaces = d.names()
	c.traits = d.names()
	c.members = make([]*member, d.count(144))
	// Contiguous storage for the common small class. Keep large or
	// malformed declarations incremental until their members are read.
	var block []member
	if len(c.members) <= 64 {
		block = make([]member, len(c.members))
	}
	for i := range c.members {
		var m *member
		if block != nil {
			m = &block[i]
		} else {
			m = new(member)
		}
		*m = member{name: d.name(), typ: d.typeName(), access: d.name(), line: d.line()}
		requireImage(m.access == "private" || m.access == "protected" || m.access == "public", "invalid visibility")
		fl := d.flags(8)
		m.static, m.constant, m.final = fl&1 != 0, fl&2 != 0, fl&4 != 0
		m.abstract, m.readonly, m.enumCase = fl&8 != 0, fl&16 != 0, fl&32 != 0
		if fl&64 != 0 {
			m.method = d.fn(depth+1, namedRole)
			if loc := m.method.location; loc != nil {
				loc.class = c.name
			}
			requireImage(m.method.name == m.name && !m.constant && fl&128 == 0, "invalid method")
		}
		if fl&128 != 0 {
			m.init = d.fn(depth+1, initRole)
		}
		if m.enumCase {
			requireImage(c.kind == "enum" && m.constant && m.access == "public" && (m.init != nil) == (c.backing != ""), "invalid enum case")
		}
		c.members[i] = m
	}
	return c
}

// A slot is either a temporary, a named local or a local already claimed
// by a parameter or capture. Two claims on the same slot are forbidden.
type imageSlot uint8

const (
	imageTemporary imageSlot = iota
	imageLocal
	imageClaimed
)

// Repeated method signatures often share an identical, read-only local
// variable layout. Each name and register is checked even on a cache hit.
// The cache is bounded to small layouts and lives only during decoding.
func (d *imageReader) variables(f *function, vars []imageSlot, n int) {
	if n == 0 {
		return
	}
	type binding struct {
		name string
		slot int
	}
	var small [8]binding
	if n > len(small) {
		f.vars = make(map[string]int, n)
	}
	last := ""
	for i := 0; i < n; i++ {
		name := d.name()
		slot := d.num()
		requireImage(name > last && validReg(f, slot) && vars[slot] == imageTemporary, "invalid variable table")
		vars[slot] = imageLocal
		last = name
		if n <= len(small) {
			small[i] = binding{name, slot}
		} else {
			f.vars[name] = slot
		}
	}
	if n > len(small) {
		return
	}
	h := (n*7 + len(f.name) + len(last)) % len(d.layouts)
	layout := d.layouts[h]
	if len(layout) == n {
		for _, b := range small[:n] {
			if reg, ok := layout[b.name]; !ok || reg != b.slot {
				layout = nil
				break
			}
		}
		if layout != nil {
			f.vars = layout
			return
		}
	}
	f.vars = make(map[string]int, n)
	for _, b := range small[:n] {
		f.vars[b.name] = b.slot
	}
	d.layouts[h] = f.vars
}

type fnRole uint8

const (
	mainRole fnRole = iota
	namedRole
	closureRole
	initRole
)

func (d *imageReader) fn(depth int, role fnRole) *function {
	requireImage(depth < maxImageDepth, "declarations too deep")
	d.bill(1, 320)
	f := &function{file: d.file, name: d.str(), ret: d.typeName(), line: d.line()}
	fl := d.flags(2)
	f.strict, f.generator = fl&1 != 0, fl&2 != 0
	f.size = d.num()
	// Every slot must be backed by variable metadata or emitted code.
	requireImage(f.size <= len(d.buf), "impossible frame size")
	d.bill(f.size, 32)
	f.bodyStart = d.num()
	switch role {
	case mainRole:
		requireImage(f.name == "{main}" && !f.generator && f.ret == "", "invalid main")
	case namedRole:
		requireImage(f.name != "" && !strings.ContainsAny(f.name, "{}\x00"), "invalid function name")
	case closureRole:
		requireImage(f.name == "", "invalid closure")
	case initRole:
		requireImage(f.name == "{initializer}" && !f.generator && f.ret == "", "invalid initializer")
	}
	n := d.count(96)
	requireImage(n <= f.size, "variable count")
	var local [64]imageSlot
	var vars []imageSlot
	if f.size <= len(local) {
		vars = local[:f.size]
	} else {
		vars = make([]imageSlot, f.size)
	}
	d.variables(f, vars, n)
	f.params = make([]parameter, d.count(128))
	for i := range f.params {
		p := parameter{name: d.name(), typ: d.typeName(), slot: d.num()}
		bits := d.flags(3)
		p.ref, p.optional, p.variadic = bits&1 != 0, bits&2 != 0, bits&4 != 0
		reg, ok := f.vars[p.name]
		requireImage(ok && reg == p.slot && vars[reg] == imageLocal && p.name != "this" && (!p.variadic || i == len(f.params)-1 && !p.ref && !p.optional), "invalid parameter")
		vars[reg] = imageClaimed
		f.params[i] = p
	}
	f.indexParams()
	f.captures = make([]capture, d.count(32))
	for i := range f.captures {
		name := d.name()
		reg, ok := f.vars[name]
		requireImage(ok && role == closureRole && vars[reg] == imageLocal && name != "this", "invalid capture")
		vars[reg] = imageClaimed
		f.captures[i] = capture{name: name, ref: d.flags(1) != 0}
	}
	n = d.count(128)
	requireImage(n <= len(d.buf)/5 && f.bodyStart >= 0 && f.bodyStart <= n, "invalid function bounds")
	if role == mainRole || role == initRole {
		requireImage(f.bodyStart == 0 && len(f.params) == 0, "unexpected parameters")
	}
	f.code = make([]instruction, n)
	hasRegions := false
	for pc := range f.code {
		x := &f.code[pc]
		x.op, x.line = opcode(d.byte()), d.line()
		x.a, x.b, x.c = d.num(), d.num(), d.num()
		d.instruction(f, x, depth)
		checkInstruction(f, pc, x, vars, role)
		if x.op == opTry || x.op == opIter || x.op == opNext {
			hasRegions = true
		}
	}
	if hasRegions {
		checkRegions(f)
	}
	f.optimize(d.guard)
	return f
}

func validReg(f *function, reg int) bool { return reg >= 0 && reg < f.size }
func (d *imageReader) reg(f *function) int {
	n := d.num()
	requireImage(validReg(f, n), "invalid register")
	return n
}
func (d *imageReader) registers(f *function) []int {
	regs := make([]int, d.count(8))
	for i := range regs {
		regs[i] = d.reg(f)
	}
	return regs
}
func (d *imageReader) access(f *function) access {
	a := access{op: d.str(), name: d.str(), key: d.num()}
	requireImage(a.key == -1 || validReg(f, a.key), "invalid access key")
	return a
}
func (d *imageReader) place(f *function) *place {
	base := d.reg(f)
	n := d.count(48)
	requireImage(n <= maxNesting+1, "access path too long")
	var p *place
	if n == 1 {
		single := new(struct {
			place
			step [1]access
		})
		p = &single.place
		p.path = single.step[:]
	} else {
		p = &place{path: make([]access, n)}
	}
	p.base = base
	for i := range p.path {
		a := d.access(f)
		switch a.op {
		case "index":
		case "->":
			requireImage(a.key >= 0 || a.name != "", "invalid property name")
		case "static":
			requireImage(i == 0 && a.name != "" && a.key == 0, "invalid static property")
		default:
			invalid("invalid access path")
		}
		p.path[i] = a
	}
	return p
}
func (d *imageReader) span() span { return span{d.num(), d.num()} }
func (d *imageReader) instruction(f *function, x *instruction, depth int) {
	switch x.op {
	case opConst:
		v := Value{kind: Kind(d.byte())}
		switch v.kind {
		case KindNull:
		case KindString:
			v = String(d.str())
		case KindInt, KindFloat, KindBool:
			v.n = d.integer()
			requireImage(v.kind != KindBool || v.n == 0 || v.n == 1, "invalid boolean")
		default:
			invalid("invalid literal kind")
		}
		x.aux = v
	case opName:
		x.aux = [2]string{d.name(), d.str()}
	case opBranchLT, opBranchLE:
		if x.c == -1 {
			x.aux = d.integer()
		}
	case opReadPlace, opWrite, opInc, opUnset, opAddRef:
		x.aux = d.place(f)
	case opUpdate:
		x.aux = &updateSite{op: d.name(), target: d.place(f)}
	case opAlias:
		x.aux = [2]*place{d.place(f), d.place(f)}
	case opProp, opPropTest:
		x.aux = d.access(f)
	case opIndex:
		x.aux = d.flags(1) != 0
	case opUnary, opBinary, opStatic, opClassConst, opGlobal, opDefine, opPromote:
		x.aux = d.name()
	case opCheck:
		x.aux = d.typeName()
		requireImage(x.aux != "", "empty type check")
	case opAdd:
		x.aux = "+"
	case opSub:
		x.aux = "-"
	case opMul:
		x.aux = "*"
	case opLT:
		x.aux = "<"
	case opLE:
		x.aux = "<="
	case opSort:
		name := d.name()
		requireImage(name == "sort" || name == "rsort", "invalid sort")
		x.aux = &callSite{name: name, args: []callArg{{ref: &place{base: x.b}}}}
	case opCall:
		s := &callSite{op: d.name(), name: d.str(), fallback: d.str(), firstClass: d.flags(1) != 0,
			target: d.num(), dynamic: d.num()}
		s.args = make([]callArg, d.count(96))
		for i := range s.args {
			a := callArg{src: d.reg(f), name: d.str()}
			fl := d.flags(2)
			a.spread = fl&1 != 0
			if fl&2 != 0 {
				a.ref = d.place(f)
			}
			s.args[i] = a
		}
		x.aux = s
	case opClosure:
		s := &closureSite{static: d.flags(1) != 0, slots: d.registers(f), fn: d.fn(depth+1, closureRole)}
		requireImage(len(s.slots) == len(s.fn.captures), "invalid captures")
		for i, slot := range s.slots {
			v, ok := f.vars[s.fn.captures[i].name]
			requireImage(ok && slot == v, "capture slot mismatch")
		}
		x.aux = s
	case opIter, opNext:
		s := &iterSite{key: d.num(), val: d.reg(f), byRef: d.flags(1) != 0}
		if s.byRef {
			s.source = d.place(f)
		}
		x.aux = s
	case opDeclareType:
		x.aux = d.class(depth + 1)
	case opDeclare:
		switch d.byte() {
		case 1:
			x.aux = d.fn(depth+1, namedRole)
		case 2:
			x.aux = d.class(depth + 1)
		default:
			invalid("invalid declaration tag")
		}
	case opTry:
		t := &tryBlock{body: d.span(), finally: d.span(), end: d.num()}
		t.catches = make([]handler, d.count(48))
		for i := range t.catches {
			t.catches[i] = handler{d.name(), d.num(), d.span()}
		}
		x.aux = t
	case opJoin:
		x.aux = d.registers(f)
	}
}
