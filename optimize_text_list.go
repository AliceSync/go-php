package php

import "strings"

// A private list made by a by-value foreach and consumed by a scalar
// expression. The template ends in a string, optionally cleaned or
// split and rejoined. A second field may use the key or a simple integer
// expression on the key. Only a verified terminal implode may skip the list.
type textList struct {
	value, key, dst int
	op              opcode
	offset          int64
	index           bool
	template        Value
	format          *fixedSprintf
	left, right     bool
	from, to        string
	steps, bytes    int64
	joinArgs        int
	sep             string
}

func (q *textList) label() string {
	if q.joinArgs != 0 {
		return "foreach.sprintf-join"
	}
	return "foreach.sprintf"
}

// Called after planLocalArray has verified both the local and the suffix.
func (fn *function) planTextList(end, local int) {
	code := fn.code
	const pc = 3
	if end < pc+7 || end > pc+24 || code[1].op != opLoad || code[2].op != opIter ||
		code[2].b != code[1].a || code[pc].op != opNext || code[pc].a != end || fn.plans[pc] != nil {
		return
	}
	head, put, back := code[pc], code[end-2], code[end-1]
	if put.op != opAppend || put.a != local || back.op != opJump || back.a != pc {
		return
	}
	it := head.aux.(*iterSite)
	if it.byRef {
		return
	}
	q := textList{key: -1, dst: local}
	body := code[pc+1 : end-2]
	if it.key >= 0 {
		if len(body) < 5 || body[0].op != opMove || body[0].b != it.key || !fn.ownsLocal(body[0].a) {
			return
		}
		q.key = body[0].a
		body = body[1:]
	}
	if len(body) < 4 || body[0].op != opMove || body[0].b != it.val || !fn.ownsLocal(body[0].a) {
		return
	}
	q.value = body[0].a
	if q.key == q.value || q.key == local || q.value == local {
		return
	}
	body = body[1:]
	// Every operand in the projection must come from its own definition.
	var defined [256]bool
	defined[head.b], defined[it.val] = true, true
	if it.key >= 0 {
		defined[it.key] = true
	}
	for _, x := range body {
		if (x.op != opLoad && x.op != opConst && x.op != opCall && x.op != opAdd && x.op != opSub && x.op != opMul) || defined[x.a] {
			return
		}
		defined[x.a] = true
	}
	last := body[len(body)-1]
	if last.op != opCall || last.a != put.b || body[0].op != opConst {
		return
	}
	format := last.aux.(*callSite)
	args := format.args
	q.format = format.fixedFormat
	q.template = body[0].aux.(Value)
	if q.format == nil || q.template.kind != KindString || q.template.str() != q.format.text ||
		len(args) < 2 || len(args) > 3 || args[0].src != body[0].a || !q.format.lastString(len(args)-1) {
		return
	}
	q.steps = int64(end - pc + q.format.count)
	q.bytes = int64(128 + 32*len(args))
	body = body[1 : len(body)-1]
	if len(args) == 3 {
		if q.key < 0 || len(body) < 2 || body[0].op != opLoad || body[0].b != q.key {
			return
		}
		q.index = true
		k := body[0].a
		body = body[1:]
		if k != args[1].src {
			if len(body) < 3 || body[0].op != opConst || body[1].b != k || body[1].c != body[0].a || body[1].a != args[1].src {
				return
			}
			x := body[0].aux.(Value)
			q.op = body[1].op
			if x.kind != KindInt || (q.op != opAdd && q.op != opSub && q.op != opMul) {
				return
			}
			q.offset = x.n
			body = body[2:]
		}
	}
	if q.matchText(body, args[len(args)-1].src) {
		q.planJoin(code[end:])
		fn.addPlan(pc, &q)
	}
}

func (q *textList) matchText(body []instruction, out int) bool {
	if len(body) == 5 || len(body) == 6 {
		split, join := body[len(body)-2], body[len(body)-1]
		if body[0].op != opConst || body[1].op != opConst || split.op != opCall || join.op != opCall || join.a != out {
			return false
		}
		parts, j := split.aux.(*callSite), join.aux.(*callSite)
		to, from := body[0].aux.(Value), body[1].aux.(Value)
		if parts.pair != pairSplitJoinFormat || parts.args[0].src != body[1].a || j.args[0].src != body[0].a ||
			from.kind != KindString || to.kind != KindString || from.Len() == 0 || from.Len() >= 1024 || to.Len() >= 1024 {
			return false
		}
		q.from, q.to = from.str(), to.str()
		out = parts.args[1].src
		body = body[2 : len(body)-2]
	}
	if len(body) == 2 {
		if body[1].op != opCall || body[1].a != out {
			return false
		}
		trim := body[1].aux.(*callSite)
		if len(trim.args) != 1 || (trim.name != "trim" && trim.name != "ltrim" && trim.name != "rtrim") {
			return false
		}
		q.left, q.right = trim.name != "rtrim", trim.name != "ltrim"
		q.bytes += 32
		out = trim.args[0].src
		body = body[:1]
	}
	return len(body) == 1 && body[0].op == opLoad && body[0].b == q.value && body[0].a == out
}

// Require exactly the iterator cleanup, an optional constant separator,
// the private load and a single return of implode. The ordinary suffix
// is retained for custom contexts, limits and non-string data.
func (q *textList) planJoin(tail []instruction) {
	n := len(tail)
	if (n != 4 && n != 5) || tail[0].op != opConst || !tail[0].aux.(Value).IsNull() || tail[n-3].op != opLoad ||
		tail[n-2].op != opCall || tail[n-2].a != tail[n-1].a {
		return
	}
	c := tail[n-2].aux.(*callSite)
	if c.name != "implode" || len(c.args) != n-3 {
		return
	}
	if len(c.args) == 2 {
		if tail[1].op != opConst || tail[1].a != c.args[0].src {
			return
		}
		sep := tail[1].aux.(Value)
		if sep.kind != KindString || sep.Len() >= 1024 {
			return
		}
		q.sep = sep.str()
	}
	q.joinArgs = len(c.args)
}

func (q *textList) run(f *frame, site *iterSite, it *Value, end int) int {
	src, ok := it.data.(*array)
	if !ok || it.kind != kindIterator || it.n < 0 || it.n > int64(len(src.items)) || src.mayHaveRefs() {
		return -1
	}
	dst, val, r := f.slots[q.dst].target(), f.slots[q.value].target(), f.r
	if dst == val || dst.kind != KindArray {
		return -1
	}
	list := dst.arr()
	if list == src || list.id != nil || list.shared.Load() || !list.packed() || list.next != int64(len(list.items)) {
		return -1
	}
	var key *Value
	if q.key >= 0 {
		key = f.slots[q.key].target()
		if key == val || key == dst {
			return -1
		}
	}
	var layout formatLayout
	var args [3]Value
	args[0] = q.template
	var b strings.Builder
	// Keep byte boundaries until the last row and the final join are
	// known to fit. A partial execution must leave an ordinary array.
	var ends [256]uint16
	n := len(src.items)
	join := q.joinArgs != 0 && it.n == 0 && len(list.items) == 0 && n >= 4 && n <= len(ends) &&
		n <= r.vm.limits.MaxArray && !r.mustPoll() && r.replay == nil
	for it.n < int64(n) {
		budget := r.loopBudget()
		count := min(int64(n)-it.n, int64(r.vm.limits.MaxArray-len(list.items)), budget/q.steps, 32)
		if count == 0 || (!join && count < 4) {
			break
		}
		rows := src.items[it.n : it.n+count]
		var used, bill, charge int64
		for i := range rows {
			v := &rows[i].Value
			if v.kind != KindString || v.Len() >= 1024 {
				break
			}
			if q.index {
				k := rows[i].Key
				if q.op != 0 {
					if k.kind != KindInt {
						break
					}
					x, ok := rowArithmetic(q.op, k.n, q.offset)
					if !ok {
						break
					}
					k = Int(x)
				}
				args[1] = k
			}
			s := v.str()
			steps, memory := q.steps, q.bytes
			if q.left || q.right {
				lo, hi := r.trimBounds(s, &trimWhitespace, q.left, q.right)
				if hi-lo != len(s) {
					memory += int64(hi - lo)
				}
				s = s[lo:hi]
			}
			sub := stringOperand{arg: byte(1 + asInt(q.index)), s: s, size: len(s), from: q.from, to: q.to}
			if q.from != "" {
				matches, size, extra, cost, ok := r.splitCost(s, q.from, q.to)
				if !ok {
					break
				}
				sub.count, sub.size = matches, size
				steps += extra
				memory += cost
			}
			size := q.format.layout(args[:], &layout, &sub)
			memory += int64(size)
			if size < 0 || memory > r.memory-charge || steps > budget-bill {
				break
			}
			if join {
				joined := b.Len() + size
				if it.n+used != 0 {
					joined += len(q.sep)
				}
				if size >= 1024 || joined > stringWindow || int64(joined+q.joinArgs*32) > r.memory-charge-memory {
					break
				}
			} else if cap(list.items) == 0 && it.n == 0 {
				first := *it
				first.n = 1
				list.reserveList(r, &first)
			}
			if !join && b.Len() >= stringWindow {
				b.Reset()
			}
			if b.Cap() == 0 && size > 0 {
				b.Grow(int(min(4096, int64(size+4)*min(128, int64(len(src.items))-it.n), r.memory-charge)))
			}
			if join && it.n+used != 0 {
				b.WriteString(q.sep)
			}
			start := b.Len()
			q.format.appendTo(r, &b, args[:], &layout, &sub)
			if join {
				ends[it.n+used] = uint16(b.Len())
			} else {
				list.append(String(b.String()[start:]))
			}
			charge += memory
			bill += steps
			used++
		}
		if used != 0 {
			commitEach(f, site, it, val, key, &rows[used-1], used)
			r.memory -= charge
			r.commitLoop(bill)
		}
		if used < count {
			break
		}
	}
	if join {
		// NEXT is already charged. Consume its closing CONST, optional
		// separator, LOAD and CALL, plus one native step for each item.
		cost := int64(n + q.joinArgs + 2)
		bill := int64(b.Len() + 32*q.joinArgs)
		if it.n == int64(n) && r.memory >= bill && r.loopBudget() >= cost {
			code := f.fn.code
			last := len(code) - 1
			f.slots[code[last].a] = String(b.String())
			f.line = code[last-1].line
			r.memory -= bill
			r.step(cost)
			return last
		}
		text := b.String()
		list.reserve(int(it.n))
		start := 0
		for _, stop := range ends[:it.n] {
			list.append(String(text[start:stop]))
			start = int(stop) + len(q.sep)
		}
	}
	if it.n == int64(n) {
		return end
	}
	return -1
}
