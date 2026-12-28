package php

// In-place maps over a consecutive slice of an existing packed array.
// The producer and consumer of the index must be the same loop variable.
// Exclude aliases and preserve PHP's delayed copy on the first write.
func planIndexMap(code []instruction, index int) (*linearExpr, int) {
	if len(code) < 2 || code[0].op != opLoad || code[0].b != index {
		return nil, -1
	}
	last := code[len(code)-1]
	e := identityExpr()
	var p *place
	switch last.op {
	case opWrite:
		p = last.aux.(*place)
		if len(code) < 4 || len(code) > 10 || code[1].op != opLoad || code[1].b != index ||
			code[2].op != opReadPlace || code[2].b != 0 {
			return nil, -1
		}
		loc := code[2].aux.(*place)
		if loc.base != p.base || !indexedBy(loc, code[1].a) {
			return nil, -1
		}
		var body [7]instruction
		body[0] = instruction{op: opLoad, a: code[2].a, b: index}
		n := 1 + copy(body[1:], code[3:len(code)-1])
		if !e.match(body[:n], index, last.a) {
			return nil, -1
		}
	case opUpdate:
		u := last.aux.(*updateSite)
		p = u.target
		if len(code) != 3 || last.b != code[1].a {
			return nil, -1
		}
		switch u.op {
		case "+", "-":
			if !e.bias.parse(code[1]) {
				return nil, -1
			}
			e.negate = u.op == "-"
		case "*":
			if !e.scale.parse(code[1]) {
				return nil, -1
			}
		case "%":
			if !e.mod.parse(code[1]) {
				return nil, -1
			}
			e.rem = true
		default:
			return nil, -1
		}
	case opInc:
		p = last.aux.(*place)
		if len(code) != 2 {
			return nil, -1
		}
		e.bias = immediate(int64(last.b))
	default:
		return nil, -1
	}
	if !indexedBy(p, code[0].a) || p.base == index {
		return nil, -1
	}
	return &e, p.base
}

func (q *countLoop) mapSlice(f *frame, i, dst *Value, n int64) {
	if dst.kind != KindArray || i.n < 0 {
		return
	}
	a, r := dst.arr(), f.r
	n = min(n, int64(len(a.items))-i.n)
	if a.id != nil || !a.packed() || n < 4 {
		return
	}
	t, ok := q.index.bind(f.slots, i, dst)
	if !ok {
		return
	}
	copyNeeded := a.shared.Load()
	if copyNeeded && (len(a.items) > r.vm.limits.MaxArray || r.memory < 128*int64(len(a.items))+64) {
		return
	}
	for n > 0 {
		batch := min(n, int64(32))
		var values [32]int64
		for j := int64(0); j < batch; j++ {
			p := &a.items[i.n+j].Value
			if p.kind != KindInt || !t.safeAt(p.n) {
				return
			}
			values[j] = t.eval(p.n)
		}
		if copyNeeded {
			if !f.main && f.fn.packedLocal == q.dst+1 && len(a.items) <= 4096 {
				// The checked source is packed, shared and has no PHP
				// references. Preserve the copy-on-write charge and all
				// child snapshots, even when the storage is recycled.
				a = f.copyPacked(dst, a)
			} else {
				a = r.writable(dst)
			}
			copyNeeded = false
		}
		// An indexed write binds the result to this session as usual.
		a.id = r.vm.id
		for j := int64(0); j < batch; j++ {
			a.items[i.n+j].Value.n = values[j]
		}
		n -= batch
		i.n += batch
		r.step(q.cost * batch)
	}
}

// Take a private copy only for a verified, non-escaping packed local. It
// still consumes the same logical budget as ordinary copy on write.
func (f *frame) copyPacked(dst *Value, a *array) *array {
	r := f.r
	r.entries(len(a.items))
	buf := r.vm.packed(len(a.items)).arr()
	buf.items = buf.items[:len(a.items)]
	copy(buf.items, a.items)
	buf.hasInt, buf.next = a.hasInt, a.next
	if !a.sharedChildren {
		for i := range buf.items {
			buf.items[i].Value.share()
		}
	}
	f.privateCopy = buf
	dst.data = buf
	return buf
}
