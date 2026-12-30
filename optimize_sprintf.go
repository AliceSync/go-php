package php

import (
	"strconv"
	"strings"
)

// Common fixed formats can be parsed once. Neither the candidate literal
// nor its position is a proof: compare the actual format bytes at each call.
type fixedSprintf struct {
	text           string
	fields         [8]fixedField
	count, literal int
}

type fixedField struct{ start, end, width, verb, pad, arg byte }

func (fn *function) planSprintf(pc int, site *callSite) {
	if len(site.args) < 2 || len(site.args) > 9 {
		return
	}
	src := site.args[0].src
	for i := pc - 1; i >= max(0, pc-32); i-- {
		x := &fn.code[i]
		if x.op == opConst && x.a == src {
			v := x.aux.(Value)
			if v.kind == KindString && v.Len() <= 160 {
				p := &fixedSprintf{text: v.str()}
				if p.parse(len(site.args) - 1) {
					site.fixedFormat = p
					site.builtin = p.render
				}
			}
			return
		}
	}
}

func (p *fixedSprintf) parse(argc int) bool {
	s := p.text
	p.literal = len(s)
	arg := 0
	for i := 0; i < len(s); {
		if s[i] != '%' {
			i++
			continue
		}
		if p.count == len(p.fields) {
			return false
		}
		start := i
		i++
		pad := byte(' ')
		if i < len(s) && s[i] == '0' {
			pad = '0'
		}
		width := 0
		for i < len(s) && digit(s[i]) {
			width = width*10 + int(s[i]-'0')
			if width > 128 {
				return false
			}
			i++
		}
		if i >= len(s) {
			return false
		}
		verb := s[i]
		switch verb {
		case 's', 'd', 'u':
			arg++
		case '%':
			if i != start+1 {
				return false
			}
		default:
			return false
		}
		i++
		p.fields[p.count] = fixedField{byte(start), byte(i), byte(width), verb, pad, byte(arg)}
		p.count++
		p.literal -= i - start
	}
	return arg == argc
}

// Layout is local to one invocation. Preparing a template neither runs
// conversions nor changes the budget, so a failed check can always fall back.
type formatLayout struct {
	numbers [8][20]byte
	sizes   [8]int
}

func (p *fixedSprintf) layout(a []Value, tmp *formatLayout, sub *stringOperand) int {
	if a[0].kind != KindString || a[0].str() != p.text {
		return -1
	}
	fields := p.fields[:p.count]
	total := p.literal
	for i, f := range fields {
		v := a[f.arg]
		n := 1
		switch f.verb {
		case 's':
			if sub != nil && f.arg == sub.arg {
				n = sub.size
				break
			}
			if v.kind != KindString || v.Len() >= 1024 {
				return -1
			}
			n = v.Len()
		case 'd', 'u':
			if v.kind != KindInt {
				return -1
			}
			if tmp == nil {
				if f.verb == 'd' && v.n < 0 {
					n = 1 + decimalWidth(-uint64(v.n))
				} else {
					n = decimalWidth(uint64(v.n))
				}
			} else if f.verb == 'd' {
				n = len(appendDecimal(tmp.numbers[i][:0], v.n))
			} else {
				n = len(strconv.AppendUint(tmp.numbers[i][:0], uint64(v.n), 10))
			}
		}
		// Larger fills enter padding's explicit cancellation checks.
		// Preserve their exact position and the partially billed fields.
		if int(f.width)-n > 32 {
			return -1
		}
		if tmp != nil {
			tmp.sizes[i] = n
		}
		total += max(n, int(f.width))
	}
	return total
}

func (p *fixedSprintf) render(r *run, name string, a arguments) Value {
	var tmp formatLayout
	total := p.layout(a.values, &tmp, nil)
	if total < 0 || r.memory < int64(total) || int(r.steps&255) <= p.count {
		return sprintfBuiltin(r, name, a)
	}
	r.steps -= int64(p.count)
	r.alloc(total)
	return p.write(r, a.values, &tmp, total, nil)
}

func (p *fixedSprintf) write(r *run, values []Value, tmp *formatLayout, total int, sub *stringOperand) Value {
	var out strings.Builder
	out.Grow(total)
	p.appendTo(r, &out, values, tmp, sub)
	return String(out.String())
}

func (p *fixedSprintf) appendTo(r *run, out *strings.Builder, values []Value, tmp *formatLayout, sub *stringOperand) {
	fields := p.fields[:p.count]
	cursor := 0
	for i, f := range fields {
		out.WriteString(p.text[cursor:f.start])
		cursor = int(f.end)
		n := tmp.sizes[i]
		start := 0
		if f.verb == 'd' && f.pad == '0' && tmp.numbers[i][0] == '-' {
			out.WriteByte('-')
			start++
		}
		if fill := int(f.width) - n; fill > 0 {
			r.padding(out, f.pad, fill)
		}
		switch f.verb {
		case '%':
			out.WriteByte('%')
		case 's':
			if sub != nil && f.arg == sub.arg {
				sub.write(r, out)
			} else {
				out.WriteString(values[f.arg].str())
			}
		default:
			out.Write(tmp.numbers[i][start:n])
		}
	}
	out.WriteString(p.text[cursor:])
}

// A single-use split/join or formatted number can write the last %s
// operand directly into the final output. Validate all fields first.
type stringOperand struct {
	decimal     *decimalLayout
	s, from, to string
	count, size int
	arg         byte
}

func (p *fixedSprintf) lastString(arg int) bool {
	for _, field := range p.fields[:p.count] {
		if int(field.arg) == arg {
			return field.verb == 's'
		}
	}
	return false
}

func (j *stringOperand) write(r *run, out *strings.Builder) {
	if j.decimal != nil {
		j.decimal.write(r, out)
		return
	}
	rest := j.s
	for i := 0; i < j.count; i++ {
		at := strings.Index(rest, j.from)
		out.WriteString(rest[:at])
		out.WriteString(j.to)
		rest = rest[at+len(j.from):]
	}
	out.WriteString(rest)
}

func (f *frame) formatOperand(code []instruction, sub *stringOperand, charge, steps int64, length bool) bool {
	last := &code[len(code)-1]
	site := code[len(code)-1-asInt(length)].aux.(*callSite)
	if length {
		steps++
		charge += 32
	}
	p, r := site.fixedFormat, f.r
	steps += int64(1 + p.count)
	if r.steps&255 <= steps {
		return false
	}
	var args [9]Value
	sub.arg = byte(len(site.args) - 1)
	for i, arg := range site.args[:sub.arg] {
		args[i] = f.slots[arg.src]
	}
	var tmp formatLayout
	measure := &tmp
	if length {
		measure = nil
	}
	total := p.layout(args[:len(site.args)], measure, sub)
	charge += int64(32*len(site.args) + total)
	if total < 0 || r.memory < charge {
		return false
	}
	r.steps -= steps
	r.memory -= charge
	for _, x := range code[:len(code)-1] {
		f.slots[x.a] = Null()
	}
	if length {
		f.slots[last.a] = Int(int64(total))
	} else {
		f.slots[last.a] = p.write(r, args[:len(site.args)], &tmp, total, sub)
	}
	f.line = last.line
	return true
}

// The formatted bytes have no observer. Keep the data-dependent checks
// and both argument charges, then consume strlen without a temporary.
func (f *frame) formatLength(site *callSite, code []instruction) bool {
	p, r := site.fixedFormat, f.r
	if len(code) < 2 || int(r.steps&255) <= p.count+1 {
		return false
	}
	var args [9]Value
	for i, arg := range site.args {
		args[i] = f.slots[arg.src]
	}
	total := p.layout(args[:len(site.args)], nil, nil)
	charge := int64(32*(len(site.args)+1) + total)
	if total < 0 || r.memory < charge {
		return false
	}
	r.memory -= charge
	r.steps -= int64(p.count + 1)
	f.slots[code[0].a] = Null()
	f.slots[code[1].a] = Int(int64(total))
	f.line = code[1].line
	return true
}

// Avoid constructing a private number_format result. Keep conversions,
// long fields, explicit padding polls and exceptional inputs on their
// original path. All measured strings here are below byteWork's cutoff.
func (f *frame) numberSequence(site *callSite, code []instruction) int {
	args := site.args
	v := f.slots[args[0].src]
	if v.kind != KindInt && (v.kind != KindFloat || !(v.dbl() >= -1e18 && v.dbl() <= 1e18)) {
		return 0
	}
	var places int64
	if len(args) > 1 {
		p := f.slots[args[1].src]
		if p.kind != KindInt || p.n < -19 || p.n > 32 {
			return 0
		}
		places = p.n
	}
	seps := [2]string{".", ","}
	for i := 2; i < len(args); i++ {
		s := f.slots[args[i].src]
		if !s.IsNull() {
			if s.kind != KindString || s.Len() > 128 {
				return 0
			}
			seps[i-2] = s.str()
		}
	}
	length := site.pair == pairNumberLength || code[1].aux.(*callSite).pair == pairFormatLength
	var buf [64]byte
	scratch := buf[:]
	if length && v.kind == KindInt {
		scratch = nil
	}
	n := formatDecimal(v, places, seps[0], seps[1], scratch)
	charge := int64(32*len(args) + n.size)
	if n.size >= 1024 || f.r.memory < charge {
		return 0
	}
	if site.pair == pairNumberLength {
		if f.r.memory < charge+32 {
			return 0
		}
		f.r.memory -= charge + 32
		f.r.steps--
		f.slots[code[0].a] = Null()
		f.slots[code[1].a] = Int(int64(n.size))
		f.line = code[1].line
		return 1
	}
	last := 1 + asInt(length)
	sub := stringOperand{decimal: &n, size: n.size}
	if last < len(code) && f.formatOperand(code[:last+1], &sub, charge, 0, length) {
		return last
	}
	return 0
}
