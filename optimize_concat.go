package php

import (
	"slices"
	"strings"
)

// Recognize a left-associated chain ending in a simple .= assignment.
// The intermediate registers belong to this expression. There are no
// calls, branches, writes to user variables or coercions with side effects.
// The first two operands are already evaluated by the dispatcher.
const maxConcatParts = 12

func concatWidth(code []instruction) uint8 {
	var output [3 * maxConcatParts]int
	used := output[:1]
	used[0] = code[0].a
	reg, pc := code[0].a, 1
	for parts := 2; pc < len(code) && parts <= maxConcatParts; parts++ {
		x := code[pc]
		if x.op == opUpdate {
			u := x.aux.(*updateSite)
			if x.b == reg && x.a == u.target.base && len(u.target.path) == 0 && u.op == "." {
				return uint8(pc + 1)
			}
			return 0
		}
		if pc+1 >= len(code) || parts == maxConcatParts {
			return 0
		}
		if x.op == opLoad {
			if slices.Contains(used, x.b) {
				return 0
			}
		} else if x.op == opConst {
			if code[pc+1].op == opReadPlace {
				next := code[pc+1]
				p := next.aux.(*place)
				if _, ok := column(code[pc:pc+2], p.base, next.a); !ok || slices.Contains(used, p.base) || x.a == reg || p.base == x.a {
					return 0
				}
				used = append(used, x.a)
				pc++
				x = next
			}
		} else {
			return 0
		}
		pc++
		if pc >= len(code) || x.a == reg || !isConcat(code[pc], reg, x.a) {
			return 0
		}
		reg = code[pc].a
		used = append(used, x.a, reg)
		pc++
	}
	return 0
}

// Strings returned by strings.Builder remain immutable after append. A
// different prefix starts a new buffer. No previously exported bytes or
// string snapshots are ever overwritten, including across nested calls.
func appendParts(b *strings.Builder, dst *Value, parts []string) {
	prefix := dst.str()
	if b.String() != prefix {
		b.Reset()
		b.WriteString(prefix)
	}
	for _, s := range parts {
		b.WriteString(s)
	}
	*dst = String(b.String())
}

func (f *frame) concat(code []instruction) bool {
	r := f.r
	more := int64(len(code) - 1)
	// Leave cancellation checkpoints and partial-limit errors in dispatch.
	if r.steps < more || r.steps>>8 != (r.steps-more)>>8 {
		return false
	}
	s := f.slots
	dst := s[code[len(code)-1].a].target()
	if dst.kind != KindString {
		return false
	}
	a, b := s[code[0].b], s[code[0].c]
	if a.kind >= KindArray || b.kind >= KindArray {
		return false
	}
	var parts [maxConcatParts]string
	parts[0], parts[1] = a.String(), b.String()
	n, length := 2, int64(len(parts[0]))+int64(len(parts[1]))
	charge := length
	for pc := 1; pc < len(code)-1; {
		x := &code[pc]
		var v Value
		if x.op == opLoad {
			v = s[x.b].read()
		} else {
			v = x.aux.(Value)
			if code[pc+1].op == opReadPlace {
				pc++
				p := code[pc].aux.(*place)
				row := s[p.base].read()
				if row.kind != KindArray {
					return false
				}
				v, _ = row.arr().lookup(mustKey(v))
			}
		}
		if v.kind >= KindArray {
			return false
		}
		parts[n] = v.String()
		length += int64(len(parts[n]))
		charge += length
		n++
		pc += 2
	}
	total := int64(len(dst.str())) + length
	if total > int64(int(^uint(0)>>1)) || charge > r.memory-total {
		return false
	}
	r.memory -= charge + total
	r.steps -= more
	appendParts(&r.concatBuf, dst, parts[:n])
	return true
}
