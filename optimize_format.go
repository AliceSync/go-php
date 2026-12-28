package php

import "context"

// A single left-associated .= expression over the current key, value,
// literal bytes or scalar columns. A leading conditional may choose between
// two literals based on one column. No user conversion can run inside the
// builder. Commit a prefix on any guard failure, then continue in PHP.
type formatKind uint8

const (
	formatLiteral formatKind = iota
	formatKey
	formatValue
	formatColumn
	formatChoice
)

type formatPart struct {
	kind   formatKind
	column key
	text   string
}
type formatLoop struct {
	parts     []formatPart
	choice    int
	predicate key
	yes, no   Value
}

func planFormat(code []instruction, pc int, q *eachLoop) *formatLoop {
	if len(code) < 2 || code[len(code)-1].op != opUpdate {
		return nil
	}
	last := code[len(code)-1]
	u := last.aux.(*updateSite)
	if u.op != "." || len(u.target.path) != 0 || u.target.base != last.a {
		return nil
	}
	p := formatLoop{choice: -1}
	code = code[:len(code)-1]
	if len(code) > 9 && code[2].op == opFalse {
		// $label = $row["field"] ? <literal> : <literal>.
		var ok bool
		p.predicate, ok = column(code[:2], q.val, code[2].b)
		a, b, j, c, d, set := code[3], code[4], code[5], code[6], code[7], code[8]
		if !ok || code[2].a != pc+6 || j.op != opJump || j.a != pc+8 || a.op != opConst || c.op != opConst ||
			b.op != opMove || d.op != opMove || b.a != d.a || b.b != a.a || d.b != c.a || set.op != opMove || set.b != b.a ||
			set.a == q.val || set.a == q.key || set.a == q.dst {
			return nil
		}
		p.yes, p.no = a.aux.(Value), c.aux.(Value)
		if p.yes.kind >= KindArray || p.no.kind >= KindArray {
			return nil
		}
		p.choice = set.a
		code = code[9:]
	}
	prev := -1
	for len(code) > 0 {
		if len(p.parts) >= maxConcatParts {
			return nil
		}
		x := code[0]
		var part formatPart
		switch x.op {
		case opLoad:
			switch x.b {
			case q.val:
				part.kind = formatValue
			case q.key:
				part.kind = formatKey
			case p.choice:
				part.kind = formatChoice
			default:
				return nil
			}
		case opConst:
			if len(code) > 1 && code[1].op == opReadPlace {
				var ok bool
				part.kind = formatColumn
				part.column, ok = column(code[:2], q.val, code[1].a)
				if !ok || x.a == prev {
					return nil
				}
				code = code[1:]
				x = code[0]
			} else {
				v := x.aux.(Value)
				if v.kind >= KindArray {
					return nil
				}
				part.text = v.String()
			}
		default:
			return nil
		}
		code = code[1:]
		if prev >= 0 {
			if len(code) == 0 || prev == x.a || !isConcat(code[0], prev, x.a) {
				return nil
			}
			x = code[0]
			code = code[1:]
		}
		prev = x.a
		p.parts = append(p.parts, part)
	}
	if prev != last.b {
		return nil
	}
	return &p
}

func (k key) hinted(row *array, hint *int) *Value {
	if v := k.at(row, *hint); v != nil {
		return v
	}
	i, ok := row.find(k)
	if !ok {
		return nil
	}
	*hint = i
	return &row.items[i].Value
}

func (p *formatLoop) run(f *frame, site *iterSite, it, dst, val, iterKey *Value, cost int64) bool {
	a, ok := it.data.(*array)
	if !ok || dst.kind != KindString || a.mayHaveRefs() {
		return false
	}
	r := f.r
	n := min(int64(len(a.items))-it.n, r.steps/cost)
	if n < 4 {
		return false
	}
	var target *Value
	if p.choice >= 0 {
		target = f.slots[p.choice].target()
		if target == dst || target == val || target == iterKey {
			return false
		}
	}
	var hints [maxConcatParts]int
	var parts [maxConcatParts]string
	flag := 0
	buf := &r.concatBuf
	if int64(len(dst.str())) > r.memory {
		return false
	}
	if buf.String() != dst.str() {
		buf.Reset()
		buf.WriteString(dst.str())
	}
	width := min(int64(16), 256/cost)
	if r.ctx == context.Background() || r.ctx == context.TODO() {
		width = 128
	}
	for n > 0 {
		count := min(width, n)
		items := a.items[it.n : it.n+count]
		used, bill := int64(0), int64(0)
		var last Value
	outer:
		for j := range items {
			pair := &items[j]
			val := pair.Value
			if val.kind > KindArray {
				break
			}
			var row *array
			if val.kind == KindArray {
				row = val.arr()
				if row.mayHaveRefs() {
					break
				}
			}
			var choice Value
			steps := cost
			if target != nil {
				if row == nil {
					break
				}
				x := p.predicate.hinted(row, &flag)
				if x == nil || x.kind >= KindArray {
					break
				}
				if x.Bool() {
					choice = p.yes
					steps -= 2
				} else {
					choice = p.no
					steps -= 3
				}
			}
			var length, charge int64
			for i := range p.parts {
				part := &p.parts[i]
				switch part.kind {
				case formatLiteral:
					parts[i] = part.text
				case formatKey:
					parts[i] = pair.Key.String()
				case formatValue:
					if row != nil {
						break outer
					}
					parts[i] = val.String()
				case formatChoice:
					parts[i] = choice.String()
				case formatColumn:
					if row == nil {
						break outer
					}
					x := part.column.hinted(row, &hints[i])
					if x == nil || x.kind >= KindArray {
						break outer
					}
					parts[i] = x.String()
				}
				length += int64(len(parts[i]))
				if i != 0 {
					charge += length
				}
			}
			total := int64(buf.Len()) + length
			if total > int64(int(^uint(0)>>1)) || charge > r.memory-total {
				break
			}
			if buf.Cap() == 0 && length > 0 {
				buf.Grow(int(min(4096, (length+4)*min(n, 128), r.memory)))
			}
			for i := range p.parts {
				buf.WriteString(parts[i])
			}
			r.memory -= charge + total
			val.share()
			last = choice
			bill += steps
			used++
		}
		if used > 0 {
			*dst = String(buf.String())
			if target != nil {
				*target = last
			}
			commitEach(f, site, it, val, iterKey, &items[used-1], used)
			r.step(bill)
		}
		if used != count {
			return false
		}
		n -= used
	}
	return it.n == int64(len(a.items))
}
