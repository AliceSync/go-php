package php

// Recognize a pure three-way comparison of two identical integer
// projections. Actual sorting remains the same stable sort over original
// entries. Equal keys keep their input order, including with usort.
type comparator struct {
	fields  *fieldOrder
	row     rowExpr
	t       transform
	reverse bool
	cost    int64
}

func (fn *function) planCompare() *comparator {
	if len(fn.params) != 2 || len(fn.captures) != 0 || fn.generator || fn.ret != "" && lower(fn.ret) != "int" {
		return nil
	}
	code := fn.code
	var typ string
	for _, p := range fn.params {
		if p.ref || p.optional || p.variadic {
			return nil
		}
		if p.typ != "" {
			if typ != "" && typ != lower(p.typ) {
				return nil
			}
			typ = lower(p.typ)
			if (typ != "int" && typ != "array") || len(code) == 0 || code[0].op != opCheck || code[0].a != p.slot || code[0].b != 0 || code[0].aux != p.typ {
				return nil
			}
			code = code[1:]
		}
	}
	if typ != "int" && len(code) == 15 {
		return fn.planFieldOrder(code)
	}
	if len(code) < 4 || len(code) > 2*maxRowTerms+2 || len(code)%2 != 0 {
		return nil
	}
	ret, cmp := code[len(code)-1], code[len(code)-2]
	if ret.op != opReturn || cmp.op != opBinary || cmp.aux != "<=>" || cmp.a != ret.a {
		return nil
	}
	code = code[:len(code)-2]
	n := len(code) / 2
	left, right := fn.params[0].slot, fn.params[1].slot
	if typ != "int" && code[0].op == opConst {
		if expr, reverse := compareRows(code, left, right, cmp.b, cmp.c); expr != nil {
			return &comparator{row: expr, reverse: reverse, cost: int64(1 + len(fn.code))}
		}
		return nil
	}
	if typ == "array" {
		return nil
	}
	reverse := code[0].b == right
	if reverse {
		left, right = right, left
	}
	var a, b linearExpr
	if !a.match(code[:n], left, cmp.b) || !b.match(code[n:], right, cmp.c) || a != b ||
		a.scale.slot >= 0 || a.bias.slot >= 0 || a.mod.slot >= 0 {
		return nil
	}
	t, ok := a.bind(nil)
	if !ok {
		return nil
	}
	return &comparator{t: t, reverse: reverse, cost: int64(1 + len(fn.code))}
}

func (q *comparator) compare(r *run, a, b Value) (int, bool) {
	if q.fields != nil || q.row != nil || a.kind != KindInt || b.kind != KindInt || q.cost > r.steps ||
		!q.t.safeAt(a.n) || !q.t.safeAt(b.n) {
		return 0, false
	}
	x, y := q.t.eval(a.n), q.t.eval(b.n)
	r.step(q.cost)
	if q.reverse {
		return cmp(y, x), true
	}
	return cmp(x, y), true
}

// Sort compact indices and precompute the projected integers. The VM's
// existing per-entry charge covers the pair copy and compact index. Only
// scalar keys are cached, never input arrays, closures or object handles.
type projection struct {
	value int64
	index int
}

func (q *comparator) sorted(r *run, src *array, reset, main bool, compare func(Pair, Pair) int) *array {
	n := len(src.items)
	if n < 16 || int64(n-1) > r.steps/(q.cost+1) {
		return nil
	}
	fields := q.fields
	if len(q.row) == 1 && q.row[0].op == opReadPlace && src.items[0].Value.kind == KindArray {
		k := q.row[0].field
		first := 0
		if x := k.hinted(src.items[0].Value.arr(), &first); x != nil && x.kind == KindString {
			fields = &fieldOrder{first: sortField{k, q.reverse}}
		}
	}

	var indices []int64
	var order []projection
	if fields != nil {
		indices = fields.positions(r, src.items, compare, q.cost+1)
		if indices == nil {
			return nil
		}
	} else {
		order = q.positions(r, src.items, compare)
		if order == nil {
			return nil
		}
		if reset && q.row == nil && src.id == nil && n >= 32 {
			dst := r.vm.packed(n).arr()
			dst.items = dst.items[:n]
			dst.next, dst.hasInt = int64(n), true
			for i, k := range order {
				dst.items[i].setInts(int64(i), src.items[k.index].Value.n)
			}
			if main {
				dst.origin = packedScratch
			}
			return dst
		}
	}

	// Every source member was checked as an integer or a non-reference
	// row. Share nested arrays just as copyItems does. A host array was
	// already published with all children shared.
	dst := makeList(n).arr()
	dst.id = src.id
	for i := range dst.items {
		var j int
		if order != nil {
			j = order[i].index
		} else {
			j = int(indices[i])
		}
		if reset {
			dst.items[i].Key = Int(int64(i))
		} else {
			dst.items[i].Key = src.items[j].Key
		}
		v := src.items[j].Value
		if src.origin != hostArray {
			v = v.share()
		}
		dst.items[i].Value = v
	}
	if !reset {
		dst.next, dst.hasInt = src.next, src.hasInt
		dst.reindex()
		dst.origin = mixedArray
	}
	return dst
}

func (q *comparator) positions(r *run, src []Pair, compare func(Pair, Pair) int) []projection {
	n := len(src)
	order := r.vm.projections
	if cap(order) < n {
		order = make([]projection, n)
		if n <= 4096 {
			r.vm.projections = order[:0]
		}
	} else {
		order = order[:n]
	}
	var hints rowHints
	for i := range src {
		if i&255 == 255 {
			r.poll()
		}
		v := &src[i].Value
		if q.row != nil {
			z, ok := q.row.eval(*v, &hints)
			if !ok {
				return nil
			}
			order[i] = projection{z, i}
		} else {
			if v.kind != KindInt || !q.t.safeAt(v.n) {
				return nil
			}
			order[i] = projection{q.t.eval(v.n), i}
		}
	}
	warmed := false
	cost := q.cost + 1
	stableSort(order, func(l, h projection) int {
		// Run the first comparison normally to preserve frame allocation and
		// depth. If a limit is near, let the dispatcher report the precise PC.
		if !warmed || r.steps < cost {
			warmed = true
			return compare(src[l.index], src[h.index])
		}
		r.comparisonStep(cost)
		if q.reverse {
			return cmp(h.value, l.value)
		}
		return cmp(l.value, h.value)
	})
	return order
}

// All projected comparators check remaining steps before entering this
// path. Honor exactly the same polling boundaries as run.step.
func (r *run) comparisonStep(cost int64) {
	old := r.steps
	r.steps -= cost
	if old>>8 != r.steps>>8 {
		r.poll()
	}
}
