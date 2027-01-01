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

type copyMode uint8

const (
	copyMembers copyMode = iota
	checkOwners
	keepReferences
)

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
	mode     copyMode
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
		if !cell.escaped {
			if cell.bindings == 0 {
				return c.unbound(&cell.value)
			}
			if !cell.suspendable {
				return v.promote()
			}
		}
	}
	p := v.refTarget()
	if c.detached == p {
		return c.unbound(p)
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
	return c.unbound(p)
}

// A write can require a physical copy for a Go snapshot or a past
// assignment even though PHP would update the table in place. In that
// case a by-reference callback must still receive a writable element.
// Give it a distinct cell so it cannot change an older Go snapshot.
func (c *arrayCopy) unbound(p *Value) Value {
	if c.mode == checkOwners {
		c.mode = copyMembers
		if c.r.soleOwner(c.src) {
			c.mode = keepReferences
		}
	}
	if c.mode == keepReferences {
		return Value{kind: kindRef, n: 1, data: &bindingCell{value: p.share()}}
	}
	return p.share()
}

// Finding one other binding is enough. A tiny array in a named slot can
// also prove this, but only for a single known source with separate storage.
// A second variable pointing at the source table is not a second member.
func (c *arrayCopy) holds(v Value, p *Value) bool {
	if v.kind == kindRef {
		cell := v.refTarget()
		if cell == p {
			return true
		}
		v = *cell
	}
	if v.kind == KindArray && c.src != nil && len(c.inputs) == 0 {
		a := v.arr()
		if a != c.src && a.id != nil && len(a.items) <= smallMapLimit {
			for i := range a.items {
				if w := a.items[i].Value; w.kind == kindRef && w.refTarget() == p {
					return true
				}
			}
		}
	}
	return false
}

// Bound the probe and charge whole tables before scanning unordered maps.
func (c *arrayCopy) bound(p *Value) bool {
	g := &c.r.vm.globals
	if len(g.more) > 128 {
		return false
	}
	c.r.step(1 + int64(len(g.more)))
	if c.holds(g.binding, p) {
		return true
	}
	for _, v := range g.more {
		if c.holds(v, p) {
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
		if mask := f.fn.localMask; mask != 0 {
			for mask != 0 {
				if c.holds(f.slots[mask.pop()], p) {
					return true
				}
			}
			continue
		}
		for _, slot := range f.fn.vars {
			if c.holds(f.slots[slot], p) {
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
	s.liveRoots()
	c.aliases = s.aliases
	if s.matches > 1 {
		c.direct = p
	} else {
		c.detached = p
	}
}

type emptyWrite uint8

const (
	keepStorage emptyWrite = iota
	sortValues
	insertFirst
)

// Empty tables have no members or indexes to copy. Keep the next key
// even after a true by-value separation. Only an in-place PHP write
// retains the storage type. Value sorts convert it to mixed storage.
func (r *run) separateEmpty(src *array, op emptyWrite) Value {
	keep := src.hasEmptyHistory() && r.soleOwner(src)
	// appendPair would allocate two rows on the first write to key 0.
	// Inline those rows only when the next entry charge is known to fit
	// and no traversal or storage metadata can consume its budget first.
	n := 0
	if op == insertFirst && src.extra == nil && r.memory >= 128 && r.vm.limits.MaxArray >= 2 {
		n = 2
	}
	v := makeArray(n)
	dst := v.arr()
	dst.next, dst.hasInt, dst.id = src.next, src.hasInt, src.id
	if keep {
		if op == sortValues {
			dst.origin = mixedArray
		} else {
			dst.inheritStorage(src)
		}
	}
	src.continueTraversal(r, dst)
	return v
}

// Two different PHP variables holding the same table prove sharing.
// Several names for one reference cell count as a single owner. Only
// a flat scope without external roots can also prove exclusivity here.
func (r *run) soleOwner(a *array) bool {
	if f := r.current; f != nil && f.fn.localMask != 0 {
		var owner *Value
		flat := true
		for mask := f.fn.localMask; mask != 0; {
			p := f.slots[mask.pop()].target()
			if p.kind < KindArray || p.kind == kindUndefined {
				continue
			}
			if p.kind != KindArray || p.arr() != a {
				flat = false
				continue
			}
			if owner != nil && owner != p {
				r.step(int64(len(f.fn.vars)))
				return false
			}
			owner = p
		}
		if flat && !f.main && f.caller == nil && len(f.fn.temporaries) == 0 &&
			f.scope.self.kind == KindNull && f.scope.closure == nil && len(f.extra) == 0 &&
			r.transient.inputs == nil && len(r.transient.output) == 0 && r.transient.parent == nil &&
			len(r.selfCycles) == 0 && !r.vm.hasArrayRoots() {
			r.step(int64(len(f.fn.vars)))
			return true
		}
	}
	s := arrayScan{r: r, source: a}
	s.liveRoots()
	return s.matches <= 1
}

func (s *arrayScan) liveRoots() {
	s.roots()
	for group := &s.r.transient; group != nil; group = group.parent {
		for _, input := range group.inputs {
			s.value(input)
		}
		for _, row := range group.output {
			s.value(row.Value)
		}
	}
	for v := range s.r.selfCycles {
		if s.stillCyclic(v) {
			s.push(v.data)
		} else {
			delete(s.r.selfCycles, v)
		}
	}
	for f := s.r.current; f != nil; f = f.caller {
		s.scope(f.scope)
		s.locals(f)
	}
	s.drain()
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
	if mask := f.fn.localMask; mask != 0 {
		for mask != 0 {
			s.value(f.slots[mask.pop()])
		}
	} else {
		for _, slot := range f.fn.vars {
			s.value(f.slots[slot])
		}
	}
	for _, v := range f.extra {
		s.value(v)
	}
}
