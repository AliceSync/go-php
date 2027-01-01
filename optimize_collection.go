package php

// Only verified, constant-cost PHP functions are eligible. A call near
// the next checkpoint, a cold frame, or a non-integer uses the ordinary
// callback path. No batch can invoke user code or mutate an input.
func (t *collectionTarget) affine() bool {
	fn := t.scalar
	return fn != nil && fn.leaf != nil && !fn.leaf.self
}
func (t *collectionTarget) addition() bool {
	fn := t.scalar
	if fn == nil || fn.formula == nil || len(fn.params) != 2 {
		return false
	}
	q := fn.formula
	e := identityExpr()
	e.bias = operand{slot: 1 - q.input}
	return q.op == 0 && q.expr == e
}

func (t *collectionTarget) batchCount(r *run, n int) int {
	if n < 4 || !r.warmFrame(t.scalar) {
		return 0
	}
	// One collection step, one invocation step, then the function body.
	per := int64(len(t.scalar.code) + 2)
	room := (r.steps & 255) - 1
	return int(min(int64(n), room/per, r.memory/int64(32*len(t.scalar.params))))
}

func (t *collectionTarget) commit(r *run, count int) {
	if count != 0 {
		r.steps -= int64(count * (len(t.scalar.code) + 2))
		r.memory -= int64(count * 32 * len(t.scalar.params))
		r.peak = max(r.peak, r.depth+1)
	}
}

func (t *collectionTarget) mapIntegers(r *run, dst *array, offset int, rows []Pair) int {
	n := t.batchCount(r, len(rows))
	if n == 0 {
		return 0
	}
	transform := t.scalar.leaf.constant
	part := dst.items[offset : offset+n]
	i := 0
	// Two signed 32-bit factors and a signed 32-bit bias fit in an int64 multiply-add.
	// Keep division and the general overflow tests outside this loop.
	if transform.small && transform.mod == 0 {
		for ; i < n; i++ {
			x := &rows[i].Value
			if x.kind != KindInt || int64(int32(x.n)) != x.n {
				break
			}
			part[i].setInts(int64(offset+i), x.n*transform.scale+transform.bias)
		}
	}
	for ; i < n; i++ {
		x := &rows[i].Value
		if x.kind == kindRef && t.valuesOnly {
			x = x.refTarget()
		}
		if x.kind != KindInt || !transform.safeAt(x.n) {
			break
		}
		part[i].setInts(int64(offset+i), transform.eval(x.n))
	}
	t.commit(r, i)
	return i
}

// Do not batch a reference that could need an alias scan or a writeback.
// In particular, the last iteration of foreach may still own a cell.
func (t *collectionTarget) filterBatch(r *run, dst *array, rows []Pair, private bool) int {
	n := t.batchCount(r, len(rows))
	q := t.scalar.collectionTest
	var arithmetic transform
	if q == nil {
		arithmetic = t.scalar.leaf.constant
	}
	mask := arithmetic.mod - 1
	bitTest := arithmetic.mod > 0 && arithmetic.mod&mask == 0
	i := 0
	for ; i < n; i++ {
		x := &rows[i].Value
		if x.kind == kindRef {
			if !t.valuesOnly || x.n == 0 {
				break
			}
			c := x.data.(*bindingCell)
			if c.bindings != 0 || c.escaped {
				break
			}
			x = &c.value
		}
		var take bool
		if q != nil {
			// The fallback invalidates the alias cache on non-integer
			// scalars, even when a strict comparison is possible.
			if !q.column && x.kind != KindInt {
				break
			}
			var ok bool
			if take, ok = q.eval(*x, &t.hint); !ok {
				break
			}
			if q.column {
				x.share()
			}
		} else {
			if x.kind != KindInt || !arithmetic.safeAt(x.n) {
				break
			}
			// Only divisibility matters for a filter, even for negative
			// dividends. Compute a power-of-two remainder test directly.
			if bitTest {
				take = (x.n*arithmetic.scale+arithmetic.bias)&mask != 0
			} else {
				take = arithmetic.eval(x.n) != 0
			}
		}
		if take {
			if private {
				// The caller reserves one slot per input. This private
				// result is consumed as a packed list, with no live cursor.
				j := len(dst.items)
				dst.items = dst.items[:j+1]
				dst.items[j].Key = Int(int64(j))
				dst.items[j].Value = *x
			} else {
				k := rows[i].Key
				dst.insert(mustKey(k), k, *x)
			}
		}
	}
	if private && len(dst.items) > 0 {
		dst.next, dst.hasInt = int64(len(dst.items)), true
	}
	t.commit(r, i)
	return i
}

func (t *collectionTarget) reduceIntegers(r *run, acc *Value, rows []Pair) int {
	n := t.batchCount(r, len(rows))
	total, i := integerPrefix(rows[:n], acc.n)
	acc.n = total
	t.commit(r, i)
	return i
}
