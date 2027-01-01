package php

import (
	"context"
	"sort"
	"strings"
	"time"
)

// Program is immutable and safe to run concurrently on different VMs.
type Program struct {
	main        *function
	funcs       []*function
	classes     []*classDef
	classesPlan *classPlan
}

// IsZero reports whether p is nil or has no compiled entry point.
func (p *Program) IsZero() bool { return p == nil || p.main == nil }

type opcode uint8

const (
	opConst opcode = iota
	opReadPlace
	opIsset
	opName
	opRequire
	opYield
	opYieldFrom
	opLoad
	opMove
	opUnary
	opBinary
	opAdd
	opSub
	opMul
	opLT
	opLE
	opCount
	opAddSlot
	opIncSlot
	opBranchLT
	opBranchLE
	opJump
	opFalse
	opTrue
	opNotNull
	opNull
	opDefined
	opArray
	opEmptyArray
	opAppend
	opSort
	opPush
	opPut
	opSpread
	opIndex
	opProp
	opPropTest
	opStatic
	opClassConst
	opWrite
	opUpdate
	opInc
	opUnset
	opAlias
	opAddRef
	opCall
	opClosure
	opInstance
	opEcho
	opReturn
	opIter
	opNext
	opGlobal
	opStaticLocal
	opDefine
	opDeclare
	opCheck
	opPromote
	opThrow
	opUnhandled
	opTry
	opJoin
	opInclude
	opDeclareType
	opPrepareUnpack
)

type instruction struct {
	op       opcode
	read     uint8
	quiet    bool // derived LOAD flag, never stored in an image
	tuple    uint8
	moves    uint8 // adjacent foreach key/value assignments
	concat   uint8 // local execution hint, never stored in an image
	growFrom uint8 // preceding iterator distance for the first list append
	reclaim  bool  // private packed assignment, or a direct foreach temporary
	a, b, c  int
	line     int
	aux      any
}
type function struct {
	positional      bool
	directRefs      bool
	recursive       bool
	localNumbers    bool // bounded scalar helper, derived after verification
	generator       bool
	module          bool
	strict          bool
	argWidth        uint8 // extra register space for short nonadjacent argument lists
	borrowSlot      int   // 0 for none, slot+1 for a single borrower, -1 for a full scope
	order           *comparator
	leaf            *intLeaf
	record          *recordPlan
	collectionTest  *simplePredicate // verified, scalar collection callback
	formula         *intFormula
	mutation        *intMutation
	paths           []intPath
	thisSlot        int              // slot+1, zero when the body does not use $this
	packedLocal     int              // slot+1, zero if none
	location        *closureLocation // lexical names only, rebuilt after image checks
	localMask       localSet         // named slots below 64, zero falls back to vars
	mainNames       []string         // small module scopes, indexed by variable slot
	plans           map[int]fastPlan
	bodyStart       int
	name, file, ret string
	line, size      int
	vars            map[string]int
	captures        []capture
	params          []parameter
	paramIndex      map[string]int
	code            []instruction
	unpacks         map[uint32]unpackPlan // resolved argument positions for non-final spreads
	temporaries     []temporaryRoot       // derived after validation, never serialized
}
type parameter struct {
	name, typ               string
	slot                    int
	ref, optional, variadic bool
}
type classDef struct {
	backing            string
	kind               string
	interfaces, traits []string
	abstract, readonly bool
	name, parent       string
	final              bool
	members            []*member
	file               string
	line               int
}
type member struct {
	enumCase                bool
	abstract, readonly      bool
	name, typ, access       string
	static, constant, final bool
	method, init            *function
	line                    int
}
type access struct {
	op, name string
	key      int
}
type place struct {
	base   int
	path   []access
	unpack *unpackedArray // runtime only, never part of a program
}
type callArg struct {
	src       int
	ref       *place
	spread    bool
	emptyName bool // runtime-only, from an unpacked empty string key
	iterator  bool // runtime-only, yielded arguments have no writable offset
	name      string
}
type callSite struct {
	builtin         builtin // resolved static global or namespace fallback, never serialized
	window          *builtinWindow
	genOp           uint8         // a fixed Generator call, rechecked on each receiver
	pair            builtinPair   // adjacent statically bound calls, derived on load
	viewOps         uint8         // consecutive order/key transforms feeding a numeric reduction
	fixedFormat     *fixedSprintf // compiled short sprintf template
	localResult     bool          // newly created array assigned to a verified private local
	releaseInput    bool          // discard the private result of the preceding call
	firstClass      bool
	contiguous      bool // argument registers can be borrowed as a window
	gather          bool // copy nonadjacent arguments to the private frame tail
	fallback        string
	op, name        string
	methodKey       string // derived ASCII-folded spelling, never serialized
	target, dynamic int
	args            []callArg
}
type tryBlock struct {
	body    span
	catches []handler
	finally span
	end     int
}
type span struct{ lo, hi int }
type handler struct {
	typ  string
	dest int
	span
}
type closureSite struct {
	fn     *function
	slots  []int
	static bool
}
type iterSite struct {
	source   *place
	key, val int
	byRef    bool
}
type updateSite struct {
	target *place
	op     string
}

type loop struct{ breaks, continues []int }

// The compiler checks cancellation while tokenizing, parsing and
// emitting bytecode. No context or callback is kept by the Program.
type compileGuard struct {
	ctx      context.Context
	deadline time.Time
}

func (g *compileGuard) poll() {
	if g != nil {
		checkContext(g.ctx, g.deadline)
	}
}

type compiler struct {
	guard       *compileGuard
	fn          *function
	loops       []*loop
	temps       []int
	live, depth int
}

// Compile accepts a PHP snippet without a tag, or a file starting with <?php
// or <?=. Use CompileTemplate for literal text before the opening tag.
func Compile(src string) (*Program, error) { return CompileFile("<script>", src) }

// CompileFile uses name only in diagnostics and magic constants. It never
// opens a file.
func CompileFile(name, src string) (*Program, error) { return CompileFileContext(nil, name, src) }

// CompileContext compiles a snippet and observes cancellation during compilation.
func CompileContext(ctx context.Context, src string) (*Program, error) {
	return CompileFileContext(ctx, "<script>", src)
}

// CompileFileContext is CompileFile with cooperative cancellation.
func CompileFileContext(ctx context.Context, name, src string) (*Program, error) {
	if len(src) > maxSource+3 {
		return nil, &Error{Kind: "LimitError", Message: "source exceeds 1 MiB", Cause: ErrLimit, File: name}
	}
	src = strings.TrimPrefix(src, "\ufeff")
	head := strings.TrimLeft(src, " \r\n\t")
	html := strings.HasPrefix(head, "<?=") || len(head) >= 5 && strings.EqualFold(head[:5], "<?php")
	return build(ctx, name, src, html)
}
func CompileTemplate(name, src string) (*Program, error) { return build(nil, name, src, true) }
func build(ctx context.Context, name, src string, html bool) (program *Program, err error) {
	defer func() {
		if x := recover(); x != nil {
			e := caught(x)
			e.File = name
			program = nil
			err = e
		}
	}()
	var g *compileGuard
	if ctx != nil {
		g = &compileGuard{ctx, contextDeadline(ctx)}
		g.poll()
	}
	if len(src) > maxSource {
		limit("source exceeds 1 MiB")
	}
	p := parser{guard: g, fileName: name, tokens: lex(g, src, html, 1)}
	g.poll()
	body := p.file()
	g.poll()
	c := newCompiler(g, name, "{main}", p.strict, 1)
	program = &Program{main: c.fn}
	funcs, classes := map[string]bool{}, map[string]bool{}
	for i, s := range body {
		if i&255 == 0 {
			g.poll()
		}
		switch s.op {
		case "function":
			key := lower(s.fn.name)
			if funcs[key] {
				syntax(s.line, 0, "duplicate function %s", s.fn.name)
			}
			funcs[key] = true
			program.funcs = append(program.funcs, c.compileFunction(s.fn))
		case "class":
			key := lower(s.class.name)
			if classes[key] {
				syntax(s.line, 0, "duplicate class %s", s.class.name)
			}
			classes[key] = true
			d := c.compileClass(s.class)
			// Earlier executable statements may register an autoloader or
			// require a base. Preserve their position for dependent declarations.
			if len(c.fn.code) > 0 && (d.parent != "" || len(d.interfaces)+len(d.traits) != 0) {
				c.emit(opDeclareType, s.line, 0, 0, 0, d)
			} else {
				program.classes = append(program.classes, d)
			}
		case "declare":
			if i != 0 {
				syntax(s.line, 0, "strict_types must be first")
			}
		default:
			c.statement(s)
		}
	}
	program.main.optimize(g)
	program.prepareClasses()
	g.poll()
	return program, nil
}
func newCompiler(g *compileGuard, file, name string, strict bool, line int) *compiler {
	return &compiler{guard: g, fn: &function{name: name, file: file, strict: strict, vars: map[string]int{}, line: line}}
}
func (c *compiler) slot(name string) int {
	if n, ok := c.fn.vars[name]; ok {
		return n
	}
	n := c.fn.size
	c.fn.size++
	c.fn.vars[name] = n
	return n
}
func (c *compiler) temp() int {
	if c.live == len(c.temps) {
		c.temps = append(c.temps, c.fn.size)
		c.fn.size++
	}
	n := c.temps[c.live]
	c.live++
	return n
}
func (c *compiler) emit(op opcode, line, a, b, d int, aux any) int {
	i := len(c.fn.code)
	if i&255 == 0 {
		c.guard.poll()
	}
	c.fn.code = append(c.fn.code, instruction{op: op, a: a, b: b, c: d, line: line, aux: aux})
	return i
}
func (c *compiler) pc() int           { return len(c.fn.code) }
func (c *compiler) patch(j int)       { c.fn.code[j].a = c.pc() }
func (c *compiler) jump(line int) int { return c.emit(opJump, line, 0, 0, 0, nil) }
func (c *compiler) literal(v Value, line int) int {
	out := c.temp()
	c.emit(opConst, line, out, 0, 0, v)
	return out
}
func (c *compiler) compileClass(x *classSyntax) *classDef {
	def := &classDef{backing: x.backing, name: x.name, parent: x.parent, final: x.final, kind: x.kind, interfaces: x.interfaces, traits: x.traits, abstract: x.abstract, readonly: x.readonly, file: c.fn.file, line: x.line}
	for _, m := range x.members {
		a := &member{enumCase: m.enumCase, name: m.name, typ: m.typ, access: m.access, static: m.static, constant: m.constant, final: m.final, line: m.line, abstract: m.abstract, readonly: m.readonly}
		if m.fn != nil {
			a.method = c.compileFunction(m.fn)
			if loc := a.method.location; loc != nil {
				loc.class = x.name
			}
			for _, param := range m.fn.params {
				if param.visibility != "" {
					if (param.readonly || x.readonly) && param.typ == "" {
						syntax(m.line, 0, "readonly property must be typed")
					}
					def.members = append(def.members, &member{name: param.name, typ: param.typ, access: param.visibility, line: m.line, readonly: param.readonly || x.readonly})
				}
			}
		}
		if m.def != nil {
			validateDefault(m.def, 0)
			init := newCompiler(c.guard, c.fn.file, "{initializer}", c.fn.strict, m.line)
			v := init.expression(m.def)
			init.emit(opReturn, m.line, v, 0, 0, nil)
			init.fn.optimize(c.guard)
			a.init = init.fn
		}
		def.members = append(def.members, a)
	}
	return def
}
func (c *compiler) compileFunction(s *funcSyntax) *function {
	sub := newCompiler(c.guard, c.fn.file, s.name, c.fn.strict, s.line)
	f := sub.fn
	f.ret = s.ret
	f.captures = s.captures
	for _, a := range s.params {
		slot := sub.slot(a.name)
		typ := a.typ
		if typ != "" && typ != "mixed" && a.def != nil && a.def.op == "lit" && a.def.val.IsNull() {
			typ = implicitNullable(typ)
		}
		f.params = append(f.params, parameter{a.name, typ, slot, a.ref, a.def != nil, a.variadic})
		if a.def != nil {
			if a.def.op != "new" {
				validateDefault(a.def, 0)
			}
			j := sub.emit(opDefined, s.line, 0, slot, 0, nil)
			value := sub.expression(a.def)
			sub.emit(opMove, s.line, slot, value, 0, nil)
			sub.patch(j)
		}
		if typ != "" {
			sub.emit(opCheck, s.line, slot, asInt(a.variadic), 0, typ)
		}
		if a.visibility != "" {
			sub.emit(opPromote, s.line, slot, 0, 0, a.name)
		}
	}
	f.indexParams()
	for _, cap := range f.captures {
		sub.slot(cap.name)
	}
	if f.generator {
		syntax(s.line, 0, "yield in parameter default")
	}
	f.bodyStart = sub.pc()
	sub.live = 0
	sub.block(s.body)
	if f.generator {
		if lower(s.name) == "__construct" {
			syntax(s.line, 0, "constructor cannot be a generator")
		}
		allowed := s.ret == ""
		// PHP 8.5 also accepts a standalone intersection containing
		// Generator, Iterator or Traversable. Inside a union only a
		// standalone compatible alternative counts.
		sep := "|"
		if !strings.Contains(s.ret, "|") {
			sep = "&"
		}
		for _, t := range strings.Split(lower(s.ret), sep) {
			switch t {
			case "generator", "traversable", "iterator", "mixed", "object", "iterable":
				allowed = true
			}
		}
		if !allowed {
			syntax(s.line, 0, "generator has incompatible return type %s", s.ret)
		}
	}
	if s.arrow {
		for name, slot := range f.vars {
			if name != "this" && slot >= 0 {
				isArg := false
				for _, a := range f.params {
					if a.name == name {
						isArg = true
						break
					}
				}
				if !isArg {
					f.captures = append(f.captures, capture{name: name})
				}
			}
		}
		sort.Slice(f.captures, func(i, j int) bool { return f.captures[i].name < f.captures[j].name })
	}
	f.optimize(c.guard)
	return f
}

// A declaration must not run arbitrary host calls while types are linked.
func validateDefault(e *expr, depth int) {
	if e == nil {
		return
	}
	if depth > maxNesting {
		syntax(e.line, 0, "constant expression too deep")
	}
	switch e.op {
	case "lit", "name":
		return
	case "array", "index", "binary", "?:", "::":
	case "unary":
		if e.name == "print" || e.name == "clone" {
			syntax(e.line, 0, "invalid constant expression")
		}
	default:
		syntax(e.line, 0, "expected a constant expression")
	}
	validateDefault(e.x, depth+1)
	validateDefault(e.y, depth+1)
	validateDefault(e.z, depth+1)
	for _, a := range e.args {
		if a.ref {
			syntax(e.line, 0, "invalid reference in constant")
		}
		validateDefault(a.key, depth+1)
		validateDefault(a.value, depth+1)
	}
}

func (f *function) indexParams() {
	// Avoid a quadratic scan when a large function is called with
	// many named arguments. The lookup is immutable after compilation.
	if len(f.params) > 8 {
		f.paramIndex = make(map[string]int, len(f.params))
		for i, p := range f.params {
			if !p.variadic {
				f.paramIndex[p.name] = i
			}
		}
	}
}
