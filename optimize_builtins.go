package php

import "strings"

type builtinPair uint8

const (
	pairSum builtinPair = iota + 1
	pairValues
	pairFormatLength
	pairTrimLength
	pairTrimSplit
	pairSplitJoin
	pairSplitJoinLength
	pairSplitJoinFormat
	pairNumberLength
	pairNumberFormat
)

// A register used only for the result of one CALL and the argument of
// the next cannot be observed elsewhere. Prove that from the verified
// operands, including indirect uses in writeback paths. Do not rely on
// conventions of the source compiler when an image is loaded.
func (fn *function) planBuiltinPairs(g *compileGuard) {
	if fn.generator || fn.size > 256 || len(fn.code) > 1024 {
		return
	}
	// A straight-line function can reuse a register for unrelated
	// values. Count only the interval up to its next unconditional
	// overwrite. In the presence of jumps use the whole-function proof.
	linear := true
	for i := range fn.code {
		op := fn.code[i].op
		if op == opTry {
			return
		}
		if operandShape[op][0] == 'j' {
			linear = false
		}
	}
	var private [1024]bool
	var uses [256]uint8
	var entry [1024]bool
	mark := func(slot int) {
		if uint(slot) < uint(len(uses)) && uses[slot] < 3 {
			uses[slot]++
		}
	}
	path := func(p *place) {
		if p != nil {
			mark(p.base)
			for _, part := range p.path {
				mark(part.key)
			}
		}
	}
	for pc := len(fn.code) - 1; pc >= 0; pc-- {
		if pc&255 == 0 {
			g.poll()
		}
		x := &fn.code[pc]
		if linear {
			switch x.op {
			case opConst:
				uses[x.a] = 0
				continue
			case opCall:
				private[pc] = uses[x.a] == 1
				uses[x.a] = 0
			}
		}
		shape := operandShape[x.op]
		for i, v := range [3]int{x.a, x.b, x.c} {
			switch shape[i] {
			case 't', 'r', '?':
				if !linear || x.op != opCall || i != 0 {
					mark(v)
				}
			case 'j':
				if uint(v) < uint(len(entry)) {
					entry[v] = true
				}
			}
		}
		switch a := x.aux.(type) {
		case *place:
			path(a)
		case *updateSite:
			path(a.target)
		case [2]*place:
			path(a[0])
			path(a[1])
		case access:
			mark(a.key)
		case *callSite:
			mark(a.target)
			mark(a.dynamic)
			for _, arg := range a.args {
				mark(arg.src)
				path(arg.ref)
			}
		case *iterSite:
			mark(a.key)
			mark(a.val)
			path(a.source)
		case *closureSite:
			for _, s := range a.slots {
				mark(s)
			}
		case []int:
			for _, s := range a {
				mark(s)
			}
		}
	}
	singleUse := func(pc int) bool {
		if linear {
			return private[pc]
		}
		return uses[fn.code[pc].a] == 2
	}
	for i := len(fn.code) - 1; i > 0; i-- {
		x, y := &fn.code[i-1], &fn.code[i]
		if x.op != opCall || y.op != opCall || !singleUse(i-1) || entry[i] {
			continue
		}
		first, second := x.aux.(*callSite), y.aux.(*callSite)
		if first.builtin == nil || second.builtin == nil || first.fallback != "" || second.fallback != "" {
			continue
		}
		if len(second.args) == 1 && second.args[0].src == x.a {
			if first.window == nil && second.viewOps < 4 && (second.name == "array_sum" || second.viewOps > 0 && second.name != "array_slice") {
				switch first.name {
				case "array_values", "array_reverse", "array_slice":
					first.viewOps = second.viewOps + 1
				}
			}
			switch second.name {
			case "strlen":
				if first.fixedFormat != nil {
					first.pair = pairFormatLength
				}
				if len(first.args) == 1 && (first.name == "trim" || first.name == "ltrim" || first.name == "rtrim") {
					first.pair = pairTrimLength
				}
			case "array_values":
				if first.name == "array_filter" || first.name == "array_map" {
					first.pair = pairValues
					second.builtin = privateValues
				}
			case "array_sum":
				switch first.name {
				case "array_map", "array_filter", "array_reverse", "array_slice", "array_column":
					first.pair = pairSum
					second.releaseInput = true
				}
			}
		}
		if first.name == "number_format" && first.window == nil && len(first.args) >= 1 && len(first.args) <= 4 {
			if second.name == "strlen" && len(second.args) == 1 && second.args[0].src == x.a {
				first.pair = pairNumberLength
			} else if second.fixedFormat != nil && second.args[len(second.args)-1].src == x.a && second.fixedFormat.lastString(len(second.args)-1) {
				first.pair = pairNumberFormat
			}
		}
		// Work backward, so a preceding trim can reuse the proof
		// for the entire split/join suffix.
		if (second.pair == pairSplitJoin || second.pair == pairSplitJoinLength || second.pair == pairSplitJoinFormat) &&
			second.args[1].src == x.a && len(first.args) == 1 &&
			(first.name == "trim" || first.name == "ltrim" || first.name == "rtrim") {
			first.pair = pairTrimSplit
		}
		if first.name == "explode" && second.name == "implode" && len(first.args) == 2 && len(second.args) == 2 &&
			first.window == nil && second.window == nil && second.args[1].src == x.a {
			first.pair = pairSplitJoin
			if i+1 < len(fn.code) && !entry[i+1] && singleUse(i) && fn.code[i+1].op == opCall {
				z := fn.code[i+1].aux.(*callSite)
				if z.builtin != nil && z.fallback == "" && z.name == "strlen" && len(z.args) == 1 && z.args[0].src == y.a {
					first.pair = pairSplitJoinLength
				} else if z.fixedFormat != nil && z.pair == 0 && z.args[len(z.args)-1].src == y.a && z.fixedFormat.lastString(len(z.args)-1) {
					first.pair = pairSplitJoinFormat
				}
			}
		}
	}
	if !linear {
		fn.planLengthLoops(&uses)
	}
}

// Account for explode and implode on short strings, excluding the CALL
// opcodes. The final unsplit suffix borrows the original bytes.
func (r *run) splitCost(s, from, to string) (count, size int, steps, charge int64, ok bool) {
	if len(from) == 0 || len(s) >= 1024 || len(to) >= 1024 {
		return
	}
	remaining := s
	if len(from) == 1 {
		count = strings.Count(s, from)
		if count >= 64 {
			return
		}
		if count > 0 {
			remaining = s[strings.LastIndexByte(s, from[0])+1:]
		}
	} else {
		for {
			at := strings.Index(remaining, from)
			if at < 0 {
				break
			}
			count++
			if count >= 64 {
				return
			}
			remaining = remaining[at+len(from):]
		}
	}
	n := count + 1
	if n > r.vm.limits.MaxArray {
		return
	}
	charge = int64(128 + 128*n + 64)
	steps = int64(n)
	size = len(s)
	if count > 0 {
		text := len(s) - count*len(from)
		size = text + count*len(to)
		if size >= 1024 {
			return
		}
		charge += int64(text - len(remaining) + size)
		steps += int64(n)
	}
	ok = true
	return
}

// Short adjacent calls can omit their private results, but not their
// charges. If the sequence could cross a poll, fail or run a conversion,
// execute the original instructions at their own source locations.
func (f *frame) textSequence(first *callSite, code []instruction) int {
	r, slots := f.r, f.slots
	if len(code) < 2 || r.steps&255 <= 1 {
		return 0
	}
	if first.pair == pairNumberLength || first.pair == pairNumberFormat {
		return f.numberSequence(first, code)
	}
	trim := first.pair == pairTrimLength || first.pair == pairTrimSplit
	var v Value
	var s string
	var charge, steps int64
	base := 0
	if trim {
		v = slots[first.args[0].src]
		if v.kind != KindString || v.Len() >= 1024 {
			return 0
		}
		s = v.str()
		lo, hi := r.trimBounds(s, &trimWhitespace, first.name != "rtrim", first.name != "ltrim")
		charge = 32
		if hi-lo != len(s) {
			charge += int64(hi - lo)
		}
		s = s[lo:hi]
		if first.pair == pairTrimLength {
			charge += 32
			if r.memory < charge {
				return 0
			}
			r.memory -= charge
			r.steps--
			slots[code[0].a] = Null()
			slots[code[1].a] = Int(int64(len(s)))
			f.line = code[1].line
			return 1
		}
		base = 1
		steps = 1
	}
	if len(code) < base+2 {
		return 0
	}
	split := code[base].aux.(*callSite)
	join := code[base+1].aux.(*callSite)
	last := base + 1
	length := split.pair == pairSplitJoinLength
	if length {
		last++
		if len(code) <= last {
			return 0
		}
		charge += 32
		steps++
	}
	sep, dest := slots[split.args[0].src], slots[join.args[0].src]
	if sep.kind != KindString || dest.kind != KindString {
		return 0
	}
	if !trim {
		v = slots[split.args[1].src]
		if v.kind != KindString {
			return 0
		}
		s = v.str()
	}
	from, to := sep.str(), dest.str()
	count, size, extra, cost, ok := r.splitCost(s, from, to)
	if !ok {
		return 0
	}
	charge += cost
	steps += extra + 1
	if split.pair == pairSplitJoinFormat && len(code) > last+1 {
		sub := stringOperand{s: s, from: from, to: to, size: size, count: count}
		if f.formatOperand(code[:last+2], &sub, charge, steps, false) {
			return last + 1
		}
	}
	if r.memory < charge || r.steps&255 <= steps {
		return 0
	}
	r.memory -= charge
	r.steps -= steps
	for i := 0; i < last; i++ {
		slots[code[i].a] = Null()
	}
	dst := &slots[code[last].a]
	switch {
	case length:
		*dst = Int(int64(size))
	case count != 0:
		*dst = String(strings.Replace(s, from, to, count))
	case len(s) == v.Len():
		*dst = v
	case len(s) < v.Len()/4:
		*dst = String(strings.Clone(s))
	default:
		*dst = String(s)
	}
	f.line = code[last].line
	return last
}

// A private map or filter has already written the result in iteration
// order. Move its storage instead of constructing a second packed array.
// An identity map can return a shared input. References also require
// the usual copy rules. Keep the original memory and poll checkpoints.
func privateValues(r *run, name string, args arguments) Value {
	v := args.values[0]
	if v.kind != KindArray {
		return basic(r, name, args)
	}
	a := v.arr()
	if a.shared.Load() || a.id != nil || a.byRef || !a.packed() || a.next != int64(len(a.items)) {
		return basic(r, name, args)
	}
	n := len(a.items)
	r.entries(n)
	r.step(int64(n))
	for ; n >= 1024; n -= 1024 {
		r.poll()
	}
	return v
}

// A private intermediate may borrow the VM's cleared packed storage.
// Unshared results are returned only after array_sum has consumed them.
func (r *run) builtinArray(n int, private bool) Value {
	if private && n >= 8 && n <= 4096 {
		return r.vm.packed(n)
	}
	return makeArray(n)
}

// Keys and iteration order cannot affect an exact integer sum. The first
// transformation may select a subrange. Every subsequent transformation
// has exactly one argument and keeps the same multiset. Each intermediate
// still incurs the ordinary argument, array and traversal charges.
func (f *frame) sumViews(first *callSite, code []instruction) bool {
	args := first.args
	if len(args) == 0 {
		return false
	}
	v := f.slots[args[0].src]
	if v.kind != KindArray || v.arr().byRef {
		return false
	}
	rows := v.arr().items
	switch first.name {
	case "array_slice":
		if len(args) < 2 || len(args) > 4 {
			return false
		}
		start := f.slots[args[1].src]
		if start.kind != KindInt {
			return false
		}
		length := int64(len(rows))
		if len(args) > 2 {
			count := f.slots[args[2].src]
			if count.kind == KindInt {
				length = count.n
			} else if !count.IsNull() {
				return false
			}
		}
		if len(args) > 3 && f.slots[args[3].src].kind != KindBool {
			return false
		}
		lo, hi := substringRange(len(rows), start.n, length)
		rows = rows[lo:hi]
	case "array_reverse":
		if len(args) > 2 || len(args) == 2 && f.slots[args[1].src].kind != KindBool {
			return false
		}
	case "array_values":
		if len(args) != 1 {
			return false
		}
	default:
		return false
	}
	n := len(rows)
	r := f.r
	// No member poll before item 1024. With this bound, even the worst
	// sum of signed 32-bit values is exact in int64 in any permutation.
	if n >= 1024 || r.steps < int64(n*len(code)+len(code)-1) {
		return false
	}
	sum, ok := sumInt32(rows)
	if !ok {
		return false
	}
	for i := range code {
		x := &code[i]
		if i > 0 {
			f.line = x.line
			r.steps--
			if r.steps&255 == 0 {
				r.poll()
				r.deliverError()
			}
			r.alloc(32)
		} else {
			r.alloc(32 * len(args))
		}
		if i == len(code)-1 {
			r.sumSteps(n)
			f.slots[x.a] = Int(sum)
		} else {
			r.entries(n)
			r.step(int64(n))
			f.slots[x.a] = Null()
		}
	}
	return true
}

// Match array_sum's per-element polling. Unlike the instruction loop,
// step polls on crossing a multiple of 256 and does not deliver injections.
func (r *run) sumSteps(n int) {
	for n > 0 {
		k := min(n, int(r.steps&255)+1)
		r.step(int64(k))
		n -= k
	}
}
