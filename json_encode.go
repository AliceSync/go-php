package php

import (
	"bytes"
	"encoding/binary"
	"math"
	"strconv"
	"strings"
	"unicode/utf16"
	"unicode/utf8"
)

type jsonBuffer struct {
	r      *run
	out    strings.Builder
	credit int // bytes already charged for a reservation, not yet emitted
}
type jsonWriter struct {
	jsonBuffer
	flags    int64
	maxDepth int
	err      jsonCode
	partial  bool
	mask     byte
}

type jsonPath struct {
	parent *jsonPath
	data   any // *array or *object, never user-defined Go values
}

func (r *run) jsonEncode(v Value, flags int64, depth int) Value {
	w := jsonWriter{jsonBuffer: jsonBuffer{r: r}, flags: flags, maxDepth: depth, partial: flags&jsonPartial != 0}
	w.mask = byte(jsonSpecial | w.flags&(jsonHexTag|jsonHexAmp|jsonHexApos))
	if w.flags&jsonUnescapedSlashes == 0 {
		w.mask |= jsonUnescapedSlashes
	}
	if w.flags&jsonUnescapedLines == 0 {
		w.mask |= jsonEscapeLines
	}
	// Keep speculative storage small and within the remaining budget.
	// Reservations are charged immediately, even on malformed input.
	switch v.kind {
	case KindString:
		s := v.str()
		size := min(len(s), 128<<10)
		if size >= 256 && flags&jsonUnescapedUnicode == 0 && s[0] >= utf8.RuneSelf {
			// Default encoding expands CJK and supplemental characters
			// by 2x to 3x. Sample at most 128 bytes before reserving.
			high := 0
			for i := range 128 {
				high += int(s[i] >> 7)
			}
			if high >= 96 {
				size = min(size*3, 128<<10)
			}
		}
		w.reserve(size + 2)
	case KindArray:
		if v.arr().packed() {
			if v.Len() > 0 && v.arr().items[0].Value.kind == KindInt {
				w.reserve(min(v.Len(), 1024)*3 + 2)
			} else {
				w.reserve(min(v.Len(), 256)*4 + 2)
			}
		} else {
			w.reserve(min(v.Len(), 256)*16 + 2)
		}
	case KindObject:
		w.reserve(min(len(v.obj().order), 128)*16 + 2)
	}
	throw := flags&jsonThrow != 0 && !w.partial
	if !throw {
		// A serializer can itself call a JSON function, or throw. PHP
		// records the outer encoder's last error when it unwinds.
		defer func() { r.vm.jsonError = w.err }()
	}
	w.value(v, 0, nil)
	if throw {
		r.finishJSON(w.err, true)
	}
	if w.err != jsonOK && !w.partial {
		return Bool(false)
	}
	return String(w.out.String())
}

// Charge before each output fragment, including expansion, indentation
// and replacements. A failed JSON operation cannot undo consumed budget.
func (w *jsonBuffer) reserve(n int) {
	if n <= w.out.Cap()-w.out.Len() || int64(n-w.credit) > w.r.memory {
		return
	}
	w.r.alloc(n - w.credit)
	w.credit = n
	w.out.Grow(n)
}

func (w *jsonBuffer) charge(n int) {
	w.credit -= n
	if w.credit < 0 {
		w.r.alloc(-w.credit)
		w.credit = 0
	}
}

func (w *jsonBuffer) byte(c byte) {
	w.charge(1)
	w.out.WriteByte(c)
}
func (w *jsonBuffer) write(s string) {
	w.charge(len(s))
	w.out.WriteString(s)
}
func (w *jsonBuffer) bytes(s []byte) {
	w.charge(len(s))
	w.out.Write(s)
}
func (w *jsonWriter) indent(depth int) {
	w.charge(1 + 4*depth)
	w.out.WriteByte('\n')
	for range depth {
		w.out.WriteString("    ")
	}
}

func (w *jsonWriter) value(v Value, depth int, path *jsonPath) bool {
	w.r.step(1)
	switch v.kind {
	case KindNull:
		w.write("null")
	case KindBool:
		if v.Bool() {
			w.write("true")
		} else {
			w.write("false")
		}
	case KindInt:
		w.integer(v.n)
	case KindFloat:
		w.number(v.dbl())
	case KindString:
		s := v.str()
		w.r.byteWork(len(s))
		if w.flags&jsonNumericCheck != 0 {
			if len(s) > 1024 {
				w.r.alloc(len(s))
			}
			if n, ok := numeric(s, false); ok {
				if n.kind == KindInt {
					w.integer(n.n)
					return true
				}
				if !math.IsInf(n.dbl(), 0) && !math.IsNaN(n.dbl()) {
					w.number(n.dbl())
					return true
				}
			}
		}
		return w.quoted(s, false)
	case KindObject, KindArray, KindClosure:
		return w.container(v, depth, path)
	default:
		w.err = jsonUnsupported
		w.write("null")
		return w.partial
	}
	return true
}

func (w *jsonWriter) integer(n int64) {
	if uint64(n) < 10 {
		w.byte('0' + byte(n))
		return
	}
	if uint64(n) < 100 {
		w.charge(2)
		w.out.WriteByte('0' + byte(n/10))
		w.out.WriteByte('0' + byte(n%10))
		return
	}
	var buf [20]byte
	w.bytes(appendDecimal(buf[:0], n))
}

func (w *jsonWriter) number(n float64) {
	if math.IsInf(n, 0) || math.IsNaN(n) {
		w.err = jsonNonFinite
		w.byte('0')
		return
	}
	// PHP's default serialize_precision=-1 uses a shortest round trip,
	// but changes to scientific notation at exponents -5 and +17.
	var buf [32]byte
	if a := math.Abs(n); a != 0 && (a < 1e-4 || a >= 1e17) {
		v := strconv.AppendFloat(buf[:0], n, 'e', -1, 64)
		i := bytes.IndexByte(v, 'e')
		w.bytes(v[:i])
		if bytes.IndexByte(v[:i], '.') < 0 {
			w.write(".0")
		}
		w.bytes(v[i : i+2])
		i += 2
		if v[i] == '0' {
			i++
		}
		w.bytes(v[i:])
		return
	}
	v := strconv.AppendFloat(buf[:0], n, 'f', -1, 64)
	w.bytes(v)
	if w.flags&jsonKeepFraction != 0 && bytes.IndexByte(v, '.') < 0 {
		w.write(".0")
	}
}

func (w *jsonWriter) recursion() bool {
	w.err = jsonRecursion
	if w.partial {
		w.write("null")
	}
	return w.partial
}

func (w *jsonWriter) container(v Value, depth int, parent *jsonPath) bool {
	for p := parent; p != nil; p = p.parent {
		if p.data == v.data {
			return w.recursion()
		}
	}
	r := w.r
	if r.jsonNesting >= maxJSONNesting {
		limit("JSON nesting limit exceeded")
	}
	r.jsonNesting++
	defer func() { r.jsonNesting-- }()
	path := jsonPath{parent: parent, data: v.data}
	if v.kind == KindObject {
		o := v.obj()
		if o.class.derives(builtinClasses["jsonserializable"]) {
			if o == r.activeSerializer || r.nestedSerializers != nil && r.nestedSerializers[o] {
				return w.recursion()
			}
			x := r.jsonSerialize(v)
			// Returning the receiver selects its ordinary public properties.
			if x != v {
				return w.value(x, depth, &path)
			}
		} else if o.class.enum != nil {
			if cell := o.slot("value"); cell != nil {
				return w.value(cell.read(), depth, &path)
			}
			w.err = jsonNonBacked
			if w.partial {
				w.byte('0')
			}
			return w.partial
		}
	}
	list := v.kind == KindArray && v.arr().packed() && w.flags&jsonForceObject == 0
	if !list && v.kind == KindArray && v.Len() <= inlinePairs && v.Len() != 0 &&
		!r.vm.noFast && w.flags&(jsonNumericCheck|jsonPretty) == 0 && depth < w.maxDepth &&
		int64(v.Len()) <= r.steps&255 && w.compactRecord(v.share().arr().items) {
		return true
	}
	open, closeByte := byte('{'), byte('}')
	if list {
		open, closeByte = '[', ']'
	}
	w.byte(open)
	first := true
	if v.kind == KindArray {
		// A nested serializer may write through the parent's property
		// or reference. Protect this iteration's storage with normal COW.
		items := v.share().arr().items
		compact := list && w.flags&jsonPretty == 0 && !r.vm.noFast
		for i := 0; i < len(items); i++ {
			if compact && i != 0 && len(items)-i >= 8 && items[i].Value.kind <= KindInt {
				i += w.scalarList(items[i:])
				if i == len(items) {
					break
				}
			}
			p := &items[i]
			if !first {
				w.byte(',')
			}
			first = false
			if w.flags&jsonPretty != 0 {
				w.indent(depth + 1)
			}
			if !list {
				if p.Key.kind == KindInt {
					w.byte('"')
					w.integer(p.Key.n)
					w.byte('"')
					w.colon()
				} else if !w.key(p.Key.str()) {
					return false
				}
			}
			if !w.value(p.Value.read(), depth+1, &path) {
				return false
			}
			if i == 0 && depth == 0 && list && v.Len() > 8 {
				// Forecast only after a real first row. Never reserve
				// beyond the active budget or in proportion to one
				// arbitrarily large first element.
				w.reserve(min(v.Len()-1, 1024) * min(w.out.Len(), 128))
			}
		}
	} else if v.kind == KindObject {
		var ok bool
		first, ok = w.objectFields(v.obj(), depth, &path)
		if !ok {
			return false
		}
	}
	if !first && w.flags&jsonPretty != 0 {
		w.indent(depth)
	}
	w.byte(closeByte)
	// The PHP depth check happens at close. A child may invoke a
	// serializer or fail first. maxJSONNesting protects the Go stack.
	if depth >= w.maxDepth {
		w.err = jsonDepthError
		return w.partial
	}
	return true
}

// Accept only short strings that can be copied without escaping. The
// general writer handles invalid input, line separators and all flags.
func (w *jsonWriter) plain(s string) bool {
	if len(s) > 64 {
		return false
	}
	for i := 0; i < len(s); i++ {
		if jsonASCII[s[i]]&w.mask != 0 {
			return s[i] >= utf8.RuneSelf && w.flags&jsonUnescapedUnicode != 0 &&
				unicodeJSON(s[i:], w.mask) == len(s)-i
		}
	}
	return true
}

// Build a small scalar record off to the side. Keys and values are
// bounded and the caller checked the next poll, depth and flags. Do not
// commit any bytes or steps unless the entire record fits its budget.
func (w *jsonWriter) compactRecord(items []Pair) bool {
	var storage [256]byte
	b := append(storage[:0], '{')
	for i := range items {
		p := &items[i]
		if p.Key.kind != KindString || p.Value.kind > KindString || p.Value.kind == KindFloat {
			return false
		}
		key := p.Key.str()
		if !w.plain(key) || cap(b)-len(b) < len(key)+25 {
			return false
		}
		if i != 0 {
			b = append(b, ',')
		}
		b = append(b, '"')
		b = append(b, key...)
		b = append(b, '"', ':')
		switch v := p.Value; v.kind {
		case KindNull:
			b = append(b, "null"...)
		case KindInt:
			b = appendDecimal(b, v.n)
		case KindBool:
			b = strconv.AppendBool(b, v.n != 0)
		case KindString:
			s := v.str()
			if !w.plain(s) || len(s)+3 > cap(b)-len(b) {
				return false
			}
			b = append(b, '"')
			b = append(b, s...)
			b = append(b, '"')
		}
	}
	b = append(b, '}')
	if int64(len(b)-w.credit) > w.r.memory {
		return false
	}
	w.r.steps -= int64(len(items))
	w.bytes(b)
	return true
}

// Batch comma-prefixed null, bool and integer values in packed arrays.
// Stop before the next poll or a possible allocation failure so the
// regular writer charges each fragment in the same order at a limit.
func (w *jsonWriter) scalarList(items []Pair) int {
	var scratch [512]byte
	b := scratch[:0]
	budget := int(min(w.r.memory+int64(w.credit), int64(len(scratch))))
	n := 0
	for n < min(len(items), int(w.r.steps&255)) && len(b) <= budget-21 {
		v := items[n].Value
		if v.kind > KindInt {
			break
		}
		b = append(b, ',')
		switch v.kind {
		case KindInt:
			if uint64(v.n) < 10 {
				b = append(b, '0'+byte(v.n))
			} else if uint64(v.n) < 100 {
				b = append(b, '0'+byte(v.n/10), '0'+byte(v.n%10))
			} else {
				b = appendDecimal(b, v.n)
			}
		case KindBool:
			b = strconv.AppendBool(b, v.n != 0)
		case KindNull:
			b = append(b, "null"...)
		}
		n++
	}
	if n > 0 {
		w.r.step(int64(n))
		w.bytes(b)
	}
	return n
}

// PHP snapshots the dynamic property table but reads the values of
// declared properties at their turn. An explicit reference in a dynamic
// property remains live. A serializer may unset, reorder or append fields.
func (w *jsonWriter) objectFields(o *object, depth int, path *jsonPath) (empty, ok bool) {
	type property struct {
		name     string
		value    Value
		declared bool
	}
	var local [smallObject]property
	n := len(o.order)
	var props []property
	if n <= len(local) {
		props = local[:0]
	} else {
		w.r.alloc(64 * n)
		props = make([]property, 0, n)
	}
	for i, slot := range o.order {
		if i&255 == 255 {
			w.r.poll()
		}
		if strings.HasPrefix(slot.name, "\x00") {
			continue
		}
		m := o.class.lookup(slot.name, false)
		if m != nil && m.storage == slot.name && !m.static {
			if m.access == "public" {
				props = append(props, property{name: slot.name, declared: true})
			}
		} else {
			props = append(props, property{name: slot.name, value: slot.cell.copyMember()})
		}
	}
	// Nonpublic fields still consume the inspection budget.
	if n > len(props) {
		w.r.step(int64(n - len(props)))
	}
	empty = true
	for i := range props {
		w.r.step(1)
		field := &props[i]
		p := &field.value
		if field.declared {
			p = o.slot(field.name)
		}
		if p == nil || p.kind == kindUndefined {
			continue
		}
		if !empty {
			w.byte(',')
		}
		empty = false
		if w.flags&jsonPretty != 0 {
			w.indent(depth + 1)
		}
		if !w.key(field.name) || !w.value(p.read(), depth+1, path) {
			return false, false
		}
	}
	return empty, true
}

func (r *run) jsonSerialize(v Value) Value {
	o := v.obj()
	// The receiver stays active only during the callback. Allocate the
	// extra set only when the callback starts another serializer.
	if r.activeSerializer == nil {
		r.activeSerializer = o
		defer func() { r.activeSerializer = nil }()
	} else {
		table(&r.nestedSerializers)[o] = true
		defer delete(r.nestedSerializers, o)
	}
	// The JSON encoder invokes the public interface. The PHP caller may
	// have a private method of the same name on a parent class.
	return r.callMethod(v, "jsonserialize", arguments{}, nil)
}

// Write the name and separator together for short ASCII keys.
func (w *jsonWriter) key(s string) bool {
	if len(s) <= 64 && w.flags&jsonPretty == 0 {
		i := 0
		for i < len(s) && jsonASCII[s[i]]&w.mask == 0 {
			i++
		}
		if i == len(s) {
			w.charge(len(s) + 3)
			w.out.WriteByte('"')
			w.out.WriteString(s)
			w.out.WriteString(`":`)
			return true
		}
	}
	w.r.byteWork(len(s))
	if !w.quoted(s, true) {
		return false
	}
	w.colon()
	return true
}

func (w *jsonWriter) colon() {
	if w.flags&jsonPretty != 0 {
		w.write(": ")
	} else {
		w.byte(':')
	}
}

const jsonHex = "0123456789abcdef"

var jsonHexPair = func() (pairs [256]uint16) {
	for i := range pairs {
		pairs[i] = uint16(jsonHex[i>>4]) | uint16(jsonHex[i&15])<<8
	}
	return
}()

func putHexEscape(b []byte, v rune) {
	_ = b[5]
	b[0], b[1] = '\\', 'u'
	binary.LittleEndian.PutUint16(b[2:], jsonHexPair[byte(v>>8)])
	binary.LittleEndian.PutUint16(b[4:], jsonHexPair[byte(v)])
}

func (w *jsonWriter) hex16(v rune) {
	var b [6]byte
	putHexEscape(b[:], v)
	w.bytes(b[:])
}

// Write a bounded run of adjacent Unicode escapes in one charged copy.
// Invalid bytes require the flag-dependent handling in quoted.
func (w *jsonWriter) unicodeRun(s string) int {
	var block [64 * 6]byte
	i, n := 0, 0
	for i < len(s) && s[i] >= utf8.RuneSelf && n <= len(block)-12 {
		c, width := utf8.DecodeRuneInString(s[i:])
		if width == 1 {
			break
		}
		if c > 0xffff {
			hi, lo := utf16.EncodeRune(c)
			putHexEscape(block[n:], hi)
			n += 6
			c = lo
		}
		putHexEscape(block[n:], c)
		n += 6
		i += width
	}
	if n != 0 {
		w.bytes(block[:n])
	}
	return i
}

func (w *jsonWriter) unicode(c rune) {
	if w.flags&jsonUnescapedUnicode != 0 && (c != 0x2028 && c != 0x2029 || w.flags&jsonUnescapedLines != 0) {
		w.charge(utf8.RuneLen(c))
		w.out.WriteRune(c)
	} else if c <= 0xffff {
		w.hex16(c)
	} else {
		a, b := utf16.EncodeRune(c)
		w.hex16(a)
		w.hex16(b)
	}
}

// On encode PHP absorbs invalid continuation bytes up to the expected
// width but never consumes a fresh, legal lead byte or an ASCII character.
func jsonInvalidWidth(s string) int {
	width := 1
	switch c := s[0]; {
	case c >= 0xc2 && c <= 0xdf:
		width = 2
	case c >= 0xe0 && c <= 0xef:
		width = 3
	case c >= 0xf0 && c <= 0xf4:
		width = 4
	}
	n := 1
	for n < width && n < len(s) {
		c := s[n]
		if c < 0x80 || c >= 0xc2 && c <= 0xf4 {
			break
		}
		n++
	}
	return n
}

// Partial output needs a preliminary validity check. Keep its cancellation
// granularity comparable to the encoder without splitting a multibyte rune.
func (r *run) validUTF8(s string) bool {
	if len(s) > stringWindow && r.mustPoll() {
		for len(s) > stringWindow {
			n := stringWindow
			for n > stringWindow-utf8.UTFMax && !utf8.RuneStart(s[n]) {
				n--
			}
			if n == stringWindow-utf8.UTFMax || !utf8.ValidString(s[:n]) {
				return false
			}
			s = s[n:]
			r.poll()
		}
	}
	return utf8.ValidString(s)
}

func (w *jsonWriter) quoted(s string, key bool) bool {
	// Partial output replaces the entire malformed string, not just
	// its suffix. Prevalidate only on this less common path.
	if w.partial && w.flags&(jsonIgnoreUTF8|jsonSubstituteUTF8) == 0 && !w.r.validUTF8(s) {
		w.err = jsonUTF8
		if key {
			w.write(`""`)
		} else {
			w.write("null")
		}
		return true
	}
	mask := w.mask
	// Most keys and short string values need no transformation.
	if len(s) <= 64 {
		i := 0
		for i < len(s) && jsonASCII[s[i]]&mask == 0 {
			i++
		}
		if i == len(s) {
			w.charge(len(s) + 2)
			w.out.WriteByte('"')
			w.out.WriteString(s)
			w.out.WriteByte('"')
			return true
		}
	}
	w.byte('"')
	until := len(s) - 32768
	for len(s) > 0 {
		if len(s) <= until {
			w.r.poll()
			until = len(s) - 32768
			mask &^= jsonShort
		}
		c := s[0]
		if jsonASCII[c]&mask == 0 {
			n := plainJSON(s, mask)
			mask = scannedJSON(mask, n)
			w.write(s[:n])
			s = s[n:]
			continue
		}
		if c >= utf8.RuneSelf {
			if w.flags&jsonUnescapedUnicode != 0 {
				if n := unicodeJSON(s, mask); n > 0 {
					mask = scannedJSON(mask, n)
					w.write(s[:n])
					s = s[n:]
					continue
				}
			} else if len(s) >= 8 && s[4] >= utf8.RuneSelf {
				if n := w.unicodeRun(s); n > 0 {
					s = s[n:]
					continue
				}
			}
			ch, n := utf8.DecodeRuneInString(s)
			if n == 1 {
				n = jsonInvalidWidth(s)
				if w.flags&jsonIgnoreUTF8 != 0 {
					s = s[n:]
					continue
				}
				if w.flags&jsonSubstituteUTF8 == 0 {
					w.err = jsonUTF8
					return false
				}
			}
			w.unicode(ch)
			s = s[n:]
			continue
		}
		if code := jsonEscape[c]; code != 0 && (c != '"' || w.flags&jsonHexQuot == 0) {
			if len(s) > 1 && jsonEscape[s[1]] != 0 {
				s = s[w.escapedRun(s):]
				continue
			}
			w.charge(2)
			w.out.WriteByte('\\')
			w.out.WriteByte(code)
			s = s[1:]
			continue
		}
		s = s[1:]
		switch c {
		case '"':
			w.write(`\u0022`)
		case '<':
			w.write(`\u003C`)
		case '>':
			w.write(`\u003E`)
		case '&':
			w.write(`\u0026`)
		case '\'':
			w.write(`\u0027`)
		default:
			w.hex16(rune(c))
		}
	}
	w.byte('"')
	return true
}

// Slash and quote escaping are the only options that affect the short
// two-byte escapes. Select once per run, then copy complete pairs.
var jsonEscapePairs = func() (tables [4][256]uint16) {
	for mode := range tables {
		for c, code := range jsonEscape {
			if code == 0 || c == '/' && mode&1 != 0 || c == '"' && mode&2 != 0 {
				continue
			}
			tables[mode][c] = uint16('\\') | uint16(code)<<8
		}
	}
	return
}()

// The caller has verified that the first byte has a short escape.
func (w *jsonWriter) escapedRun(s string) int {
	mode := asInt(w.flags&jsonUnescapedSlashes != 0) + 2*asInt(w.flags&jsonHexQuot != 0)
	table := &jsonEscapePairs[mode]
	var buf [256]byte
	n := 0
	limit := min(len(buf)/2, len(s))
	for n+4 <= limit {
		q := s[n : n+4]
		x0, x1, x2, x3 := table[q[0]], table[q[1]], table[q[2]], table[q[3]]
		if x0 == 0 || x1 == 0 || x2 == 0 || x3 == 0 {
			break
		}
		v := uint64(x0) | uint64(x1)<<16 | uint64(x2)<<32 | uint64(x3)<<48
		binary.LittleEndian.PutUint64(buf[2*n:], v)
		n += 4
	}
	for n < limit {
		code := table[s[n]]
		if code == 0 {
			break
		}
		binary.LittleEndian.PutUint16(buf[2*n:], code)
		n++
	}
	w.bytes(buf[:2*n])
	return n
}
