package php

import "math"

// A small arithmetic helper can have branches, remainders or explicit
// casts which prevent affine folding. Retain the verified instructions and
// evaluate only local scalars. No PHP slot, object, reference or external
// state is modified until a complete, budgeted integer return is proven.
const localNumbers = 16

func (fn *function) canEvalLocal() bool {
	if fn.leaf != nil || fn.paths != nil || fn.formula != nil || fn.module || fn.generator || fn.size > localNumbers ||
		len(fn.params) == 0 || len(fn.params) > 3 || len(fn.captures) != 0 || len(fn.code) < 2 || len(fn.code) > 32 ||
		fn.ret != "" && fn.ret != "int" {
		return false
	}
	for _, p := range fn.params {
		if p.ref || p.variadic || p.optional || p.typ != "" && p.typ != "int" {
			return false
		}
	}
	for pc := range fn.code {
		x := &fn.code[pc]
		switch x.op {
		case opCheck:
			if x.b != 0 || x.aux != "int" {
				return false
			}
		case opConst:
			if x.aux.(Value).kind != KindInt {
				return false
			}
		case opUnary:
			if x.aux != "int" {
				return false
			}
		case opBinary:
			switch x.aux.(string) {
			case "%", "/", "&", "|", "^", "<<", ">>", "<=>", "==", "===", "!=", "!==", "<>", ">", ">=":
			default:
				return false
			}
		case opLoad, opMove, opAdd, opSub, opMul, opLE, opLT:
		case opJump, opTrue, opFalse, opBranchLT, opBranchLE:
			if x.a <= pc {
				return false
			}
		case opReturn:
			if x.a < 0 {
				return false
			}
		default:
			return false
		}
	}
	return true
}

func (fn *function) hasScalar() bool {
	return fn.leaf != nil || fn.formula != nil || fn.paths != nil || fn.localNumbers
}

func (fn *function) evalLocal(args []Value, remaining int64) (int64, int64, bool) {
	if len(args) != len(fn.params) {
		return 0, 0, false
	}
	// A zero kind is uninitialized, not the integer zero. Never use it
	// as input, even when the program was loaded from an opcode image.
	var reg [localNumbers]int64
	var kind [localNumbers]Kind
	for i, arg := range args {
		if arg.kind != KindInt {
			return 0, 0, false
		}
		slot := fn.params[i].slot
		reg[slot], kind[slot] = arg.n, KindInt
	}
	cost := int64(1)
	for pc := 0; pc < len(fn.code); {
		ins := &fn.code[pc]
		pc++
		cost++
		a, b, c := ins.a, ins.b, ins.c
		switch ins.op {
		case opCheck:
			if kind[a] != KindInt {
				return 0, 0, false
			}
		case opConst:
			reg[a], kind[a] = ins.aux.(Value).n, KindInt
		case opLoad, opMove:
			if kind[b] == KindNull {
				return 0, 0, false
			}
			reg[a], kind[a] = reg[b], kind[b]
		case opTrue, opFalse:
			if kind[b] != KindInt && kind[b] != KindBool {
				return 0, 0, false
			}
			if (reg[b] != 0) == (ins.op == opTrue) {
				pc = a
			}
		case opJump:
			pc = a
		case opBranchLT, opBranchLE:
			cost += 3
			if kind[b] != KindInt {
				return 0, 0, false
			}
			var rhs int64
			if c < 0 {
				rhs = ins.aux.(int64)
			} else {
				if kind[c] != KindInt {
					return 0, 0, false
				}
				rhs = reg[c]
			}
			if reg[b] > rhs || reg[b] == rhs && ins.op == opBranchLT {
				pc = a
			}
		case opUnary:
			if kind[b] == KindNull {
				return 0, 0, false
			}
			v := Value{kind: kind[b], n: reg[b]}
			reg[a], kind[a] = v.Int(), KindInt
		case opReturn:
			return reg[a], cost, kind[a] == KindInt && cost <= remaining
		default:
			if kind[b] != KindInt || kind[c] != KindInt {
				return 0, 0, false
			}
			x, y := reg[b], reg[c]
			var v Value
			switch ins.op {
			case opLT:
				v = Bool(x < y)
			case opLE:
				v = Bool(x <= y)
			case opAdd:
				z := x + y
				if (x^z)&(y^z) < 0 {
					return 0, 0, false
				}
				v = Int(z)
			case opSub:
				z := x - y
				if (x^y)&(x^z) < 0 {
					return 0, 0, false
				}
				v = Int(z)
			case opMul:
				v = mulInt(x, y)
				if v.kind != KindInt {
					return 0, 0, false
				}
			case opBinary:
				op := ins.aux.(string)
				if op == "/" {
					if y == 0 || x == math.MinInt64 && y == -1 {
						return 0, 0, false
					}
					if x%y == 0 {
						v = Int(x / y)
					} else {
						v = Float(float64(x) / float64(y))
					}
				} else {
					var ok bool
					v, ok = integerBinary(op, x, y)
					if !ok {
						return 0, 0, false
					}
				}
			default:
				return 0, 0, false
			}
			reg[a], kind[a] = v.n, v.kind
		}
	}
	return 0, 0, false
}
