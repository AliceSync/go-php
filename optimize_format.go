package php

// A single left-associated .= expression over the current key, value,
// literal bytes or scalar columns. A guard can skip a row. An optional
// local can hold a literal choice or an integer expression over that row.
// No user conversion runs inside the builder. Commit a prefix on any
// guard failure, then continue in PHP.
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
	parts      []formatPart
	filter     *rowFilter
	projection rowExpr
	choice     int
	predicate  key
	yes, no    Value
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
	if filter := planFilter(code, pc, q.key, q.val); filter != nil {
		p.filter = filter
		code = code[filter.body-pc:]
		pc = filter.body
	}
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
	} else {
		for i, set := range code {
			if set.op != opMove {
				continue
			}
			p.projection = rowExpression(code[:i], q.val, set.b)
			if p.projection == nil || set.a == q.val || set.a == q.key || set.a == q.dst {
				return nil
			}
			p.choice = set.a
			code = code[i+1:]
			break
		}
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
	n := min(int64(len(a.items))-it.n, r.loopBudget()/cost)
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
	var calculated rowHints
	var filterHints [2]int
	var scratch [512]byte
	flag := 0
	buf := &r.concatBuf
	if int64(len(dst.str())) > r.memory {
		return false
	}
	// Delay copying a nonempty prefix until at least one row matches.
	var prefix string
	if buf.String() != dst.str() {
		buf.Reset()
		prefix = dst.str()
	}
	width := min(int64(16), 256/cost)
	if !r.mustPoll() {
		width = 128
	}
	for n > 0 {
		count := min(width, n)
		items := a.items[it.n : it.n+count]
		used, bill := int64(0), int64(0)
		var last Value
		wrote := false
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
			if filter := p.filter; filter != nil {
				if row == nil {
					break
				}
				skip, short, ok := filter.skip(row, &filterHints)
				if !ok {
					break
				}
				if skip {
					bill += filter.cost - short
					val.share()
					used++
					continue
				}
				steps -= 1 + short
			}
			if p.projection != nil {
				x, ok := p.projection.eval(val, &calculated)
				if !ok {
					break
				}
				choice = Int(x)
			} else if target != nil {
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
			// A short line stays on the stack. For a longer line leave the
			// current row to normal concatenation without publishing a prefix.
			line := scratch[:0]
			var charge int64
			for i := range p.parts {
				part := &p.parts[i]
				var item Value
				switch part.kind {
				case formatKey:
					item = pair.Key
				case formatValue:
					if row != nil {
						break outer
					}
					item = val
				case formatChoice:
					item = choice
				case formatColumn:
					if row == nil {
						break outer
					}
					x := part.column.hinted(row, &hints[i])
					if x == nil || x.kind >= KindArray {
						break outer
					}
					item = *x
				}
				if item.kind == KindInt {
					if cap(line)-len(line) < 20 {
						break outer
					}
					line = appendDecimal(line, item.n)
				} else {
					s := part.text
					if part.kind != formatLiteral {
						s = item.String()
					}
					if len(s) > cap(line)-len(line) {
						break outer
					}
					if len(s) == 1 {
						line = append(line, s[0])
					} else {
						line = append(line, s...)
					}
				}
				if i != 0 {
					charge += int64(len(line))
				}
			}
			length := int64(len(line))
			total := int64(buf.Len()+len(prefix)) + length
			if total > int64(int(^uint(0)>>1)) || charge > r.memory-total {
				break
			}
			if buf.Cap() == 0 && total > 0 {
				estimate := min(n, 128)
				if p.filter != nil {
					estimate = min(estimate, 16)
				}
				buf.Grow(int(min(4096, int64(len(prefix))+(length+4)*estimate, r.memory)))
				if len(prefix) != 0 {
					buf.WriteString(prefix)
					prefix = ""
				}
			}
			buf.Write(line)
			r.memory -= charge + total
			val.share()
			last, wrote = choice, true
			bill += steps
			used++
		}
		if used > 0 {
			if wrote {
				*dst = String(buf.String())
				if target != nil {
					*target = last
				}
			}
			commitEach(f, site, it, val, iterKey, &items[used-1], used)
			r.commitLoop(bill)
		}
		if used != count {
			return false
		}
		n -= used
	}
	return it.n == int64(len(a.items))
}
