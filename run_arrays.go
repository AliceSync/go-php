package php

func (r *run) narrowedArrays() bool {
	return r.restricted && r.vm.limits.MaxArray < r.vm.beforeRun.MaxArray
}

// Sessions can keep arrays alive behind handles, references and suspended
// iterators. Check the retained PHP state before executing any instructions.
// Handles kept solely by Go are checked separately when they reenter the VM.
func (r *run) checkRunArrays() {
	vm := r.vm
	s := arrayScan{r: r}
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
		s.value(*cell)
	}
	for _, state := range vm.fieldValues {
		s.value(state.value)
	}
	s.drain()
}

// Queue only interpreter-owned pointer types. Charge each unique node
// before growing the work list and visit each slot under the step budget.
// The graph may have cycles or long chains unrelated to PHP call depth.
type arrayScan struct {
	r       *run
	seen    map[any]bool
	pending []any
}

func (s *arrayScan) value(v Value) {
	s.r.step(1)
	switch v = v.read(); v.kind {
	case KindArray, KindObject, KindClosure, kindIterator:
		s.push(v.data)
	}
}

func (s *arrayScan) push(node any) {
	if a, ok := node.(*array); ok {
		limit := s.r.vm.limits.MaxArray
		if len(a.items) > limit {
			s.r.arrayLimit("array size exceeded", 0, int64(len(a.items)))
		}
		if a.fits(0, limit) {
			return
		}
	}
	if !s.seen[node] {
		s.r.alloc(96)
		table(&s.seen)[node] = true
		s.pending = append(s.pending, node)
	}
}

func (s *arrayScan) scope(sc scope) {
	s.value(sc.self)
	if sc.closure != nil {
		s.push(sc.closure)
	}
}

func (s *arrayScan) drain() {
	for len(s.pending) > 0 {
		s.r.step(1)
		i := len(s.pending) - 1
		node := s.pending[i]
		s.pending = s.pending[:i]
		switch n := node.(type) {
		case *array:
			for _, item := range n.items {
				s.value(item.Value)
			}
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
				s.value(*cell)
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
	for _, v := range g.slots {
		s.value(v)
	}
	for _, v := range g.extra {
		s.value(v)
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
