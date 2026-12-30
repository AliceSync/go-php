package php

import (
	"encoding/binary"
	"math"
	"strings"
)

func init() {
	for _, name := range strings.Fields("strlen mb_strlen mb_substr substr strpos str_contains str_starts_with str_ends_with strtolower strtoupper") {
		builtins[name] = stringBuiltin
	}
}

func (a arguments) strict() bool {
	return !a.callback && a.caller != nil && a.caller.fn.strict
}

func (r *run) stringArg(a arguments, i int) string {
	v := a.values[i]
	if v.kind == KindString {
		return v.str()
	}
	if !a.strict() && (v.kind < KindArray || v.stringable()) {
		if v.IsNull() {
			r.diagnose(DiagnosticDeprecatedNull)
		}
		return r.text(v)
	}
	fail("TypeError", "argument %d must be of type string, %s given", i+1, v.kind)
	return ""
}

func (r *run) intArg(a arguments, i int, def int64) int64 {
	if len(a.values) <= i {
		return def
	}
	v := a.values[i]
	if v.kind == KindInt {
		return v.n
	}
	if !a.strict() && v.IsNull() {
		r.diagnose(DiagnosticDeprecatedNull)
		return 0
	}
	r.stringWork(v)
	return r.coerce(v, "int", a.strict(), a.caller).n
}

func (r *run) boolArg(a arguments, i int) bool {
	v := a.values[i]
	if v.kind == KindBool || !a.strict() && v.kind < KindArray {
		if v.IsNull() {
			r.diagnose(DiagnosticDeprecatedNull)
		}
		return v.Bool()
	}
	fail("TypeError", "argument %d must be of type bool, %s given", i+1, v.kind)
	return false
}

func stringBuiltin(r *run, name string, a arguments) Value {
	switch name {
	case "strlen", "strtolower", "strtoupper":
		arity(name, a, 1, 1)
	case "mb_strlen":
		arity(name, a, 1, 2)
	case "mb_substr":
		arity(name, a, 2, 4)
	case "substr", "strpos":
		arity(name, a, 2, 3)
	default:
		arity(name, a, 2, 2)
	}
	s := r.stringArg(a, 0)
	switch name {
	case "strlen":
		return Int(int64(len(s)))
	case "mb_strlen":
		return Int(int64(r.mbLength(s, lookupEncoding(r.encodingArg(a, 1)))))
	case "strtolower", "strtoupper":
		return r.asciiCase(a.values[0], s, name == "strtoupper")
	case "substr", "mb_substr":
		offset := r.intArg(a, 1, 0)
		length := int64(len(s))
		if len(a.values) > 2 && !a.values[2].IsNull() {
			length = r.intArg(a, 2, 0)
		}
		if name == "mb_substr" {
			encoding := r.encodingArg(a, 3)
			if offset == math.MinInt64 {
				fail("ValueError", "mb_substr(): Argument #2 ($start) must be between -9223372036854775807 and 9223372036854775807")
			}
			if length == math.MinInt64 {
				fail("ValueError", "mb_substr(): Argument #3 ($length) must be between -9223372036854775807 and 9223372036854775807")
			}
			return r.mbSubstring(s, offset, length, lookupEncoding(encoding))
		}
		start, end := substringRange(len(s), offset, length)
		return r.substring(s, start, end)
	}
	needle := r.stringArg(a, 1)
	switch name {
	case "str_starts_with":
		r.byteWork(min(len(s), len(needle)))
		return Bool(r.matchString(s, needle, false))
	case "str_ends_with":
		r.byteWork(min(len(s), len(needle)))
		return Bool(r.matchString(s, needle, true))
	case "str_contains":
		if needle == "" {
			return Bool(true)
		}
		r.byteWork(len(s))
		return Bool(r.indexString(s, needle) >= 0)
	}
	offset := r.intArg(a, 2, 0)
	if offset < 0 {
		offset += int64(len(s))
	}
	if offset < 0 || offset > int64(len(s)) {
		fail("ValueError", "strpos(): Argument #3 ($offset) must be contained in argument #1 ($haystack)")
	}
	r.byteWork(len(s) - int(offset))
	i := r.indexString(s[offset:], needle)
	if i < 0 {
		return Bool(false)
	}
	return Int(offset + int64(i))
}

const stringWindow = 32 << 10

// Bound the work between context checks on long inputs. Adjacent windows
// overlap by len(needle)-1 bytes, and the stride is at least len(needle)
// so the total text searched is at most twice the input length.
func (r *run) indexString(s, needle string) int {
	if len(needle) == 0 {
		return 0
	}
	if len(s) <= stringWindow || !r.mustPoll() {
		return strings.Index(s, needle)
	}
	pos, stride := 0, max(stringWindow, len(needle))
	for len(s)-len(needle) >= stride {
		if i := strings.Index(s[:stride+len(needle)-1], needle); i >= 0 {
			return pos + i
		}
		pos += stride
		s = s[stride:]
		r.poll()
	}
	if i := strings.Index(s, needle); i >= 0 {
		return pos + i
	}
	return -1
}

func (r *run) matchString(s, needle string, suffix bool) bool {
	if len(s) < len(needle) {
		return false
	}
	if suffix {
		s = s[len(s)-len(needle):]
	} else {
		s = s[:len(needle)]
	}
	if len(s) > stringWindow && r.mustPoll() {
		for len(s) > stringWindow {
			if s[:stringWindow] != needle[:stringWindow] {
				return false
			}
			s, needle = s[stringWindow:], needle[stringWindow:]
			r.poll()
		}
	}
	return s == needle
}

// Clamp in int64 before converting to a Go index. In particular neither a
// negative MinInt64 length nor a positive MaxInt64 length may wrap.
func substringRange(n int, start, length int64) (int, int) {
	size := int64(n)
	if start < 0 {
		start = max(int64(0), size+start)
	}
	start = min(start, size)
	if length < 0 {
		return int(start), int(max(start, size+length))
	}
	return int(start), int(start + min(length, size-start))
}

func (r *run) substring(s string, start, end int) Value {
	if start == 0 && end == len(s) {
		return String(s)
	}
	r.alloc(end - start)
	// A short substring must not pin a large request body after export.
	if end-start < len(s)/4 {
		return String(strings.Clone(s[start:end]))
	}
	return String(s[start:end])
}

func (r *run) byteWork(n int) {
	if n >= 1024 {
		r.step(int64(n >> 7))
	}
}

// Mask the high bit before each addition so a lane cannot carry into
// its neighbour. Exactly one sum crosses 128 for an ASCII letter.
// Exclude bytes whose original high bit was set.
func caseBits(x, low, high uint64) uint64 {
	const msbs = 0x8080808080808080
	ascii := x &^ msbs
	return ((ascii + low) ^ (ascii + high)) &^ x & msbs
}

// PHP 8.2+ changes only ASCII letters. Leave arbitrary bytes intact.
func (r *run) asciiCase(input Value, s string, upper bool) Value {
	r.byteWork(len(s))
	first := byte('A')
	if upper {
		first = 'a'
	}
	const ones = 0x0101010101010101
	low, high := ones*uint64(128-first), ones*uint64(128-first-26)
	i := 0
	if len(s) >= 32 && caseBits(textWord(s), low, high) == 0 {
		if hasVectorScan {
			for len(s)-i >= 768 {
				n := min(stringWindow, len(s)-i)
				done := casePrefixBlocks(s[i:i+n], first)
				i += done
				if done < n {
					break
				}
				if i < len(s) {
					r.poll()
				}
			}
		}
		i += r.casePrefix([]byte(s[i:]), low, high)
	}
	for ; len(s)-i >= 8 && caseBits(textWord(s[i:]), low, high) == 0; i += 8 {
	}
	for i < len(s) && s[i]-first >= 26 {
		i++
	}
	if i == len(s) {
		if input.kind == KindString {
			return input
		}
		return String(s)
	}
	r.alloc(len(s))
	var b strings.Builder
	b.Grow(len(s))
	b.WriteString(s[:i])
	if len(s)-i >= 64 {
		r.caseBlocks(&b, s[i:], first, low, high)
	} else {
		for ; i < len(s); i++ {
			c := s[i]
			if c-first < 26 {
				c ^= 0x20
			}
			b.WriteByte(c)
		}
	}
	return String(b.String())
}

func (r *run) caseBlocks(b *strings.Builder, s string, first byte, low, high uint64) {
	var buf [4096]byte
	for done := 0; len(s) > 0; done += len(buf) {
		if done > 0 && done&32767 == 0 {
			r.poll()
		}
		n := copy(buf[:], s)
		i := caseAVX2(buf[:n], first)
		if i == 0 {
			i = foldCaseVectors(buf[:n], first)
		}
		for n-i >= 8 {
			x := binary.LittleEndian.Uint64(buf[i:])
			binary.LittleEndian.PutUint64(buf[i:], x^(caseBits(x, low, high)>>2))
			i += 8
		}
		for ; i < n; i++ {
			if buf[i]-first < 26 {
				buf[i] ^= 0x20
			}
		}
		b.Write(buf[:n])
		s = s[n:]
	}
}

func (r *run) casePrefix(s []byte, low, high uint64) int {
	i := 0
	for len(s) >= 32 {
		part := s[:32]
		m := caseBits(binary.LittleEndian.Uint64(part), low, high) | caseBits(binary.LittleEndian.Uint64(part[8:]), low, high) |
			caseBits(binary.LittleEndian.Uint64(part[16:]), low, high) | caseBits(binary.LittleEndian.Uint64(part[24:]), low, high)
		if m != 0 {
			break
		}
		i += 32
		s = s[32:]
		if i&32767 == 0 {
			r.poll()
		}
	}
	return i
}
