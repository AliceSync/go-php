package php

// Collection builtins and a final unpacked iterator can run PHP before a
// callee owns the argument list. Make only live arguments and completed
// result rows observable during that interval, including nested callbacks.
type transientRoots struct {
	inputs []Value
	output []Pair
	parent *transientRoots
}

func (r *run) holdInputs(inputs []Value) *transientRoots {
	var parent *transientRoots
	if r.transient.inputs != nil {
		r.alloc(64)
		saved := r.transient
		parent = &saved
	}
	r.transient = transientRoots{inputs: inputs, parent: parent}
	return parent
}

func (r *run) releaseInputs(parent *transientRoots) {
	if parent == nil {
		r.transient = transientRoots{}
	} else {
		r.transient = *parent
	}
}

// Array assignment can share the same storage until the first write. When a
// member is actually copied, PHP keeps its reference only if another binding
// is still live. Never use Go GC timing or the sticky shared/escaped flags
// as a proxy for the lifetime of an explicit PHP alias.
type arrayCopy struct {
	r        *run
	src      *array
	inputs   []Value
	direct   *Value
	detached *Value
	aliases  map[*Value]bool
}

func (c *arrayCopy) member(v Value) Value {
	if v.kind != kindRef {
		return v.share()
	}
	return c.reference(v)
}

// A user callback may have changed which bindings are still live.
func (c *arrayCopy) invalidate() { c.direct, c.detached, c.aliases = nil, nil, nil }

func (c *arrayCopy) reference(v Value) Value {
	if v.n != 0 {
		cell := v.data.(*bindingCell)
		// A suspended generator may have been discarded without a
		// normal frame exit. A positive count still needs a live owner.
		if !cell.escaped && cell.bindings == 0 {
			return cell.value.share()
		}
	}
	p := v.refTarget()
	if c.detached == p {
		return p.share()
	}
	if c.aliases == nil {
		if c.direct == p || (c.direct == nil && c.bound(p)) {
			c.direct = p
			return v.promote()
		}
		c.scan(p)
	}
	if c.direct == p || c.aliases[p] {
		return v.promote()
	}
	return p.share()
}

// A named variable is always a distinct owner of an array element.
// Prove the common single-alias case without walking other arrays.
// Bound the probe and charge whole tables before scanning unordered maps.
func (c *arrayCopy) bound(p *Value) bool {
	g := &c.r.vm.globals
	if len(g.more) > 128 {
		return false
	}
	c.r.step(1 + int64(len(g.more)))
	if g.binding.kind == kindRef && g.binding.refTarget() == p {
		return true
	}
	for _, v := range g.more {
		if v.kind == kindRef && v.refTarget() == p {
			return true
		}
	}
	for f := c.r.current; f != nil; f = f.caller {
		if f.main {
			continue
		}
		if len(f.fn.vars) > 128 {
			return false
		}
		c.r.step(1 + int64(len(f.fn.vars)))
		for _, slot := range f.fn.vars {
			if v := f.slots[slot]; v.kind == kindRef && v.refTarget() == p {
				return true
			}
		}
	}
	return false
}

// Visit each container once, even if many PHP values share its storage.
// Only explicit references need this scan. Share it across the whole copy,
// including every output chunk, and never retain it across VM operations.
func (c *arrayCopy) scan(p *Value) {
	s := arrayScan{r: c.r, source: c.src, target: p}
	// Most copies involve just one table. Mark it visited upfront so
	// a simple list needs neither a graph worklist nor a visited map.
	if s.source == nil && len(c.inputs) != 0 && c.inputs[0].kind == KindArray {
		s.source = c.inputs[0].arr()
	}
	// Count the first target inline. Only multiple inputs or a second
	// reference in the source need a general index. Other variables are
	// still walked, but never indexed in the single-target case.
	if len(c.inputs) > 1 {
		s.aliases = make(map[*Value]bool)
	}
	if s.source != nil {
		for _, item := range s.source.items {
			v := item.Value
			if v.kind == kindRef && s.aliases == nil && v.refTarget() != p {
				s.aliases = make(map[*Value]bool)
			}
			s.value(v)
		}
	}
	for _, v := range c.inputs {
		s.value(v)
	}
	s.roots()
	for group := &c.r.transient; group != nil; group = group.parent {
		for _, input := range group.inputs {
			s.value(input)
		}
		for _, row := range group.output {
			s.value(row.Value)
		}
	}
	for v := range c.r.selfCycles {
		if s.stillCyclic(v) {
			s.push(v.data)
		} else {
			delete(c.r.selfCycles, v)
		}
	}
	for f := c.r.current; f != nil; f = f.caller {
		s.scope(f.scope)
		s.locals(f)
	}
	s.drain()
	c.aliases = s.aliases
	if s.matches > 1 {
		c.direct = p
	} else {
		c.detached = p
	}
}

// PHP does not drop references owned by an unreachable self-cycle until
// cycle collection. Limit this retention to one top-level invocation. The
// regular run cleanup also releases these roots on exceptions and limits.
func (r *run) deferCycle(v Value) {
	if !r.selfCycles[v] {
		r.alloc(96)
		table(&r.selfCycles)[v] = true
	}
}

// An assignment, deletion or COW can break the original self-edge.
// Do not treat an already dismantled cycle as a surviving owner.
func (s *arrayScan) stillCyclic(v Value) bool {
	s.visit()
	switch v.kind {
	case KindArray:
		for _, p := range v.arr().items {
			s.visit()
			if p.Value.read() == v {
				return true
			}
		}
	case KindObject:
		for _, p := range v.obj().order {
			s.visit()
			if p.cell.read() == v {
				return true
			}
		}
	}
	return false
}

func (s *arrayScan) locals(f *frame) {
	for _, root := range f.fn.temporaries {
		s.visit()
		if f.activePC >= root.start && f.activePC <= root.end {
			// A borrowed register never creates a PHP reference by itself.
			s.value(f.slots[root.slot].read())
		}
	}
	// Main and included frames borrow their slots from globals or a caller.
	if f.main {
		return
	}
	for _, slot := range f.fn.vars {
		s.value(f.slots[slot])
	}
	for _, v := range f.extra {
		s.value(v)
	}
}
