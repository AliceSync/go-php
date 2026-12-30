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
	transform := t.scalar.leaf.constant
	i := 0
	for ; i < n; i++ {
		x := &rows[i].Value
		if x.kind != KindInt || !transform.safeAt(x.n) {
			break
		}
		dst.items[offset+i].setInts(int64(offset+i), transform.eval(x.n))
	}
	t.commit(r, i)
	return i
}

func (t *collectionTarget) filterIntegers(r *run, dst *array, rows []Pair, private bool) int {
	n := t.batchCount(r, len(rows))
	transform := t.scalar.leaf.constant
	i := 0
	for ; i < n; i++ {
		x := &rows[i].Value
		if x.kind != KindInt || !transform.safeAt(x.n) {
			break
		}
		if transform.eval(x.n) != 0 {
			if private {
				dst.append(*x)
			} else {
				k := rows[i].Key
				dst.insert(mustKey(k), k, *x)
			}
		}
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
