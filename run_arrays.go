package php

func (r *run) narrowedArrays() bool {
	return r.restricted && r.vm.limits.MaxArray < r.vm.beforeRun.MaxArray
}

// Sessions can keep arrays alive behind handles, references and suspended
// iterators. Check the retained PHP state before executing any instructions.
// Handles kept solely by Go are checked separately when they reenter the VM.
func (r *run) checkRunArrays() {
	s := arrayScan{r: r}
	s.roots()
	s.drain()
}

func (vm *VM) hasArrayRoots() bool {
	return vm.globals.binding.kind != KindNull || len(vm.globals.more) != 0 ||
		len(vm.consts) != 0 || len(vm.loaders) != 0 || len(vm.statics) != 0 || len(vm.fieldValues) != 0
}

func (s *arrayScan) roots() {
	vm := s.r.vm
	if !vm.hasArrayRoots() {
		return
	}
	if vm.globals.binding.kind != KindNull {
		s.value(vm.globals.binding)
	}
	for _, v := range vm.globals.more {
		s.value(v)
	}
	for _, v := range vm.consts {
		s.value(v)
	}
	for _, v := range vm.loaders {
		s.value(v)
	}
	for _, cell := range vm.statics {
		s.static(cell)
	}
	for _, state := range vm.fieldValues {
		s.value(state.value)
	}
}

// Queue only interpreter-owned pointer types. Charge each unique node
// before growing the work list and visit each slot under the step budget.
// The graph may have cycles or long chains unrelated to PHP call depth.
type arrayScan struct {
	r       *run
	first   any // a single additional owner needs neither a map nor a slice
	queued  bool
	seen    map[any]bool
	pending []any
	source  *array // already visited inline during a structural copy
	target  *Value // non-nil for reference checks
	owner   *Value // count aliases of the same array variable only once
	matches int
	aliases map[*Value]bool // additional targets, true once two bindings share a cell
}

// Alias scans visit maps in Go's iteration order. Charge one uniform
// unit for each slot and two for each queued node, so an interruption
// always leaves the same counters, regardless of traversal order.
func (s *arrayScan) visit() {
	s.r.step(1)
	if s.target != nil || s.source != nil {
		s.r.alloc(48)
	}
}

func (s *arrayScan) value(v Value) {
	s.visit()
	if v.kind == kindRef {
		if s.target != nil {
			s.binding(v.refTarget())
		} else if s.source != nil && s.arrayBinding(v.refTarget()) {
			return
		}
	}
	switch v = v.read(); v.kind {
	case KindArray, KindObject, KindClosure, kindIterator:
		s.push(v.data)
	}
}

// In an ownership check a source table has no children. Its first
// distinct cell is enough to tell whether a second owner exists.
func (s *arrayScan) arrayBinding(p *Value) bool {
	if p.kind != KindArray || p.arr() != s.source {
		return false
	}
	if s.owner != p {
		s.owner = p
		s.matches++
	}
	return true
}

func (s *arrayScan) binding(p *Value) {
	if p == s.target {
		s.matches++
	} else if s.aliases != nil {
		_, seen := s.aliases[p]
		s.aliases[p] = seen
	}
}

func (s *arrayScan) static(p *Value) {
	// Static variables are stored as bare cells between invocations.
	if s.target != nil {
		s.binding(p)
	} else if s.source != nil && s.arrayBinding(p) {
		s.visit()
		return
	}
	s.value(*p)
}

func (s *arrayScan) push(node any) {
	if a, ok := node.(*array); ok {
		if a == s.source {
			if s.target == nil {
				s.matches++
			}
			return
		}
		limit := s.r.vm.limits.MaxArray
		if len(a.items) > limit {
			s.r.arrayLimit("array size exceeded", 0, int64(len(a.items)))
		}
		if shape := dataShape(a.shape.Load()); shape.fits(0, limit) {
			// A validated subtree has no references. It can still own
			// an empty table with an append history. Only empty-table
			// separation needs to look for such a plain child.
			if shape&emptyHistoryBit == 0 || s.source == nil || s.target != nil || len(s.source.items) != 0 || len(a.items) == 0 {
				return
			}
		}
	}
	if s.first == node || s.seen[node] {
		return
	}
	if s.target == nil && s.source == nil {
		s.r.alloc(96)
	} else {
		s.visit()
	}
	if s.first == nil {
		s.first, s.queued = node, true
		return
	}
	table(&s.seen)[node] = true
	s.pending = append(s.pending, node)
}

func (s *arrayScan) scope(sc scope) {
	s.value(sc.self)
	if sc.closure != nil {
		s.push(sc.closure)
	}
}

func (s *arrayScan) members(a *array) {
	for _, item := range a.items {
		s.value(item.Value)
	}
}

func (s *arrayScan) drain() {
	for s.queued || len(s.pending) > 0 {
		s.visit()
		node := s.first
		if s.queued {
			s.queued = false
		} else {
			i := len(s.pending) - 1
			node = s.pending[i]
			s.pending = s.pending[:i]
		}
		switch n := node.(type) {
		case *referenceIteration:
			s.static(n.cell)
		case *array:
			s.members(n)
		case *object:
			for _, slot := range n.order {
				s.value(*slot.cell)
			}
			if n.exception != nil {
				s.value(n.exception.previous)
			}
			if n.gen != nil {
				s.push(n.gen)
			}
		case *closure:
			s.scope(n.scope)
			s.value(n.target)
			for _, v := range n.captured {
				s.value(v)
			}
			for _, cell := range n.statics {
				s.static(cell)
			}
		case *generator:
			s.generator(n)
		}
	}
}

func (s *arrayScan) generator(g *generator) {
	s.value(g.returned)
	if g.genFrame == nil {
		return
	}
	s.scope(g.scope)
	s.value(g.result)
	s.value(g.key)
	s.value(g.value)
	if s.target == nil && s.source == nil {
		for _, v := range g.slots {
			s.value(v)
		}
		for _, v := range g.extra {
			s.value(v)
		}
	} else if g.status != genRunning {
		s.locals(&g.frame)
	}
	for _, h := range g.handlers {
		s.value(h.result)
		if h.err != nil {
			s.value(h.err.thrown)
		}
	}
	d := &g.delegate
	if d.array != nil {
		s.push(d.array)
	}
	if d.child != nil {
		s.push(d.child)
	}
	if d.iterator != nil {
		s.push(d.iterator)
	}
}
