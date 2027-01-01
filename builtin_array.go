package php

import (
	"math"
	"strings"
)

func init() {
	for _, name := range strings.Fields("array_key_first array_key_last array_slice array_reverse array_merge array_replace array_column array_chunk array_combine array_flip array_sum array_diff array_intersect array_unique") {
		builtins[name] = arrayBuiltin
	}
}

func arrayArg(a arguments, i int) *array {
	if a.values[i].kind != KindArray {
		fail("TypeError", "argument %d must be array", i+1)
	}
	return a.values[i].arr()
}

// Copy a container member without losing a PHP reference or sharing
// mutable children across subsequent by-value writes.
func (c *arrayCopy) putMember(dst *array, v Value) Value {
	if v.kind != kindRef {
		return v.share()
	}
	v = c.reference(v)
	if v.kind == kindRef {
		dst.id = c.r.vm.id
	}
	return v
}

func arrayBuiltin(r *run, name string, a arguments) Value {
	switch name {
	case "array_merge":
		return r.mergeArrays(a)
	case "array_replace":
		return r.replaceArrays(a)
	case "array_diff", "array_intersect":
		return r.arraySet(a, name == "array_intersect")
	case "array_slice":
		arity(name, a, 2, 4)
	case "array_column", "array_chunk":
		arity(name, a, 2, 3)
	case "array_reverse", "array_unique":
		arity(name, a, 1, 2)
	case "array_combine":
		arity(name, a, 2, 2)
	default:
		arity(name, a, 1, 1)
	}
	src := arrayArg(a, 0)
	copies := arrayCopy{r: r, inputs: a.values}
	rows := src.items
	n := len(rows)
	switch name {
	case "array_key_first", "array_key_last":
		if n == 0 {
			return Null()
		}
		if name == "array_key_first" {
			return rows[0].Key
		}
		return rows[n-1].Key
	case "array_slice":
		offset := r.intArg(a, 1, 0)
		length := int64(n)
		if len(a.values) > 2 && !a.values[2].IsNull() {
			length = r.intArg(a, 2, 0)
		}
		lo, hi := substringRange(n, offset, length)
		keep := len(a.values) > 3 && r.boolArg(a, 3)
		if src.packed() && (!keep || lo == 0) && !r.vm.noFast {
			return copies.listRange(rows[lo:hi], false, a.privateResult)
		}
		return copies.arrayRange(rows[lo:hi], keep, false)
	case "array_reverse":
		keep := len(a.values) > 1 && r.boolArg(a, 1)
		if !keep && n == 0 && src.initializedPacked() {
			r.entries(0)
			return Value{kind: KindArray, data: &array{origin: emptyPacked}}
		}
		if !keep && src.packed() && !r.vm.noFast {
			return copies.listRange(rows, true, a.privateResult)
		}
		return copies.arrayRange(rows, keep, true)
	case "array_column":
		return r.column(rows, a)
	case "array_chunk":
		length := r.intArg(a, 1, 0)
		keep := len(a.values) > 2 && r.boolArg(a, 2)
		if length <= 0 {
			fail("ValueError", "array_chunk(): length must be greater than zero")
		}
		size := int(min(length, int64(max(1, n))))
		chunks := n/size + asInt(n%size != 0)
		r.entries(chunks)
		out := makeList(chunks)
		for i := 0; i < chunks; i++ {
			r.step(1)
			part := rows[i*size : min(n, (i+1)*size)]
			var chunk Value
			if keep {
				chunk = copies.arrayRange(part, true, false)
			} else {
				chunk = copies.listRange(part, false, false)
			}
			out.arr().items[i] = Pair{Int(int64(i)), chunk}
		}
		return out
	case "array_sum":
		return r.arraySum(rows)
	case "array_unique":
		flag := r.intArg(a, 1, 2)
		if n < 2 {
			return a.values[0].share()
		}
		out := copies.unique(rows, flag)
		if flag != 2 {
			// These modes remove duplicates from a key-preserving copy.
			out.arr().keepKeyHistory(src)
		}
		return out
	}
	var values []Pair
	if name == "array_combine" {
		values = arrayArg(a, 1).items
		if len(values) != n {
			fail("ValueError", "array_combine(): keys and values must have the same number of elements")
		}
	}
	r.entries(n)
	out := makeArray(n)
	dst := out.arr()
	for i, p := range rows {
		r.step(1)
		k := p.Value.read()
		v := p.Key
		if name == "array_combine" {
			if k.kind != KindInt && k.kind != KindString {
				if k.kind == KindObject {
					copies.invalidate()
				}
				k = String(r.text(k))
			}
			v = copies.putMember(dst, values[i].Value)
		} else if k.kind != KindInt && k.kind != KindString {
			r.diagnose(DiagnosticInvalidArrayValue)
			continue
		}
		r.stringWork(k)
		dst.putKey(mustKey(k), k, v)
	}
	return out
}

// A packed result has known final offsets. No intermediate hash lookups,
// capacity checks or key normalization are necessary.
func (copies *arrayCopy) listRange(rows []Pair, reverse, private bool) Value {
	r := copies.r
	n := len(rows)
	r.entries(n)
	r.step(int64(n))
	out := r.builtinArray(n, private)
	dst := out.arr()
	dst.items = dst.items[:n]
	dst.next, dst.hasInt = int64(n), n > 0
	// Only an unchanged packed prefix can be copied with the original
	// keys. Longer ranges retain the ordinary interrupt checkpoints.
	if !reverse && n >= 8 && n < 1024 && rows[0].Key == Int(0) {
		if src := copies.inputs[0].arr(); src.packed() && !src.mayHaveRefs() {
			copyPlainRows(dst.items, rows, src.origin)
			return out
		}
	}
	for i := range rows {
		if i&1023 == 1023 {
			r.poll()
		}
		j := i
		if reverse {
			j = n - 1 - i
		}
		dst.items[i] = Pair{Int(int64(i)), copies.putMember(dst, rows[j].Value)}
	}
	return out
}

// Integer keys are renumbered independently of intervening string keys.
func (copies *arrayCopy) arrayRange(rows []Pair, keep, reverse bool) Value {
	r := copies.r
	n := len(rows)
	r.entries(n)
	r.step(int64(n))
	out := makeArray(n)
	dst := out.arr()
	for i := 0; i < n; i++ {
		if i&1023 == 1023 {
			r.poll()
		}
		j := i
		if reverse {
			j = n - i - 1
		}
		p := &rows[j]
		v := copies.putMember(dst, p.Value)
		if !keep && p.Key.kind == KindInt {
			dst.append(v)
		} else {
			dst.insert(mustKey(p.Key), p.Key, v)
		}
	}
	return out
}

func (r *run) mergeKeepsKeys(a *array) bool {
	if a.packedStorage() || !a.hasInt {
		return true
	}
	// A mixed table with only string keys can retain a historical
	// integer append cursor even after all its integer keys were removed.
	for _, p := range a.items {
		r.step(1)
		if p.Key.kind == KindInt {
			return false
		}
	}
	return true
}

func (r *run) mergeArrays(a arguments) Value {
	copies := arrayCopy{r: r, inputs: a.values}
	size := 0
	for i := range a.values {
		src := arrayArg(a, i)
		if size <= r.vm.limits.MaxArray && len(src.items) <= r.vm.limits.MaxArray-size {
			size += len(src.items)
		} else {
			size = -1
			break
		}
	}
	// Repeated string keys may still fit. For large merges account as we insert.
	fixed := size >= 0
	if !fixed {
		size = 0
		for i := range a.values {
			arrayArg(a, i)
		}
	}
	r.entries(size)
	// Only the two-argument form with an empty operand can reuse
	// the other table. Keep its append cursor and defer separation.
	if len(a.values) == 2 && (a.values[0].Len() == 0 || a.values[1].Len() == 0) {
		v := a.values[0]
		if v.Len() == 0 {
			v = a.values[1]
		}
		if r.mergeKeepsKeys(v.arr()) {
			r.step(int64(size) + 2)
			if !v.arr().packed() {
				for i, p := range v.arr().items {
					if i&1023 == 1023 {
						r.poll()
					}
					r.stringWork(p.Key)
				}
			}
			return v.share()
		}
	}
	out := makeArray(size)
	dst := out.arr()
	// PHP selects the result storage from the first table. Reindexing
	// the visible integer keys does not turn a mixed table into a packed
	// one. A later array_values or merge with [] can observe this.
	if len(a.values) != 0 {
		if first := a.values[0].arr(); first.initializedPacked() {
			if size == 0 {
				dst.origin = emptyPacked
			}
		} else if size != 0 {
			dst.origin = mixedArray
		}
	}
	for _, input := range a.values {
		r.step(1)
		for _, p := range input.arr().items {
			r.step(1)
			v := copies.putMember(dst, p.Value)
			if p.Key.kind == KindInt {
				if !fixed {
					r.newEntry(dst)
				}
				dst.append(v)
			} else {
				r.stringWork(p.Key)
				k := mustKey(p.Key)
				if !fixed {
					r.grow(dst, k)
				}
				dst.putKey(k, p.Key, v)
			}
		}
	}
	return out
}

// array_replace is shallow. The first table supplies the insertion order
// and the next integer key, including the history of deleted tail keys.
// Later tables overwrite the member itself, never the value of an alias.
func (r *run) replaceArrays(a arguments) Value {
	if len(a.values) == 0 {
		fail("ArgumentCountError", "array_replace expects at least one array")
	}
	first := arrayArg(a, 0)
	unchanged := true
	for i := 1; i < len(a.values); i++ {
		r.step(1)
		if len(arrayArg(a, i).items) != 0 {
			unchanged = false
		}
	}
	r.step(1 + int64(len(first.items)))
	r.entries(len(first.items))
	if unchanged && !first.mayHaveRefs() && len(first.items) != 0 {
		return a.values[0].share()
	}
	if !first.packed() {
		for i := range first.items {
			if i&255 == 255 {
				r.poll()
			}
			r.stringWork(first.items[i].Key)
		}
	}
	copies := arrayCopy{r: r, src: first, inputs: a.values}
	dst := first.duplicate(&copies)
	for _, v := range a.values[1:] {
		src := v.arr()
		if n := len(src.items); !r.vm.noFast && n >= 8 && n <= len(dst.items) &&
			src.packed() && dst.packed() && !src.mayHaveRefs() {
			r.replacePrefix(dst.items[:n], src)
			continue
		}
		for _, item := range src.items {
			r.step(1)
			r.stringWork(item.Key)
			k := mustKey(item.Key)
			if i, ok := dst.find(k); ok {
				dst.items[i].Value = copies.putMember(dst, item.Value)
				continue
			}
			r.newEntry(dst)
			dst.insertKey(k, item.Key, copies.putMember(dst, item.Value))
		}
	}
	return Value{kind: KindArray, data: dst}
}

// Both tables have consecutive keys. Overwriting a member replaces its
// cell, even if that cell was a reference. Only the incoming rows must be
// reference-free. Charge the first row of each block normally, then copy
// only up to the next native poll or the end of the remaining step budget.
func (r *run) replacePrefix(dst []Pair, src *array) {
	for i := 0; i < len(dst); {
		r.step(1)
		n := min(len(dst)-i, 1+int(r.steps&255))
		r.steps -= int64(n - 1)
		copyPlainRows(dst[i:i+n], src.items[i:i+n], src.origin)
		i += n
	}
}

func (r *run) columnKey(a arguments, i int) Value {
	if i >= len(a.values) {
		return Null()
	}
	v := a.values[i]
	if v.kind == KindString || v.kind == KindInt || v.IsNull() {
		return v
	}
	return r.coerce(v, "string|int", a.strict(), a.caller)
}

func (r *run) columnRead(row, field Value, f *frame) (Value, bool) {
	r.stringWork(field)
	switch row.kind {
	case KindArray:
		return row.arr().lookup(mustKey(field))
	case KindObject:
		o := row.obj()
		name := field.String()
		if len(name) != 0 && name[0] == 0 {
			return Null(), false
		}
		if missing(o, name, f) {
			if !r.hasHook(o, "__isset", name) || !r.hook(o, "__isset", name, f).Bool() {
				return Null(), false
			}
			if r.hasHook(o, "__get", name) {
				return r.hook(o, "__get", name, f), true
			}
		}
		if p := propertyField(o, name, f); p != nil {
			if !visible(p, f) || p.static {
				return Null(), false
			}
			name = p.storage
		}
		if x := o.slot(name); x != nil && x.kind != kindUndefined {
			return x.read(), true
		}
	}
	return Null(), false
}

func (r *run) column(rows []Pair, a arguments) Value {
	col, idx := r.columnKey(a, 1), r.columnKey(a, 2)
	r.entries(len(rows))
	out := r.builtinArray(len(rows), a.privateResult)
	dst := out.arr()
	// Resolve the two fixed selectors once. A row must confirm each
	// candidate position, even when neighbouring rows have equal sizes.
	fast := !r.vm.noFast && len(rows) >= 4 && col.Len() < 1024 && idx.Len() < 1024
	var ck, ik key
	var ci, ii int
	if fast {
		ck = mustKey(col)
		if !idx.IsNull() {
			ik = mustKey(idx)
		}
		if len(rows) >= 8 && ck.text && ck.i != 0 && (idx.IsNull() || ik.text && ik.i != 0) && dst.extra == nil {
			rows = rows[r.denseColumn(dst, rows, ck, ik):]
		}
	}
	for i := range rows {
		r.step(1)
		row := rows[i].Value.read()
		v := row
		if fast && row.kind == KindArray {
			src := row.arr()
			if !col.IsNull() {
				x := ck.hinted(src, &ci)
				if x == nil {
					continue
				}
				v = x.read()
			}
			v = v.share()
			if !idx.IsNull() {
				if x := ik.hinted(src, &ii); x != nil {
					k := x.read()
					// A dense integer index may overwrite, but never move, an earlier row.
					if k.kind == KindInt && dst.packed() && uint64(k.n) <= uint64(len(dst.items)) {
						if k.n < int64(len(dst.items)) {
							dst.items[k.n].Value = v
						} else {
							dst.append(v)
						}
					} else {
						r.stringWork(k)
						dst.putKey(mustKey(k), k, v)
					}
					continue
				}
			}
			dst.append(v)
			continue
		}
		if !col.IsNull() {
			var ok bool
			v, ok = r.columnRead(row, col, a.caller)
			if !ok {
				continue
			}
		}
		v = v.share()
		if !idx.IsNull() {
			if k, ok := r.columnRead(row, idx, a.caller); ok {
				r.stringWork(k)
				dst.putKey(mustKey(k), k, v)
				continue
			}
		}
		dst.append(v)
	}
	return out
}

// Common records have the same short field names at the same offsets.
// Validate both complete byte tags on every row. Stop before the first
// missing, reordered, referenced or non-dense element. No lookups in
// this prefix can invoke user code or make an array shared.
func (r *run) denseColumn(dst *array, rows []Pair, col, idx key) int {
	first := &rows[0].Value
	if first.kind != KindArray {
		return 0
	}
	ci, ok := first.arr().find(col)
	if !ok {
		return 0
	}
	ii := 0
	if idx.text {
		ii, ok = first.arr().find(idx)
		if !ok {
			return 0
		}
	}
	buf := dst.items[:len(rows)]
	n, done := 0, 0
	for done < len(rows) {
		end := min(len(rows), done+int(r.steps&255)+1)
		begin := done
		for done < end {
			row := &rows[done].Value
			if row.kind != KindArray {
				break
			}
			fields := row.arr().items
			if ci >= len(fields) || fields[ci].Key.kind != KindString || fields[ci].Key.n != col.i || fields[ci].Value.kind >= KindArray {
				break
			}
			k := n
			if idx.text {
				if ii >= len(fields) || fields[ii].Key.kind != KindString || fields[ii].Key.n != idx.i {
					break
				}
				index := &fields[ii].Value
				if index.kind != KindInt || uint64(index.n) > uint64(n) {
					break
				}
				k = int(index.n)
			}
			if k == n {
				buf[n].Key = Int(int64(n))
				n++
			}
			buf[k].Value = fields[ci].Value
			done++
		}
		r.step(int64(done - begin))
		if done != end {
			break
		}
	}
	dst.items, dst.next, dst.hasInt = buf[:n], int64(n), n > 0
	return done
}

func (r *run) arraySum(rows []Pair) Value {
	total := Int(0)
	if !r.vm.noFast && len(rows) >= 8 {
		if len(rows) < 1024 && r.steps >= int64(len(rows)) {
			if sum, ok := sumInt32(rows); ok {
				r.sumSteps(len(rows))
				return Int(sum)
			}
		}
		// Commit only a run of integers with every intermediate sum
		// representable. The first overflow and all conversions use PHP's
		// normal path. Never skip a budget or cancellation checkpoint.
		var sum int64
		for len(rows) > 0 {
			n := min(len(rows), int(r.steps&255)+1)
			var i int
			sum, i = integerPrefix(rows[:n], sum)
			r.step(int64(i))
			rows = rows[i:]
			if i != n {
				break
			}
		}
		total = Int(sum)
	}
	for _, p := range rows {
		r.step(1)
		v := p.Value.read()
		switch v.kind {
		case KindNull, KindBool:
			v = Int(v.n)
		case KindString:
			r.stringWork(v)
			x, ok := numeric(v.str(), false)
			if !ok {
				x, ok = numeric(v.str(), true)
				if !ok {
					r.diagnose(DiagnosticInvalidArrayValue)
					continue
				}
				r.diagnose(DiagnosticNonNumeric)
			}
			v = x
		case KindInt, KindFloat:
		default:
			r.diagnose(DiagnosticInvalidArrayValue)
			continue
		}
		if total.kind == KindInt && v.kind == KindInt {
			total = addInt(total.n, v.n)
		} else {
			total = Float(total.Float() + v.Float())
		}
	}
	return total
}

// PHP compares a single candidate directly, left to right. It returns
// the original table on a miss, including its references and next key.
// In particular, a match must suppress all later __toString calls.
func (r *run) diffOne(inputs []Value) Value {
	r.step(1)
	needle := r.text(inputs[0].arr().items[0].Value.read())
	r.byteWork(len(needle))
	for _, input := range inputs[1:] {
		r.step(1)
		for _, p := range input.arr().items {
			r.step(1)
			s := r.text(p.Value.read())
			r.byteWork(len(s))
			if s == needle {
				r.entries(0)
				return makeArray(0)
			}
		}
	}
	return inputs[0].share()
}

func (r *run) arraySet(a arguments, intersect bool) Value {
	copies := arrayCopy{r: r, inputs: a.values}
	if len(a.values) == 0 {
		fail("ArgumentCountError", "expected at least one array")
	}
	for i := range a.values {
		arrayArg(a, i)
	}
	if !intersect && a.values[0].Len() == 0 {
		// PHP validates the arguments, then returns a fresh empty table
		// without converting any of the other arrays' values to strings.
		r.entries(0)
		return makeArray(0)
	}
	if !intersect && a.values[0].Len() == 1 {
		return r.diffOne(a.values)
	}
	if len(a.values) == 1 && intersect {
		v := a.values[0]
		r.entries(v.Len())
		r.step(int64(v.Len()))
		return Value{kind: KindArray, data: v.arr().clone(r)}
	}
	if !r.vm.noFast && integerInputs(a.values) {
		return r.integerSet(a.values, intersect)
	}
	// Record the last consecutive array containing a string. Duplicates in
	// one array never count for a subsequent array.
	seen := make(map[string]int)
	for i, v := range a.values[1:] {
		r.step(1)
		for _, p := range v.arr().items {
			r.step(1)
			s := r.text(p.Value.read())
			r.byteWork(len(s))
			if !intersect || seen[s] == i {
				if _, has := seen[s]; !has {
					r.alloc(64)
				}
				seen[s] = i + 1
			}
		}
	}
	if !intersect && len(seen) == 0 {
		return a.values[0].share()
	}
	rows := a.values[0].arr().items
	r.entries(len(rows))
	out := makeArray(len(rows))
	for _, p := range rows {
		r.step(1)
		v := p.Value.read()
		if v.kind == KindObject {
			copies.invalidate()
		}
		s := r.text(v)
		r.byteWork(len(s))
		found := seen[s]
		if intersect && found == len(a.values)-1 || !intersect && found == 0 {
			out.arr().insert(mustKey(p.Key), p.Key, copies.putMember(out.arr(), p.Value))
		}
	}
	if intersect {
		out.arr().keepKeyHistory(a.values[0].arr())
	}
	return out
}

func (copies *arrayCopy) unique(rows []Pair, flag int64) Value {
	r := copies.r
	n := len(rows)
	r.entries(n)
	out := makeArray(n)
	dst := out.arr()
	mode, fold := flag&^8, flag&8 != 0
	if mode == 2 || mode == 5 {
		r.alloc(48 * n)
		if !r.vm.noFast && !fold && integerInputs(copies.inputs[:1]) {
			seen := intMembership{base: uint64(rows[0].Value.n) &^ 255}
			for i := range rows {
				r.step(1)
				p := &rows[i]
				if seen.get(p.Value.n) == 0 {
					seen.put(p.Value.n, 1)
					dst.insert(mustKey(p.Key), p.Key, p.Value)
				}
			}
			return out
		}
		seen := make(map[string]struct{}, n)
		for _, p := range rows {
			r.step(1)
			v := p.Value.read()
			if v.kind == KindObject {
				copies.invalidate()
			}
			s := r.text(v)
			r.byteWork(len(s))
			if mode == 5 {
				s, _, _ = strings.Cut(s, "\x00")
			} else if fold {
				s = r.asciiCase(Null(), s, false).str()
			}
			if _, ok := seen[s]; ok {
				continue
			}
			seen[s] = struct{}{}
			dst.insert(mustKey(p.Key), p.Key, copies.putMember(dst, p.Value))
		}
		return out
	}
	if mode != 0 && mode != 1 && mode != 6 {
		mode = 0
	}
	if mode == 1 {
		r.alloc(32 * n)
		seen := make(map[float64]struct{}, n)
		for _, p := range rows {
			r.step(1)
			r.stringWork(p.Value.read())
			x := p.Value.read().Float()
			if _, ok := seen[x]; ok {
				continue
			}
			if !math.IsNaN(x) {
				seen[x] = struct{}{}
			}
			dst.insert(mustKey(p.Key), p.Key, copies.putMember(dst, p.Value))
		}
		return out
	}
	r.alloc(n * 9)
	indices := make([]int, n)
	duplicate := make([]bool, n)
	for i := range indices {
		indices[i] = i
	}
	compare := func(x, y int) int {
		r.step(1)
		return r.sortCompare(rows[x].Value.read(), rows[y].Value.read(), mode, fold)
	}
	// Loose equality need not be transitive. PHP compares the next
	// candidate to the last *retained* item, keeping the earlier original
	// position even when the temporary sort has permuted equal entries.
	sortOrdinals(indices, func(i, j int) bool { return compare(i, j) > 0 })
	if n > 1 {
		kept := indices[0]
		for _, i := range indices[1:] {
			if compare(kept, i) != 0 {
				kept = i
				continue
			}
			if i < kept {
				i, kept = kept, i
			}
			duplicate[i] = true
		}
	}
	for i, p := range rows {
		r.step(1)
		if !duplicate[i] {
			dst.insert(mustKey(p.Key), p.Key, copies.putMember(dst, p.Value))
		}
	}
	return out
}
