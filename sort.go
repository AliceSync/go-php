package php

import (
	"math/bits"
	"slices"
	"strings"
)

// A hint for immediate sort($a), rsort($a) or usort($a, <closure>)
// after $a = $source. This never skips the assignment or call.
func followedBySort(slot int, code []instruction) bool {
	if len(code) > 0 && code[0].op == opSort {
		return code[0].b == slot
	}
	if len(code) < 3 || code[0].op != opLoad || code[0].b != slot || code[1].op != opClosure || code[2].op != opCall {
		return false
	}
	c := code[2].aux.(*callSite)
	return c.op == "call" && c.name == "usort" && len(c.args) == 2 &&
		c.args[0].src == code[0].a && c.args[1].src == code[1].a
}

func sortArray(r *run, name string, a arguments) Value {
	user := name[0] == 'u'
	natural := name == "natsort" || name == "natcasesort"
	switch {
	case user:
		arity(name, a, 2, 2)
	case natural:
		arity(name, a, 1, 1)
	default:
		arity(name, a, 1, 2)
	}
	target := r.outputRef(a, 0)
	v := a.values[0]
	if v.kind != KindArray {
		fail("TypeError", "%s expects an array", name)
	}
	keys := name == "ksort" || name == "krsort" || name == "uksort"
	reset := name == "sort" || name == "rsort" || name == "usort"
	reverse := name == "rsort" || name == "arsort" || name == "krsort"
	mode := int64(0)
	var callback Value
	switch {
	case user:
		callback = a.values[1]
		if !r.callable(callback) {
			fail("TypeError", "invalid comparator")
		}
	case natural:
		mode = 6
		if name == "natcasesort" {
			mode |= 8
		}
	case len(a.values) > 1:
		mode = r.intArg(a, 1, 0)
	}
	fold := mode&8 != 0
	mode &^= 8
	if mode != 0 && mode != 1 && mode != 2 && mode != 5 && mode != 6 {
		// The single-array sort family falls back to SORT_REGULAR.
		mode = 0
	}
	r.entries(v.Len())
	if v.Len() == 0 {
		if !user {
			op := keepStorage
			if !keys {
				op = sortValues
			}
			a.writeResult(target, r.separateEmpty(v.arr(), op))
		}
		return Bool(true)
	}
	if reset && !user && mode == 0 && v.Len() >= 32 && plainIntegers(v.arr()) {
		out := r.sortIntegers(v.arr(), reverse, false)
		v.arr().continueTraversal(r, out.arr())
		a.writeResult(target, out)
		return Bool(true)
	}
	var pair []Value
	var plan *comparator
	if user && !r.vm.noFast && callback.kind == KindClosure {
		cl := callback.data.(*closure)
		if cl.target.IsNull() && cl.fn != nil {
			plan = cl.fn.order
		}
	}
	warmed := false
	if user {
		pair = make([]Value, 2)
	}
	less := func(x, y Pair) int {
		r.step(1)
		l, h := x.Value.read(), y.Value.read()
		if keys {
			l, h = x.Key, y.Key
		}
		if reverse {
			l, h = h, l
		}
		if user {
			if warmed {
				if c, ok := plan.compare(r, l, h); ok {
					return c
				}
			}
			pair[0], pair[1] = l.share(), h.share()
			args := arguments{values: pair, callback: true}
			result := r.callValue(callback, args, a.caller)
			// The first call sets peak depth and grows ordinary scratch.
			warmed = plan != nil
			// PHP still accepts legacy bool comparators, with a reverse
			// call on false to distinguish equality from less-than.
			if result.kind == KindBool && !result.Bool() {
				pair[0], pair[1] = h.share(), l.share()
				return -cmp(r.callValue(callback, args, a.caller).Int(), int64(0))
			}
			return cmp(result.Int(), int64(0))
		}
		return r.sortCompare(l, h, mode, fold)
	}
	// A proved projection sorts only compact keys and indices. Until the
	// comparisons succeed the result does not exist. Non-projected sorts
	// still take a snapshot before invoking an arbitrary callback.
	if plan != nil && !keys {
		if arr := plan.sorted(r, v.arr(), reset, a.caller != nil && a.caller.main && r.depth == 1, less); arr != nil {
			v.arr().continueTraversal(r, arr)
			a.writeResult(target, Value{kind: KindArray, data: arr})
			return Bool(true)
		}
	}
	copies := arrayCopy{r: r, src: v.arr()}
	if !user {
		copies.mode = checkOwners
	}
	arr := v.arr().copyItems(&copies)
	if mode == 0 && !user && needsOrdinalSort(arr.items, keys) {
		r.alloc(8 * len(arr.items))
		order := make([]int, len(arr.items))
		for i := range order {
			order[i] = i
		}
		sortOrdinals(order, func(i, j int) bool {
			c := less(arr.items[i], arr.items[j])
			return c > 0 || c == 0 && i > j
		})
		for i, j := range order {
			arr.items[i] = v.arr().items[j]
			arr.items[i].Value = copies.member(arr.items[i].Value)
		}
	} else {
		stableSort(arr.items, less)
	}
	if reset {
		for i := range arr.items {
			arr.items[i].Key = Int(int64(i))
		}
		arr.extra = nil
		arr.origin = ordinaryArray
		arr.small = false
		arr.next = int64(len(arr.items))
		arr.hasInt = len(arr.items) > 0
	} else {
		arr.reindex()
		if user || !keys || len(arr.items) > 1 {
			arr.origin = mixedArray
		}
	}
	v.arr().continueTraversal(r, arr)
	a.writeResult(target, Value{kind: KindArray, data: arr})
	return Bool(true)
}
func upperASCII(c byte) byte {
	if c >= 'a' && c <= 'z' {
		return c - 32
	}
	return c
}
func caseCompare(x, y string) int {
	for i := 0; i < min(len(x), len(y)); i++ {
		a, b := x[i], y[i]
		if a >= 'A' && a <= 'Z' {
			a += 32
		}
		if b >= 'A' && b <= 'Z' {
			b += 32
		}
		if a != b {
			return int(a) - int(b)
		}
	}
	return len(x) - len(y)
}
func naturalCompare(x, y string, fold bool) int {
	i, j := 0, 0
	// Ignore padding only at the very beginning of a numeric label.
	for i+1 < len(x) && x[i] == '0' && digit(x[i+1]) {
		i++
	}
	for j+1 < len(y) && y[j] == '0' && digit(y[j+1]) {
		j++
	}
	for {
		if i == len(x) || j == len(y) {
			return cmp(len(x)-i, len(y)-j)
		}
		for i < len(x) && space(x[i]) {
			i++
		}
		for j < len(y) && space(y[j]) {
			j++
		}
		if i == len(x) || j == len(y) {
			return cmp(len(x)-i, len(y)-j)
		}
		a, b := x[i], y[j]
		if digit(a) && digit(b) {
			left, right := i, j
			for i < len(x) && digit(x[i]) {
				i++
			}
			for j < len(y) && digit(y[j]) {
				j++
			}
			if a != '0' && b != '0' && i-left != j-right {
				return cmp(i-left, j-right)
			}
			if c := strings.Compare(x[left:i], y[right:j]); c != 0 {
				return c
			}
			if i == len(x) || j == len(y) {
				return cmp(len(x)-i, len(y)-j)
			}
			// Immediately following delimiters distinguish otherwise equal runs.
			a, b = x[i], y[j]
		}
		if fold {
			a = upperASCII(a)
			b = upperASCII(b)
		}
		if a != b {
			return int(a) - int(b)
		}
		i++
		j++
	}
}

// stableSort detects already ordered runs and strictly descending inputs.
// Equal items must never be reversed. Use the standard stable sort otherwise.
func stableSort[T any](items []T, compare func(T, T) int) {
	if len(items) < 2 {
		return
	}
	if len(items) > 16 {
		descending := compare(items[0], items[1]) > 0
		i := 2
		for ; i < len(items); i++ {
			if (compare(items[i-1], items[i]) > 0) != descending {
				break
			}
		}
		if i == len(items) {
			if descending {
				slices.Reverse(items)
			}
			return
		}
	}
	slices.SortStableFunc(items, compare)
}

// PHP's coercive comparison can be non-transitive (e.g. a mixture of
// booleans, numbers and text). In that case even stable library sorts may
// disagree. Compare original ordinals in PHP 8's partition and insertion
// order. No element is mutated until the entire permutation is available.
func needsOrdinalSort(data []Pair, keys bool) bool {
	if len(data) < 2 {
		return false
	}
	t := data[0].Value.read().kind
	if keys {
		t = data[0].Key.kind
	}
	if t != KindInt && t != KindFloat {
		return true
	}
	for _, p := range data[1:] {
		k := p.Value.read().kind
		if keys {
			k = p.Key.kind
		}
		if k != t {
			return true
		}
	}
	return false
}
func sortOrdinals(idx []int, after func(int, int) bool) {
	// Process a stack of subranges so an inconsistent input relation cannot
	// cause unbounded Go recursion.
	pending := [][]int{idx}
	for len(pending) > 0 {
		last := len(pending) - 1
		part := pending[last]
		pending = pending[:last]
		n := len(part)
		if n <= 16 {
			insertOrdinals(part, after)
			continue
		}
		mid := n / 2
		picks := []int{0, mid, n - 1}
		if n >= 1024 {
			picks = []int{0, mid / 2, mid, mid + mid/2, n - 1}
		}
		var sample [5]int
		for i, k := range picks {
			sample[i] = part[k]
		}
		insertOrdinals(sample[:len(picks)], after)
		for i, k := range picks {
			part[k] = sample[i]
		}
		pivot := part[mid]
		part[mid] = part[1]
		lo, hi := 2, n-2
		for lo <= hi {
			if after(pivot, part[lo]) {
				lo++
				continue
			}
			for hi > lo && after(part[hi], pivot) {
				hi--
			}
			if hi == lo {
				break
			}
			part[lo], part[hi] = part[hi], part[lo]
			hi--
			lo++
		}
		part[1], part[lo-1] = part[lo-1], pivot
		x, y := part[:lo-1], part[lo:]
		if len(x) < len(y) {
			x, y = y, x
		}
		pending = append(pending, x, y)
	}
}

func insertOrdinals(order []int, after func(int, int) bool) {
	start := 1
	// For a small sample choose the middle by comparing the outer
	// candidates with the original middle before additional insertions.
	if len(order) >= 3 && len(order) <= 5 && after(order[0], order[1]) && !after(order[2], order[1]) {
		order[0], order[2] = order[2], order[0]
		start = 3
	}
	for i := start; i < len(order); i++ {
		current := order[i]
		if !after(order[i-1], current) {
			continue
		}
		pos := i - 1
		if i >= 6 {
			// Probe pairs of predecessors and refine within the final pair.
			for pos >= 2 && after(order[pos-2], current) {
				pos -= 2
			}
		}
		if i >= 6 && pos == 1 {
			if !after(current, order[0]) {
				pos = 0
			}
		} else {
			for pos > 0 && after(order[pos-1], current) {
				pos--
			}
		}
		copy(order[pos+1:i+1], order[pos:i])
		order[pos] = current
	}
}

// multiSort builds a permutation using the first differing column, then
// applies that single permutation to each array. Integer keys are renumbered
// while string keys stay attached to their entries.
func multiSort(r *run, name string, args arguments) Value {
	if len(args.values) == 0 {
		fail("ArgumentCountError", "array_multisort requires at least one array")
	}
	type column struct {
		input           *array
		target          *place
		mode            int64
		direction, flag bool
		reverse         bool
	}
	var cols []column
	size := -1
	for i, v := range args.values {
		if v.kind == KindArray {
			if size < 0 {
				size = v.Len()
			} else if size != v.Len() {
				fail("ValueError", "array sizes are inconsistent")
			}
			r.entries(size)
			cols = append(cols, column{input: v.arr(), target: r.outputRef(args, i)})
			continue
		}
		if len(cols) == 0 || v.kind != KindInt {
			fail("TypeError", "expected array or integer sort flag")
		}
		c := &cols[len(cols)-1]
		switch v.n {
		case 3, 4:
			if c.direction {
				fail("TypeError", "duplicate sort direction")
			}
			c.direction = true
			c.reverse = v.n == 3
		case 0, 1, 2, 5, 6, 8, 9, 10, 13, 14:
			if c.flag {
				fail("TypeError", "duplicate sort flag")
			}
			c.flag = true
			c.mode = v.n
		default:
			fail("ValueError", "unsupported sort flag")
		}
	}
	if size == 0 {
		for _, c := range cols {
			args.writeResult(c.target, r.separateEmpty(c.input, keepStorage))
		}
		return Bool(true)
	}
	r.alloc(8 * size)
	order := make([]int, size)
	for i := range order {
		order[i] = i
	}
	sortOrdinals(order, func(i, j int) bool {
		for _, c := range cols {
			r.step(1)
			a, b := c.input.items[i].Value.read(), c.input.items[j].Value.read()
			if c.reverse {
				a, b = b, a
			}
			if delta := r.sortCompare(a, b, c.mode&^8, c.mode&8 != 0); delta != 0 {
				return delta > 0
			}
		}
		return i > j
	})
	for _, c := range cols {
		out := makeArray(size)
		a := out.arr()
		copies := arrayCopy{r: r, src: c.input, mode: checkOwners}
		counter := int64(0)
		for _, i := range order {
			p := c.input.items[i]
			if p.Key.kind == KindInt {
				p.Key = Int(counter)
				counter++
			}
			p.Value = copies.member(p.Value)
			a.appendPair(p.Key, p.Value)
		}
		a.id = c.input.id
		a.reindex()
		a.next = int64(size)
		a.hasInt = true
		c.input.continueTraversal(r, a)
		args.writeResult(c.target, out)
	}
	return Bool(true)
}

func (r *run) sortCompare(l, h Value, mode int64, fold bool) int {
	if mode != 0 {
		r.stringWork(l)
		r.stringWork(h)
	}
	switch mode {
	case 1:
		return cmp(l.Float(), h.Float())
	case 5:
		// strcoll in the C locale stops at the first NUL.
		x, _, _ := strings.Cut(r.text(l), "\x00")
		y, _, _ := strings.Cut(r.text(h), "\x00")
		return strings.Compare(x, y)
	case 2, 6:
		x, y := r.text(l), r.text(h)
		if mode == 6 {
			return naturalCompare(x, y, fold)
		}
		if fold {
			return caseCompare(x, y)
		}
		return strings.Compare(x, y)
	}
	return r.compare(l, h, false, 0)
}

// With integer values, no references, and discarded keys, equal entries
// are indistinguishable. Sorting the int64 payload avoids moving a full
// pair on each swap. Other sorts must retain the original tie order.
func plainIntegers(a *array) bool {
	for i := range a.items {
		if a.items[i].Value.kind != KindInt {
			return false
		}
	}
	return true
}

func (f *frame) sortVariable(site *callSite, v Value) Value {
	r := f.r
	if v.kind == KindArray && v.Len() >= 32 && plainIntegers(v.arr()) {
		src := v.arr()
		reuse := src.id == nil && !src.shared.Load()
		r.entries(v.Len())
		out := r.sortIntegers(src, site.name == "rsort", reuse)
		src.continueTraversal(r, out.arr())
		if !reuse && f.main && r.depth == 1 && !r.vm.noFast {
			out.arr().origin = packedScratch
		}
		*f.slots[site.args[0].ref.base].target() = out
		return Bool(true)
	}
	return sortArray(r, site.name, arguments{caller: f, meta: site.args, values: []Value{v}})
}

// Only used by sorts that cannot invoke arbitrary user callbacks.
func (vm *VM) sortScratch(n int) []int64 {
	values := vm.sortBuf
	if cap(values) < n {
		values = make([]int64, n)
		if n <= 4096 {
			vm.sortBuf = values[:0]
		}
	} else {
		values = values[:n]
	}
	return values
}

func (r *run) sortIntegers(src *array, reverse, reuse bool) Value {
	n := len(src.items)
	r.alloc(n * 8)
	// Reserve a comparison estimate before entering the standard library.
	r.step(int64(n) * int64(bits.Len(uint(n))))
	if reuse {
		src.origin = ordinaryArray
	}
	values := r.vm.sortScratch(n)
	ordered := false
	var lo int64
	if !r.vm.noFast {
		lo, ordered = denseHistogram(src.items, values)
	}
	if !ordered {
		for i := range src.items {
			values[i] = src.items[i].Value.n
		}
		slices.Sort(values)
		if reverse {
			slices.Reverse(values)
		}
	}
	r.poll()
	// An unshared packed input already has consecutive integer keys and
	// integer-only values. Replacing their payloads avoids writing pointers.
	if reuse && !ordered && src.packed() {
		src.hasInt, src.next = true, int64(n)
		for i, v := range values {
			src.items[i].Value.n = v
		}
		return Value{kind: KindArray, data: src}
	}
	var out Value
	if reuse {
		out = Value{kind: KindArray, data: src}
		src.extra = nil
		src.small = false
	} else {
		out = r.vm.packed(n)
	}
	dst := out.arr()
	dst.items = dst.items[:n]
	dst.next = int64(n)
	dst.hasInt = true
	if ordered {
		j, step := 0, 1
		if reverse {
			j, step = n-1, -1
		}
		for k, times := range values {
			for ; times > 0; times-- {
				dst.items[j].setInts(int64(j), lo+int64(k))
				j += step
			}
		}
	} else {
		for i, val := range values {
			dst.items[i].setInts(int64(i), val)
		}
	}
	return out
}

// Counting sort is profitable only for dense integer domains. The existing
// per-VM scratch holds the counts, bounded by the input length. A range
// crossing zero is measured unsigned to avoid overflow at either extreme.
func denseHistogram(items []Pair, counts []int64) (int64, bool) {
	lo, hi := items[0].Value.n, items[0].Value.n
	for i := 1; i < len(items); i++ {
		x := items[i].Value.n
		lo = min(lo, x)
		hi = max(hi, x)
		if uint64(hi)-uint64(lo) >= uint64(len(counts)) {
			return 0, false
		}
	}
	clear(counts)
	for i := range items {
		counts[items[i].Value.n-lo]++
	}
	return lo, true
}
