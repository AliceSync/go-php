package php

import (
	"context"
	"fmt"
	"path"
	"strings"
)

// DependencyState describes how one potential load resolves using only
// the supplied modules and the built-in types. An SPL loader or filesystem
// may produce a different result at execution time.
type DependencyState string

const (
	DependencyResolved  DependencyState = "resolved"
	DependencyBuiltin   DependencyState = "builtin"
	DependencyMissing   DependencyState = "missing"
	DependencyDynamic   DependencyState = "dynamic"
	DependencyInvalid   DependencyState = "invalid"
	DependencyAmbiguous DependencyState = "ambiguous"
)

// Dependency is one load site. Name is the literal path or class name,
// Target is its resolved file, Owner is the type for declaration edges.
// Names and virtual paths can contain private application data.
type Dependency struct {
	File                      string
	Line                      int
	Kind, Owner, Name, Target string
	State                     DependencyState
}

// DuplicateSymbol points to both declarations of a type or function.
type DuplicateSymbol struct {
	Kind, Name string
	File       string
	Line       int
	FirstFile  string
	FirstLine  int
}

// DependencyReport is a detached static inventory. Each cycle group is a
// strongly connected component, not necessarily a single simple cycle.
type DependencyReport struct {
	Files                  []string
	Types                  int
	Dependencies           []Dependency
	Duplicates             []DuplicateSymbol
	FileCycles, TypeCycles [][]string
}

// Analyze scans the original module set. It does not execute PHP, load
// files or invoke host callbacks.
func (p *Project) Analyze(ctx context.Context) (*DependencyReport, error) {
	return p.Modules().Analyze(ctx)
}

type declaration struct {
	file        string
	line, index int
	duplicate   bool
}

type analyzer struct {
	ctx                      context.Context
	err                      error
	report                   DependencyReport
	files                    map[string]int
	types, functions         map[string]declaration
	fileGraph, typeGraph     dependencyGraph
	work, text, declarations int
}

// Analyze reports potential dependencies even when duplicate declarations
// would prevent Prepare. It scans the portable instructions, including
// method bodies, closures, and unreachable branches. Dynamic sites and
// missing externals are advisory; validate the real entry before publishing.
func (m *Modules) Analyze(ctx context.Context) (*DependencyReport, error) {
	if m == nil {
		return nil, fmt.Errorf("nil modules")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := contextStatus(ctx); err != nil {
		return nil, err
	}
	if len(m.files) > maxProjectFiles {
		return nil, fmt.Errorf("project file count: %w", ErrLimit)
	}
	a := &analyzer{ctx: ctx, files: make(map[string]int, len(m.files)), types: make(map[string]declaration), functions: make(map[string]declaration)}
	a.report.Files = m.names()
	for _, name := range a.report.Files {
		if !a.charge(len(name)) {
			return nil, a.err
		}
		a.files[name] = a.fileGraph.node(name)
		p := m.files[name]
		for _, d := range p.classes {
			a.class(d, true)
			if a.err != nil {
				return nil, a.err
			}
		}
		for _, f := range p.funcs {
			a.declare("function", f.name, f.file, f.line)
			a.function(f)
			if a.err != nil {
				return nil, a.err
			}
		}
		a.function(p.main)
		if a.err != nil {
			return nil, a.err
		}
	}
	a.report.Types = len(a.types)
	for i := range a.report.Dependencies {
		if !a.charge(0) {
			return nil, a.err
		}
		d := &a.report.Dependencies[i]
		if d.State == "" {
			a.resolve(d)
		}
	}
	a.report.FileCycles = a.fileGraph.cycles()
	a.report.TypeCycles = a.typeGraph.cycles()
	if err := contextStatus(ctx); err != nil {
		return nil, err
	}
	return &a.report, nil
}

// Bound analysis independently of the optional prelink planner. The
// instruction count includes scanned declarations, members and edges.
func (a *analyzer) charge(n int) bool {
	if a.err != nil {
		return false
	}
	a.work++
	a.text += n
	if a.work > 8<<20 || a.text > maxProjectSource || a.declarations > maxProjectTypes || len(a.report.Dependencies) > maxProjectTypes {
		a.err = fmt.Errorf("project analysis budget: %w", ErrLimit)
	} else if a.work&1023 == 0 {
		a.err = contextStatus(a.ctx)
	}
	return a.err == nil
}

func (a *analyzer) declare(kind, name, file string, line int) {
	a.declarations++
	if !a.charge(len(name)) {
		return
	}
	key := lower(name)
	table := a.types
	if kind == "function" {
		table = a.functions
	}
	if prev, ok := table[key]; ok {
		a.report.Duplicates = append(a.report.Duplicates, DuplicateSymbol{kind, name, file, line, prev.file, prev.line})
		prev.duplicate = true
		table[key] = prev
		return
	}
	d := declaration{file: file, line: line}
	if kind == "type" {
		d.index = a.typeGraph.node(name)
	}
	table[key] = d
}

func (a *analyzer) add(d Dependency, known bool) {
	if !a.charge(len(d.Name) + len(d.Owner)) {
		return
	}
	if !known {
		d.State = DependencyDynamic
	}
	a.report.Dependencies = append(a.report.Dependencies, d)
}

func (a *analyzer) class(d *classDef, indexed bool) {
	var owner string
	if indexed {
		a.declare("type", d.name, d.file, d.line)
		owner = d.name
	}
	edge := func(kind, name string) {
		a.add(Dependency{File: d.file, Line: d.line, Kind: kind, Owner: owner, Name: name}, true)
	}
	if d.parent != "" {
		edge("extends", d.parent)
	}
	for _, n := range d.interfaces {
		if a.err != nil {
			return
		}
		if d.kind == "interface" {
			edge("extends", n)
		} else {
			edge("implements", n)
		}
	}
	for _, n := range d.traits {
		if a.err != nil {
			return
		}
		edge("trait", n)
	}
	for _, m := range d.members {
		if !a.charge(0) {
			return
		}
		a.function(m.method)
		a.function(m.init)
	}
}

func (a *analyzer) function(f *function) {
	if f == nil || !a.charge(0) {
		return
	}
	for pc, x := range f.code {
		if !a.charge(0) {
			return
		}
		d := Dependency{File: f.file, Line: x.line}
		var known bool
		switch x.op {
		case opRequire, opInclude:
			d.Kind = "require"
			if x.op == opInclude {
				d.Kind = "include"
			}
			if x.c != 0 {
				d.Kind += "_once"
			}
			d.Name, known = moduleLiteral(f, pc, x.b)
		case opCall:
			site := x.aux.(*callSite)
			switch site.op {
			case "new":
				d.Kind = "new"
			case "::":
				d.Kind = "static"
			default:
				continue
			}
			d.Name, known = classLiteral(f, pc, site.target)
		case opClassConst, opStatic:
			if x.op == opClassConst && nameIs(x.aux.(string), "class") {
				continue
			}
			d.Kind = "static"
			d.Name, known = classLiteral(f, pc, x.b)
		case opDeclareType, opDeclare:
			switch y := x.aux.(type) {
			case *classDef:
				a.class(y, x.op == opDeclareType)
			case *function:
				a.function(y)
			}
			continue
		case opClosure:
			a.function(x.aux.(*closureSite).fn)
			continue
		default:
			continue
		}
		a.add(d, known)
	}
}

// Only fold a literal or two adjacent literals joined by ".". In
// particular, never carry a temporary value across branches or statements.
func moduleLiteral(f *function, pc, slot int) (string, bool) {
	atom := func(x instruction, slot int) (string, bool) {
		if x.a == slot {
			switch x.op {
			case opConst:
				if v := x.aux.(Value); v.kind == KindString {
					return v.str(), true
				}
			case opName:
				switch lower(x.aux.([2]string)[0]) {
				case "__dir__":
					return path.Dir(f.file), true
				case "__file__":
					return f.file, true
				}
			}
		}
		return "", false
	}
	if pc == 0 {
		return "", false
	}
	x := f.code[pc-1]
	if pc >= 3 && x.a == slot && x.op == opBinary && x.aux == "." {
		l, ok := atom(f.code[pc-3], x.b)
		r, ok2 := atom(f.code[pc-2], x.c)
		if ok && ok2 && len(l)+len(r) <= 4096 {
			return l + r, true
		}
		return "", false
	}
	return atom(x, slot)
}

// Class targets precede their argument expressions. Restrict lookback
// to a short straight-line sequence of temporary register writes.
func classLiteral(f *function, pc, slot int) (string, bool) {
	for i := pc - 1; i >= 0 && i >= pc-64; i-- {
		x := f.code[i]
		switch x.op {
		case opConst, opName, opLoad, opCall, opUnary, opBinary, opAdd, opSub, opMul, opLT, opLE, opProp, opIndex, opClassConst, opStatic, opEmptyArray:
			if x.a != slot {
				continue
			}
			if x.op == opConst {
				if v := x.aux.(Value); v.kind == KindString {
					return v.str(), true
				}
			}
		}
		break
	}
	return "", false
}

func (a *analyzer) resolve(d *Dependency) {
	module := false
	switch d.Kind {
	case "include", "include_once", "require", "require_once":
		module = true
		if len(d.Name) == 0 || len(d.Name) > 4096 {
			d.State = DependencyInvalid
			return
		}
		first, relative, valid := modulePaths(d.File, d.Name)
		if _, ok := a.files[first]; ok {
			d.Target = first
		} else if !valid || !validFile(relative) {
			d.State = DependencyInvalid
			return
		} else if _, ok := a.files[relative]; ok {
			d.Target = relative
		}
	default:
		key := lower(strings.TrimPrefix(d.Name, "\\"))
		switch key {
		case "self", "parent", "static":
			d.State = DependencyDynamic
			return
		}
		if builtinClasses[key] != nil {
			d.State = DependencyBuiltin
			return
		}
		if dest, ok := a.types[key]; ok {
			if dest.duplicate {
				d.State = DependencyAmbiguous
				return
			}
			d.Target = dest.file
			if d.Owner != "" {
				if src, ok := a.types[lower(d.Owner)]; ok && !src.duplicate {
					a.typeGraph.link(src.index, dest.index)
				}
			}
		}
	}
	if d.Target == "" {
		d.State = DependencyMissing
		return
	}
	d.State = DependencyResolved
	if module || d.File != d.Target {
		a.fileGraph.link(a.files[d.File], a.files[d.Target])
	}
}

// Iterative Kosaraju traversal keeps Go stack usage independent of the
// length of a dependency chain, including cycles spanning every file.
type dependencyGraph struct {
	names   []string
	out, in [][]int
}

func (g *dependencyGraph) node(name string) int {
	g.names = append(g.names, name)
	g.out = append(g.out, nil)
	g.in = append(g.in, nil)
	return len(g.names) - 1
}
func (g *dependencyGraph) link(from, to int) {
	g.out[from] = append(g.out[from], to)
	g.in[to] = append(g.in[to], from)
}
func (g *dependencyGraph) cycles() [][]string {
	var groups [][]string
	type cursor struct{ v, i int }
	var stack []cursor
	var order []int
	seen := make([]bool, len(g.names))
	for i := range g.names {
		if seen[i] {
			continue
		}
		seen[i] = true
		stack = append(stack, cursor{v: i})
		for len(stack) > 0 {
			c := &stack[len(stack)-1]
			if c.i < len(g.out[c.v]) {
				next := g.out[c.v][c.i]
				c.i++
				if !seen[next] {
					seen[next] = true
					stack = append(stack, cursor{v: next})
				}
			} else {
				order = append(order, c.v)
				stack = stack[:len(stack)-1]
			}
		}
	}
	var members []int
	for i := len(order) - 1; i >= 0; i-- {
		v := order[i]
		if !seen[v] {
			continue
		}
		seen[v] = false
		members = append(members[:0], v)
		self := false
		for j := 0; j < len(members); j++ {
			for _, next := range g.in[members[j]] {
				if next == members[j] {
					self = true
				}
				if seen[next] {
					seen[next] = false
					members = append(members, next)
				}
			}
		}
		if len(members) > 1 || self {
			group := make([]string, len(members))
			for j, m := range members {
				group[j] = g.names[m]
			}
			groups = append(groups, group)
		}
	}
	return groups
}
