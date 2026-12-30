package php

// Borrow an unaliased local only for the final, read-only expression.
// There are no writes, handlers or jumps into the middle of the suffix.
// Normal ownership, sharing and size checks still apply at scalar return.
func (fn *function) planLocalArray() {
	code := fn.code
	end := len(code) - 1
	if end < 4 || end >= 512 || fn.size > 256 || fn.packedLocal != 0 || fn.name == "{main}" ||
		fn.module || fn.generator || len(fn.captures) != 0 || code[end].op != opReturn {
		return
	}
	start := end
	for start > 0 {
		switch code[start-1].op {
		case opLoad, opCall, opAdd, opSub, opMul, opConst:
			start--
			continue
		}
		break
	}
	if start == 0 || start+2 > end {
		return
	}
	local := arrayReader(code[start:])
	if local < 0 || fn.thisSlot == local+1 {
		return
	}
	for _, p := range fn.params {
		if p.ref || p.slot == local {
			return
		}
	}
	if !fn.ownsLocal(local) {
		return
	}
	// Accept a list built in this function or a freshly copied column
	// or range. Never lend a parameter, an included file's global, a
	// by-reference variable or a caller-provided array.
	var producer *callSite
	list := code[0].op == opEmptyArray && code[0].a == local
	if !list {
		move := code[start-1]
		if start < 2 || move.op != opMove || move.a != local || code[start-2].op != opCall || code[start-2].a != move.b {
			return
		}
		producer = code[start-2].aux.(*callSite)
		switch producer.name {
		case "array_column", "array_reverse", "array_slice":
		default:
			return
		}
	}
	for pc := 0; pc < start; pc++ {
		x := &code[pc]
		switch x.op {
		case opEmptyArray:
			if pc != 0 || !list {
				return
			}
		case opMove:
			if x.a == local && (list || pc != start-1) {
				return
			}
		case opLoad:
			if x.b == local {
				return
			}
		case opNext, opIter:
			if !list || x.aux.(*iterSite).byRef || (x.op == opNext && x.a > start) {
				return
			}
		case opJump, opFalse, opTrue:
			if !list || x.a > start {
				return
			}
		case opCall:
			c := x.aux.(*callSite)
			if c.builtin == nil || c.fallback != "" || c.window != nil {
				return
			}
			if c != producer {
				switch c.name {
				case "trim", "ltrim", "rtrim", "sprintf", "explode", "implode", "number_format", "strlen":
				default:
					return
				}
			}
		case opCheck, opConst, opAdd, opSub, opMul, opAppend:
		default:
			return
		}
	}
	fn.packedLocal = local + 1
	if producer != nil {
		producer.localResult = true
	} else {
		fn.planTextList(start, local)
	}
	for pc := start; pc < end; pc++ {
		if code[pc].op == opLoad {
			code[pc].read = readLocalArray
		}
	}
}

func (fn *function) ownsLocal(slot int) bool {
	for _, v := range fn.vars {
		if v == slot {
			return true
		}
	}
	return false
}

// Prove that each temporary is defined here. Every borrowed load must
// feed the final argument of an immediate, fixed read-only builtin.
// Other operands and the single return value must be scalars.
func arrayReader(code []instruction) int {
	end := len(code) - 1
	local := -1
	var scalar [256]bool
	for pc := 0; pc < end; pc++ {
		x := &code[pc]
		switch x.op {
		case opConst:
			if x.aux.(Value).kind >= KindArray {
				return -1
			}
		case opAdd, opSub, opMul:
			if !scalar[x.b] || !scalar[x.c] {
				return -1
			}
		case opLoad:
			if (local >= 0 && local != x.b) || code[pc+1].op != opCall {
				return -1
			}
			local = x.b
			scalar[x.a] = false
			pc++
			call := code[pc].aux.(*callSite)
			if call.builtin == nil || call.fallback != "" || call.window != nil {
				return -1
			}
			n := len(call.args)
			if n == 0 || call.args[n-1].src != x.a {
				return -1
			}
			switch call.name {
			case "array_sum", "array_key_first", "array_key_last":
				if n != 1 {
					return -1
				}
			case "implode":
				if n != 1 && (n != 2 || !scalar[call.args[0].src]) {
					return -1
				}
			default:
				return -1
			}
			x = &code[pc]
		default:
			return -1
		}
		scalar[x.a] = true
	}

	if code[end].a < 0 || !scalar[code[end].a] {
		return -1
	}
	return local
}
