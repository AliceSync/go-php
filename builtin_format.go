package php

import (
	"math"
	"strconv"
	"strings"
)

func init() { builtins["sprintf"] = sprintfBuiltin }

// PHP uses byte widths and one-based argument selectors. Parse them here
// instead of passing an untrusted format string to a host formatter.
type phpFormat struct {
	r         *run
	s         string
	args      []Value
	pos, next int
}

func (p *phpFormat) peek() byte {
	if p.pos == len(p.s) {
		return 0
	}
	return p.s[p.pos]
}
func (p *phpFormat) take() byte {
	if p.pos >= len(p.s) {
		fail("ValueError", "incomplete format specifier")
	}
	c := p.s[p.pos]
	p.pos++
	return c
}
func (p *phpFormat) digits() int {
	var n int64
	for digit(p.peek()) {
		if p.pos&32767 == 32767 {
			p.r.poll()
		}
		n = n*10 + int64(p.take()-'0')
		if n > math.MaxInt32 {
			fail("ValueError", "format field too large")
		}
	}
	return int(n)
}
func (p *phpFormat) selector() int {
	if !digit(p.peek()) {
		return -1
	}
	from := p.pos
	n := p.digits()
	if p.peek() != '$' {
		p.pos = from
		return -1
	}
	p.pos++
	if n == 0 {
		fail("ValueError", "invalid argument index")
	}
	return n - 1
}
func (p *phpFormat) arg(i int) Value {
	if i < 0 {
		i = p.next
		p.next++
	}
	if i >= len(p.args) {
		fail("ArgumentCountError", "not enough arguments for format string")
	}
	return p.args[i]
}
func (p *phpFormat) size(precision bool) int {
	if p.peek() != '*' {
		return p.digits()
	}
	p.pos++
	v := p.arg(p.selector())
	if v.kind != KindInt || v.n > math.MaxInt32 || v.n < 0 && (!precision || v.n != -1) {
		fail("ValueError", "invalid width or precision")
	}
	return int(v.n)
}

func sprintfBuiltin(r *run, name string, a arguments) Value {
	if len(a.values) < 1 {
		fail("ArgumentCountError", "sprintf requires a format")
	}
	format := r.stringArg(a, 0)
	r.byteWork(len(format))
	p := phpFormat{r: r, s: format, args: a.values[1:]}
	var out strings.Builder
	// A bounded hint avoids repeated growth for short compound labels.
	// Still bill every output byte in field order, including on error.
	if n := len(format) + 8; n <= 128 && int64(n) <= r.memory && len(a.values) > 2 {
		out.Grow(n)
	}
	for p.pos < len(format) {
		i := r.indexString(format[p.pos:], "%")
		if i < 0 {
			r.writeText(&out, format[p.pos:])
			break
		}
		r.writeText(&out, format[p.pos:p.pos+i])
		p.pos += i + 1
		r.step(1)
		if p.peek() == '%' {
			p.pos++
			r.writeText(&out, "%")
			continue
		}
		p.field(&out)
	}
	return String(out.String())
}

func (p *phpFormat) field(out *strings.Builder) {
	id := p.selector()
	left, plus := false, false
	pad := byte(' ')
flags:
	for {
		if p.pos&32767 == 32767 {
			p.r.poll()
		}
		switch p.peek() {
		case '-':
			left = true
		case '+':
			plus = true
		case ' ':
		case '0':
			pad = '0'
		case '\'':
			p.pos++
			pad = p.take()
			continue
		default:
			break flags
		}
		p.pos++
	}
	width := p.size(false)
	precision := -2
	explicit := false
	if p.peek() == '.' {
		p.pos++
		explicit = digit(p.peek()) || p.peek() == '*'
		precision = p.size(true)
	}
	if p.peek() == 'l' {
		p.pos++
	}
	verb := p.take()
	if verb == '%' {
		p.r.writeText(out, "%")
		return
	}
	if precision == -1 && !strings.ContainsRune("gGhH", rune(verb)) {
		fail("ValueError", "negative precision unsupported")
	}
	if !strings.ContainsRune("scduoxXbeEfFgGhH", rune(verb)) {
		fail("ValueError", "unknown format specifier")
	}
	value := p.arg(id)
	p.r.stringWork(value)
	if verb != 's' {
		if value.kind == KindObject || value.kind == KindClosure {
			p.r.diagnose(DiagnosticNumericCast)
		} else if value.kind == KindFloat && strings.ContainsRune("cduoxXb", rune(verb)) {
			if x := value.Float(); !(x >= -0x1p63 && x < 0x1p63) {
				p.r.diagnose(DiagnosticNumericCast)
			}
		}
	}
	var result string
	signed := false
	switch verb {
	case 's':
		result = p.r.text(value)
		if precision >= 0 && precision < len(result) {
			result = result[:precision]
		}
	case 'c':
		p.r.alloc(1)
		out.WriteByte(byte(value.Int()))
		return
	case 'd':
		signed = true
		var buf [20]byte
		result = string(strconv.AppendInt(buf[:0], value.Int(), 10))
		if plus && result[0] != '-' {
			result = "+" + result
		}
		if left && pad == '0' {
			pad = ' '
		}
	case 'u':
		if left && pad == '0' {
			pad = ' '
		}
		var buf [20]byte
		result = string(strconv.AppendUint(buf[:0], uint64(value.Int()), 10))
	case 'o', 'x', 'X', 'b':
		if !explicit {
			base := 16
			if verb == 'o' {
				base = 8
			} else if verb == 'b' {
				base = 2
			}
			result = strconv.FormatUint(uint64(value.Int()), base)
			if verb == 'X' {
				result = strings.ToUpper(result)
			}
		}
	default:
		x := value.Float()
		if math.IsInf(x, 0) || math.IsNaN(x) {
			if math.IsNaN(x) {
				result = "NaN"
			} else if x < 0 {
				result = "-INF"
			} else {
				result = "INF"
			}
			// Special values skip width. With sign and zero padding
			// PHP replaces the leading byte even if there is no room.
			if plus && pad == '0' && !left && result[0] != '-' {
				result = "+" + result[1:]
			}
			width = 0
		} else {
			if precision == -2 {
				precision = 6
			}
			if precision > 53 {
				p.r.diagnose(DiagnosticFormatPrecision)
				precision = 53
			}
			result = formatPHPFloat(x, verb, precision)
			signed = true
			if plus && result[0] != '-' {
				result = "+" + result
			}
		}
	}
	fill := max(width-len(result), 0)
	p.r.alloc(fill)
	p.r.byteWork(fill)
	if left {
		p.r.writeText(out, result)
		p.r.padding(out, pad, fill)
		return
	}
	if signed && pad == '0' && len(result) > 0 && (result[0] == '-' || result[0] == '+') {
		p.r.writeText(out, result[:1])
		result = result[1:]
	}
	p.r.padding(out, pad, fill)
	p.r.writeText(out, result)
}

func formatPHPFloat(v float64, verb byte, precision int) string {
	switch verb {
	case 'F':
		verb = 'f'
	case 'h':
		verb = 'g'
	case 'H':
		verb = 'G'
	}
	if v == 0 && verb != 'g' && verb != 'G' {
		v = 0
	}
	// Dynamic precision -1 uses the shortest decimal representation,
	// switching to exponential form at 10^17 (Go switches at 10^6).
	if precision == -1 && math.Abs(v) >= 1e6 && math.Abs(v) < 1e17 {
		return strconv.FormatFloat(v, 'f', -1, 64)
	}
	s := strconv.FormatFloat(v, verb, precision, 64)
	i := strings.IndexAny(s, "eE")
	if i < 0 {
		return s
	}
	mant, exp := s[:i], s[i+1:]
	if len(exp) > 2 && exp[1] == '0' {
		exp = exp[:1] + exp[2:]
	}
	if (verb == 'g' || verb == 'G') && !strings.Contains(mant, ".") {
		mant += ".0"
	}
	return mant + s[i:i+1] + exp
}
