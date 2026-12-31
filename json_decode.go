package php

import (
	"math"
	"strconv"
	"strings"
	"unicode/utf16"
	"unicode/utf8"
)

// Decode directly into ordered PHP containers. Converting through a Go map
// would lose insertion order, duplicate positions and numeric key spelling.
type jsonReader struct {
	r               *run
	s               string
	i, maxDepth     int
	flags           int64
	assoc, validate bool
	keys            [16]Value
	words           [8]Value
	widths          [8]uint8
}

func (p *jsonReader) end() bool {
	return p.i == len(p.s) || p.s[p.i] <= ' ' && p.space()
}

func (p *jsonReader) space() bool {
	for p.i < len(p.s) {
		switch p.s[p.i] {
		case ' ', '\t', '\n', '\r':
			p.i++
			if p.i&32767 == 0 {
				p.r.poll()
			}
		default:
			return false
		}
	}
	return true
}
func (p *jsonReader) unexpected() jsonCode {
	if p.i < len(p.s) {
		// PHP scans the unexpected token before reporting a grammar
		// error. Preserve a malformed string's more specific error.
		if p.s[p.i] == '"' {
			p.validate = true
			if _, code := p.quoted(false); code != jsonOK {
				return code
			}
			return jsonSyntax
		}
		if p.s[p.i] < 0x20 {
			return jsonControl
		}
		if p.s[p.i] >= 0x80 {
			if _, n := utf8.DecodeRuneInString(p.s[p.i:]); n == 1 {
				return jsonUTF8
			}
		}
	}
	return jsonSyntax
}

func (p *jsonReader) value(depth int) (Value, jsonCode) {
	p.r.step(1)
	if p.end() {
		return Null(), jsonSyntax
	}
	switch p.s[p.i] {
	case '[', '{':
		if depth+1 >= p.maxDepth {
			return Null(), jsonDepthError
		}
		if int(p.r.jsonNesting)+depth >= maxJSONNesting {
			limit("JSON nesting limit exceeded")
		}
		return p.container(depth+1, p.s[p.i] == '{')
	case '"':
		s, code := p.quoted(false)
		if code != jsonOK || p.validate {
			return Null(), code
		}
		if len(p.s) > 1024 && len(s) <= 64 {
			return p.shortString(s, p.words[:]), jsonOK
		}
		return String(s), jsonOK
	case 'n':
		if strings.HasPrefix(p.s[p.i:], "null") {
			p.i += 4
			return Null(), jsonOK
		}
	case 't':
		if strings.HasPrefix(p.s[p.i:], "true") {
			p.i += 4
			return Bool(true), jsonOK
		}
	case 'f':
		if strings.HasPrefix(p.s[p.i:], "false") {
			p.i += 5
			return Bool(false), jsonOK
		}
	default:
		if p.s[p.i] == '-' || digit(p.s[p.i]) {
			return p.number()
		}
	}
	return Null(), p.unexpected()
}

func (p *jsonReader) key(name string) Value {
	if len(name) > 64 {
		if len(name) < len(p.s)/4 {
			name = strings.Clone(name)
		}
		return String(name)
	}
	return p.shortString(name, p.keys[:])
}

// Reuse only byte-identical short strings from the current document.
// A collision replaces the entry. Each occurrence is billed by quoted,
// and the string is detached from a large input before publication.
func (p *jsonReader) shortString(name string, cache []Value) Value {
	index := 0
	if name != "" {
		index = (len(name)*7 + int(name[0])*5 + int(name[len(name)-1])) & (len(cache) - 1)
	}
	k := cache[index]
	if k.kind == KindString && k.str() == name {
		return k
	}
	if len(p.s) > 1024 {
		name = strings.Clone(name)
	}
	k = String(name)
	cache[index] = k
	return k
}

// For a sequence of similarly shaped records, reserve the previous
// width. A short, flat first record can also supply a capacity hint.
// Reserve only within both limits, and prepay for every reserved slot.
func (p *jsonReader) capacity(depth int, object bool) int {
	s := p.s[p.i:]
	if len(s) == 0 || s[0] == ']' || s[0] == '}' || s[0] == '{' || s[0] == '[' {
		return 0
	}
	width := 0
	if object && depth < len(p.widths) {
		width = int(p.widths[depth])
	}
	if width == 0 {
		bound := 192
		if !object && (digit(s[0]) || s[0] == '-' || s[0] == 'n' || s[0] == 't' || s[0] == 'f') {
			bound = 8192
		}
		quoted := false
		width = 1
		for i := 0; i < min(len(s), bound); i++ {
			c := s[i]
			if c == '"' {
				quoted = !quoted
				continue
			}
			if c == '\\' {
				return 0
			}
			if quoted {
				continue
			}
			switch c {
			case '[', '{':
				return 0
			case ',':
				width++
				if object && width > inlinePairs {
					return 0
				}
			case ']', '}':
				if width > p.r.vm.limits.MaxArray || int64(width*128) > p.r.memory {
					return 0
				}
				return width
			}
		}
		return 0
	}
	if width > p.r.vm.limits.MaxArray || int64(width*128) > p.r.memory {
		return 0
	}
	return width
}

func (p *jsonReader) container(depth int, object bool) (Value, jsonCode) {
	p.i++
	closeByte, wrong := byte(']'), byte('}')
	if object {
		closeByte, wrong = wrong, closeByte
	}
	if p.end() {
		return Null(), jsonSyntax
	}
	var v Value
	reserved := 0
	if !p.validate {
		asObject := object && !p.assoc
		if asObject {
			p.r.alloc(192)
		} else {
			p.r.entries(0)
		}
		reserved = p.capacity(depth, object)
		p.r.alloc(reserved * 128)
		if asObject {
			v = Value{kind: KindObject, data: newObject(p.r.vm.id, builtinClasses["stdclass"], reserved)}
		} else {
			v = makeArray(reserved)
		}
	}
	if p.s[p.i] == closeByte {
		p.i++
		return v, jsonOK
	}
	if p.s[p.i] == wrong {
		return Null(), jsonMismatch
	}
	if !object && !p.r.vm.noFast && (reserved >= 8 || p.validate && len(p.s)-p.i >= 16) {
		c := p.s[p.i]
		if (digit(c) || c == '-' || c == 'n' || c == 't' || c == 'f') && p.scalarList(v, reserved) {
			return v, jsonOK
		}
	}
	for {
		var name string
		if object {
			if p.end() || p.s[p.i] != '"' {
				return Null(), p.unexpected()
			}
			var code jsonCode
			name, code = p.quoted(true)
			if code != jsonOK {
				return Null(), code
			}
			if p.end() || p.s[p.i] != ':' {
				return Null(), p.unexpected()
			}
			p.i++
		}
		child, code := p.value(depth)
		if code != jsonOK {
			return Null(), code
		}
		if !p.validate {
			switch {
			case !object:
				a := v.arr()
				if n := len(a.items); n < reserved {
					// Only a new list with prepaid storage and no aliases.
					a.items = a.items[:n+1]
					a.items[n].Key = Int(int64(n))
					a.items[n].Value = child
					a.next, a.hasInt = int64(n+1), true
				} else {
					p.r.newEntry(a)
					a.append(child)
				}
			case p.assoc:
				a := v.arr()
				src := p.key(name)
				k := mustKey(src)
				if pos, ok := a.find(k); ok {
					a.items[pos].Value = child
				} else {
					if len(a.items) >= reserved {
						p.r.newEntry(a)
					}
					a.insertKey(k, src, child)
				}
			default:
				if len(name) > 0 && name[0] == 0 {
					return Null(), jsonProperty
				}
				o := v.obj()
				if cell := o.slot(name); cell != nil {
					*cell = child
				} else {
					if len(o.order) >= p.r.vm.limits.MaxArray {
						p.r.arrayLimit("JSON object size exceeded", int64(len(o.order)), 1)
					}
					if len(o.order) >= reserved {
						p.r.alloc(128)
					}
					o.addSlot(p.key(name).str(), child)
				}
			}
		}
		if p.end() {
			return Null(), jsonSyntax
		}
		switch p.s[p.i] {
		case closeByte:
			if object && !p.validate && depth < len(p.widths) {
				var n int
				if p.assoc {
					n = v.Len()
				} else {
					n = len(v.obj().order)
				}
				if n <= inlinePairs {
					p.widths[depth] = uint8(n)
				} else {
					p.widths[depth] = 0
				}
			}
			p.i++
			return v, jsonOK
		case wrong:
			return Null(), jsonMismatch
		case ',':
			p.i++
		default:
			return Null(), p.unexpected()
		}
	}
}

// Recognize a prefix of an unspaced list. The delimiter is part of the
// proof. Stop with p.i still at the original position on a mismatch,
// including incomplete numbers, leading zeroes and trailing commas.
// Only the ordinary reader can allocate more slots or report JSON errors.
func (p *jsonReader) scalarList(v Value, reserved int) bool {
	var a *array
	if !p.validate {
		a = v.arr()
	}
	s := p.s
	for p.i < len(s) && (a == nil || len(a.items) < reserved) {
		i := p.i
		var x Value
		var end int
		switch s[i] {
		case 'n':
			if !strings.HasPrefix(s[i:], "null") {
				return false
			}
			end = i + 4
		case 't':
			if !strings.HasPrefix(s[i:], "true") {
				return false
			}
			x, end = Bool(true), i+4
		case 'f':
			if !strings.HasPrefix(s[i:], "false") {
				return false
			}
			x, end = Bool(false), i+5
		default:
			start := i
			if s[i] == '-' {
				start++
			}
			if start >= len(s) || !digit(s[start]) {
				return false
			}
			n, j := jsonDigits(s, start)
			if j-start == 18 && j < len(s) && digit(s[j]) {
				d := int64(s[j] - '0')
				if n > math.MaxInt64/10 || n == math.MaxInt64/10 && d > math.MaxInt64%10 {
					return false
				}
				n = n*10 + d
				j++
			}
			if start != i {
				n = -n
			}
			x, end = Int(n), j
		}
		if end == len(s) || s[end] != ',' && s[end] != ']' {
			return false
		}
		// Charge the same step as value(), before publishing this item.
		if p.r.steps&255 == 0 {
			p.r.step(1)
		} else {
			p.r.steps--
		}
		if a != nil {
			pos := len(a.items)
			a.items = a.items[:pos+1]
			a.items[pos].Key = Int(int64(pos))
			a.items[pos].Value = x
			a.next, a.hasInt = int64(pos+1), true
		}
		p.i = end + 1
		if s[end] == ']' {
			return true
		}
	}
	return false
}

// The input begins with a digit. A leading zero is a complete integer
// part. A prefix of at most 18 decimal digits always fits in int64.
func jsonDigits(s string, start int) (int64, int) {
	n := int64(s[start] - '0')
	i := start + 1
	if n != 0 {
		for i < len(s) && i-start < 18 && digit(s[i]) {
			n = n*10 + int64(s[i]-'0')
			i++
		}
	}
	return n, i
}

func (p *jsonReader) digits() bool {
	start := p.i
	for p.i < len(p.s) && digit(p.s[p.i]) {
		p.i++
		if p.i&32767 == 0 {
			p.r.poll()
		}
	}
	return p.i != start
}
func (p *jsonReader) number() (Value, jsonCode) {
	start := p.i
	s := p.s
	if s[p.i] == '-' {
		p.i++
		if p.i == len(s) {
			return Null(), jsonSyntax
		}
	}
	// Parse up to 18 digits while checking syntax. Larger integers and
	// fractions use the complete token and the usual range checks.
	from := p.i
	if !digit(s[from]) {
		return Null(), jsonSyntax
	}
	var small int64
	small, p.i = jsonDigits(s, from)
	if p.i-from == 18 {
		p.digits()
	}
	// PHP consumes the longest complete numeric token. Leave a dangling
	// fraction or exponent for the enclosing parser. An object can reject
	// its property name before it sees that trailing syntax error.
	integer := true
	if p.i < len(s) && s[p.i] == '.' {
		p.i++
		if p.digits() {
			integer = false
		} else {
			p.i--
		}
	}
	if p.i < len(s) && (s[p.i] == 'e' || s[p.i] == 'E') {
		exp := p.i
		p.i++
		if p.i < len(s) && (s[p.i] == '+' || s[p.i] == '-') {
			p.i++
		}
		if p.digits() {
			integer = false
		} else {
			p.i = exp
		}
	}
	if p.validate {
		return Null(), jsonOK
	}
	raw := s[start:p.i]
	if integer {
		if p.i-from <= 18 {
			if start != from {
				small = -small
			}
			return Int(small), jsonOK
		}
		if p.i-from == 19 {
			if n, ok := decimalInteger(s[from:p.i], start != from); ok {
				return Int(n), jsonOK
			}
		}
		if p.flags&jsonBigIntAsString != 0 {
			return String(p.detach(raw)), jsonOK
		}
	}
	// Decimal grammar was checked above. Range errors deliberately yield
	// an infinity or signed zero, as in PHP, not a syntax error.
	if len(raw) > 1024 {
		p.r.alloc(len(raw))
	}
	if len(raw) > decimalDigits {
		return Float(longDecimal(raw)), jsonOK
	}
	n, _ := strconv.ParseFloat(raw, 64)
	return Float(n), jsonOK
}

func (p *jsonReader) detach(s string) string {
	p.r.alloc(len(s) + 16)
	if len(p.s) > 1024 && len(s) < len(p.s)/4 {
		return strings.Clone(s)
	}
	return s
}

func (p *jsonReader) quoted(key bool) (string, jsonCode) {
	p.i++
	start := p.i
	// Short keys and ASCII values usually end within a few bytes.
	// Leave the full decoder at the first byte requiring special handling.
	limit := start + min(len(p.s)-start, 24)
	for p.i < limit {
		c := p.s[p.i]
		if c == '"' {
			text := p.s[start:p.i]
			p.i++
			if p.validate {
				return "", jsonOK
			}
			p.r.alloc(len(text) + 16)
			return text, jsonOK
		}
		if jsonASCII[c]&jsonSpecial != 0 {
			break
		}
		p.i++
	}
	b := jsonBuffer{r: p.r}
	mask := byte(jsonSpecial)
	next := p.i + min(len(p.s)-p.i, stringWindow)
	for p.i < len(p.s) {
		if p.i >= next {
			p.r.poll()
			next = p.i + min(len(p.s)-p.i, stringWindow)
			mask = jsonSpecial
		}
		c := p.s[p.i]
		if jsonASCII[c]&jsonSpecial == 0 {
			n := plainJSON(p.s[p.i:], mask)
			mask = scannedJSON(mask, n)
			p.i += n
			continue
		}
		if c == '"' {
			tail := p.s[start:p.i]
			p.i++
			if p.validate {
				return "", jsonOK
			}
			if b.out.Len() == 0 {
				if key || len(tail) <= 64 {
					p.r.alloc(len(tail) + 16)
					return tail, jsonOK
				}
				return p.detach(tail), jsonOK
			}
			p.r.alloc(16)
			b.write(tail)
			return b.out.String(), jsonOK
		}
		if c < 0x20 {
			return "", jsonControl
		}
		var replacement rune
		pos := p.i
		if c == '\\' {
			p.i++
			var code jsonCode
			replacement, code = p.escape()
			if code != jsonOK {
				return "", code
			}
		} else {
			if n := unicodeJSON(p.s[p.i:], mask); n > 0 {
				mask = scannedJSON(mask, n)
				p.i += n
				continue
			}
			p.i++
			// Decoding consumes one bad byte per replacement, even a
			// truncated multibyte prefix. Substitution wins over ignore.
			if p.flags&jsonSubstituteUTF8 != 0 {
				replacement = utf8.RuneError
			} else if p.flags&jsonIgnoreUTF8 != 0 {
				replacement = -1
			} else {
				return "", jsonUTF8
			}
		}
		if !p.validate {
			if b.out.Len() == 0 && b.credit == 0 && len(p.s)-start >= 128 && (pos > start || replacement >= 0) {
				if size := p.escapeHint(start, pos); size >= 128 {
					b.reserve(size)
				}
			}
			if pos > start {
				b.write(p.s[start:pos])
			}
			if replacement >= 0 {
				if replacement < utf8.RuneSelf {
					b.byte(byte(replacement))
				} else {
					b.charge(utf8.RuneLen(replacement))
					b.out.WriteRune(replacement)
				}
			}
		}
		if len(p.s)-p.i >= 2 && p.s[p.i] == '\\' {
			if jsonUnescape[p.s[p.i+1]] != 0 {
				p.escapedRun(&b)
			} else if p.s[p.i+1] == 'u' {
				if code := p.unicodeRun(&b); code != jsonOK {
					return "", code
				}
			}
		}
		start = p.i
	}
	return "", jsonControl
}

// Estimate the first reservation only. For nested strings an escaped quote
// can shorten the estimate. reserve and charge enforce the budget separately.
func (p *jsonReader) escapeHint(start, pos int) int {
	const limit = 128 << 10
	raw := p.s[start : start+min(len(p.s)-start, limit)]
	if start != 1 {
		if i := strings.IndexByte(raw, '"'); i >= 0 {
			raw = raw[:i]
		}
	} else if len(raw) == len(p.s)-start && strings.HasSuffix(raw, `"`) {
		raw = raw[:len(raw)-1]
	}
	size := len(raw)
	if size >= 1024 && strings.HasPrefix(p.s[pos:], `\u`) {
		// Six input bytes shrink to at most three per Unicode escape.
		// Byte counts also include literals, so keep at least half.
		escapes := min(strings.Count(raw, `\`), strings.Count(raw, "u"))
		size -= min(size/2, escapes*3)
	}
	return size
}

// An invalid nibble sets bit 16, which stays above all valid bits
// when shifted into any of the four positions. Check just the result.
var jsonHexValue = func() (table [256]uint32) {
	for i := range table {
		if h := hexDigit(byte(i)); h < 16 {
			table[i] = uint32(h)
		} else {
			table[i] = 1 << 16
		}
	}
	return
}()

func jsonHex4(raw string) rune {
	_ = raw[3]
	v := jsonHexValue[raw[0]]<<12 | jsonHexValue[raw[1]]<<8 | jsonHexValue[raw[2]]<<4 | jsonHexValue[raw[3]]
	if v > 0xffff {
		return -1
	}
	return rune(v)
}

// Parse after the u of a Unicode escape. Consume both halves of a pair.
func jsonUnicode(raw string) (rune, int, jsonCode) {
	if len(raw) < 4 {
		return 0, 0, jsonSyntax
	}
	first := jsonHex4(raw)
	if first < 0 {
		return 0, 0, jsonSyntax
	}
	if !utf16.IsSurrogate(first) {
		return first, 4, jsonOK
	}
	return jsonSurrogate(first, raw)
}

// first is a surrogate. A success has consumed all ten bytes of raw
// starting at its four digits, including the second escape.
func jsonSurrogate(first rune, raw string) (rune, int, jsonCode) {
	if first >= 0xdc00 || len(raw) < 10 || raw[4] != '\\' || raw[5] != 'u' {
		return 0, 0, jsonUTF16
	}
	second := jsonHex4(raw[6:10])
	if second < 0xdc00 || second > 0xdfff {
		return 0, 0, jsonUTF16
	}
	return utf16.DecodeRune(first, second), 10, jsonOK
}

func (p *jsonReader) escape() (rune, jsonCode) {
	if p.i == len(p.s) {
		return 0, jsonSyntax
	}
	c := p.s[p.i]
	p.i++
	if b := jsonUnescape[c]; b != 0 {
		return rune(b), jsonOK
	}
	if c != 'u' {
		return 0, jsonSyntax
	}
	v, n, code := jsonUnicode(p.s[p.i:])
	p.i += n
	return v, code
}

func (p *jsonReader) escapedRun(b *jsonBuffer) {
	var buf [256]byte
	s := p.s[p.i:]
	s = s[:min(len(s), 2*len(buf))]
	i := 0
	for len(s) >= 8 && s[0] == '\\' && s[2] == '\\' && s[4] == '\\' && s[6] == '\\' {
		a, b, c, d := jsonUnescape[s[1]], jsonUnescape[s[3]], jsonUnescape[s[5]], jsonUnescape[s[7]]
		if a == 0 || b == 0 || c == 0 || d == 0 {
			break
		}
		if !p.validate {
			part := buf[i : i+4]
			part[0], part[1], part[2], part[3] = a, b, c, d
		}
		s = s[8:]
		i += 4
	}
	for len(s) >= 2 && s[0] == '\\' {
		c := jsonUnescape[s[1]]
		if c == 0 {
			break
		}
		buf[i] = c
		i++
		s = s[2:]
	}
	p.i += 2 * i
	if !p.validate {
		b.bytes(buf[:i])
	}
}

// Use the same escape parser for surrogates and malformed input. Bound
// the run even in validation mode so the outer loop can poll for timeout.
func (p *jsonReader) unicodeRun(b *jsonBuffer) jsonCode {
	var block [256]byte
	n := 0
	s := p.s[p.i:]
	for range 64 {
		if len(s) < 2 {
			break
		}
		if s[0] != '\\' {
			if jsonASCII[s[0]]&jsonSpecial != 0 {
				break
			}
			if !p.validate {
				block[n] = s[0]
				n++
			}
			s = s[1:]
			continue
		}
		if s[1] != 'u' {
			break
		}
		if len(s) < 6 {
			return jsonSyntax
		}
		c := jsonHex4(s[2:6])
		if c < 0 {
			return jsonSyntax
		}
		if utf16.IsSurrogate(c) {
			var code jsonCode
			c, _, code = jsonSurrogate(c, s[2:])
			if code != jsonOK {
				return code
			}
			s = s[12:]
		} else {
			s = s[6:]
		}
		if !p.validate {
			// Most escaped CJK text uses a single three-byte UTF-8
			// sequence. Paired surrogates have already become one
			// supplementary rune and go through the standard encoder.
			if c >= 0x800 && c < 0x10000 {
				dst := block[n : n+3]
				dst[0] = 0xe0 | byte(c>>12)
				dst[1] = 0x80 | byte(c>>6)&63
				dst[2] = 0x80 | byte(c)&63
				n += 3
			} else {
				n += utf8.EncodeRune(block[n:], c)
			}
		}
	}
	p.i = len(p.s) - len(s)
	if n != 0 {
		b.bytes(block[:n])
	}
	return jsonOK
}
