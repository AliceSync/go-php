package php

import "slices"

// A pure expression over integer fields of a single row. Compile both
// operands independently, then compare the normalized programs. No object
// lookups, calls, captures, reference reads or implicit conversions.
type rowTerm struct {
	field key
	op    opcode
}
type rowExpr []rowTerm

const maxRowTerms = 15

// The postfix stack is checked against the original register dataflow.
// Every operand must be produced and consumed inside this expression.
func rowExpression(code []instruction, param, out int) rowExpr {
	if len(code) < 2 || len(code) > maxRowTerms {
		return nil
	}
	var regs [maxRowTerms]int
	var terms [maxRowTerms]rowTerm
	n, sp, reads := 0, 0, 0
	for pc := 0; pc < len(code); pc++ {
		x := code[pc]
		var term rowTerm
		switch x.op {
		case opConst:
			if pc+1 < len(code) && code[pc+1].op == opReadPlace {
				next := code[pc+1]
				k, ok := column(code[pc:pc+2], param, next.a)
				if !ok || len(k.s) > 128 || slices.Contains(regs[:sp], x.a) {
					return nil
				}
				reads++
				term = rowTerm{k, opReadPlace}
				pc++
				x = next
			} else {
				v := x.aux.(Value)
				if v.kind != KindInt {
					return nil
				}
				term = rowTerm{key{i: v.n}, opConst}
			}
		case opAdd, opSub, opMul:
			if sp < 2 || regs[sp-2] != x.b || regs[sp-1] != x.c {
				return nil
			}
			term.op = x.op
			sp -= 2
		default:
			return nil
		}
		if slices.Contains(regs[:sp], x.a) {
			return nil
		}
		regs[sp] = x.a
		sp++
		terms[n] = term
		n++
	}
	if reads == 0 || sp != 1 || regs[0] != out {
		return nil
	}
	return slices.Clone(terms[:n])
}

func compareRows(code []instruction, l, r, leftOut, rightOut int) (rowExpr, bool) {
	half := len(code) / 2
	for _, reverse := range []bool{false, true} {
		a := rowExpression(code[:half], l, leftOut)
		if a != nil && slices.Equal(a, rowExpression(code[half:], r, rightOut)) {
			return a, reverse
		}
		l, r = r, l
	}
	return nil, false
}

// Hints are scoped to one operation and store only offsets. Even two
// rows containing the same keys can have different insertion orders.
type rowHints [maxRowTerms]int

func (e rowExpr) eval(v Value, hints *rowHints) (int64, bool) {
	if v.kind != KindArray || v.arr().mayHaveRefs() {
		return 0, false
	}
	row := v.arr()
	// A common two-column projection needs no postfix stack. A missed
	// offset uses the general evaluator, which refreshes both hints.
	if len(e) == 3 && e[0].op == opReadPlace && e[1].op == opConst {
		x := e[0].field.hinted(row, &hints[0])
		if x == nil || x.kind != KindInt {
			return 0, false
		}
		return rowArithmetic(e[2].op, x.n, e[1].field.i)
	}
	if len(e) == 1 && e[0].op == opReadPlace {
		x := e[0].field.hinted(row, &hints[0])
		if x == nil || x.kind != KindInt {
			return 0, false
		}
		return x.n, true
	}
	if len(e) == 3 && e[0].op == opReadPlace && e[1].op == opReadPlace {
		x, y := e[0].field.at(row, hints[0]), e[1].field.at(row, hints[1])
		if x != nil && y != nil && x.kind == KindInt && y.kind == KindInt {
			return rowArithmetic(e[2].op, x.n, y.n)
		}
	}
	var stack [maxRowTerms]int64
	sp := 0
	for i, t := range e {
		switch t.op {
		case opConst:
			stack[sp] = t.field.i
		case opReadPlace:
			x := t.field.at(row, hints[i])
			if x == nil {
				pos, ok := row.find(t.field)
				if !ok {
					return 0, false
				}
				hints[i] = pos
				x = &row.items[pos].Value
			}
			if x.kind != KindInt {
				return 0, false
			}
			stack[sp] = x.n
		default:
			sp -= 2
			x, y := stack[sp], stack[sp+1]
			z, ok := rowArithmetic(t.op, x, y)
			if !ok {
				return 0, false
			}
			stack[sp] = z
		}
		sp++
	}
	return stack[0], true
}

func rowArithmetic(op opcode, x, y int64) (int64, bool) {
	switch op {
	case opAdd:
		z := x + y
		return z, (x^z)&(y^z) >= 0
	case opSub:
		z := x - y
		return z, (x^y)&(x^z) >= 0
	case opMul:
		if x == int64(int32(x)) && y == int64(int32(y)) {
			return x * y, true
		}
		p := mulInt(x, y)
		return p.n, p.kind == KindInt
	}
	return 0, false
}
