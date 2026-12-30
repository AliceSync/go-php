package php

import (
	"encoding/binary"
	"strings"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"
)

func init() {
	builtins["mb_strpos"] = mbExtra
	builtins["mb_strtolower"] = mbExtra
	builtins["mb_strtoupper"] = mbExtra
}

type textCodec struct {
	enc                     mbEncoding
	little, bom, latin, win bool
}

func newTextCodec(name string) textCodec {
	c := textCodec{enc: lookupEncoding(name)}
	if c.enc > mbUCS4 {
		fail("ValueError", "unsupported encoding for multibyte search or case conversion")
	}
	if c.enc == mbUTF8 {
		return c
	}
	name = lower(name)
	c.little = c.enc == mbUTF16LE || strings.HasSuffix(name, "le")
	c.bom = c.enc == mbUTF16 || name == "utf-32" || name == "utf32"
	c.win = name == "windows-1252" || name == "cp1252"
	c.latin = c.win || name == "latin1" || name == "iso-8859-1" || name == "iso8859-1" || name == "binary" || name == "8bit"
	return c
}

func mbExtra(r *run, name string, a arguments) Value {
	if name == "mb_strpos" {
		arity(name, a, 2, 4)
		s, needle := r.stringArg(a, 0), r.stringArg(a, 1)
		offset := r.intArg(a, 2, 0)
		codec := newTextCodec(r.encodingArg(a, 3))
		if codec.enc == mbBytes && codec.latin {
			if offset < 0 {
				offset += int64(len(s))
			}
			if offset < 0 || offset > int64(len(s)) {
				fail("ValueError", "mb_strpos(): offset out of range")
			}
			r.byteWork(len(s) - int(offset))
			i := r.indexString(s[offset:], needle)
			if i < 0 {
				return Bool(false)
			}
			return Int(offset + int64(i))
		}
		if codec.enc != mbUTF8 {
			s = codec.decode(r, s, true)
			needle = codec.decode(r, needle, true)
		}
		return r.searchPosition(s, needle, offset)
	}
	arity(name, a, 1, 2)
	s := r.stringArg(a, 0)
	codec := newTextCodec(r.encodingArg(a, 1))
	upper := name == "mb_strtoupper"
	if codec.enc == mbUTF8 {
		return r.utf8Case(a.values[0], s, upper)
	}
	text := codec.decode(r, s, false)
	return String(codec.encode(r, r.utf8Case(Null(), text, upper).str()))
}

func simpleCase(cp rune, upper bool) rune {
	if unicode.Version == "15.0.0" && cp >= 0x19b {
		for _, group := range mbSimpleUpdates {
			if upper {
				if x := cp - group.delta; x >= group.first && x <= group.last {
					return x
				}
			} else if cp >= group.first && cp <= group.last {
				return cp + group.delta
			}
		}
	}
	if upper {
		return unicode.ToUpper(cp)
	}
	return unicode.ToLower(cp)
}
func caseIgnored(cp rune) bool {
	switch cp {
	case '\'', '.', ':', 0xb7, 0x387, 0x55f, 0x5f4, 0x2018, 0x2019, 0x2024, 0x2027, 0xfe13, 0xfe52, 0xfe55, 0xff07, 0xff0e, 0xff1a:
		return true
	}
	return cp >= 128 && unicode.In(cp, unicode.Mn, unicode.Me, unicode.Cf, unicode.Lm, unicode.Sk)
}
func isCased(cp rune) bool {
	if cp < 128 {
		return cp|32 >= 'a' && cp|32 <= 'z'
	}
	return unicode.In(cp, unicode.Lower, unicode.Upper, unicode.Title, unicode.Other_Lowercase, unicode.Other_Uppercase) || simpleCase(cp, false) != simpleCase(cp, true)
}
func (r *run) nextCased(s string) bool {
	for i, cp := range s {
		if !caseIgnored(cp) {
			return isCased(cp)
		}
		if i&32767 < 4 {
			r.poll()
		}
	}
	return false
}

// The ASCII fast path is shared with strtolower/strtoupper. The full path
// writes only changed spans, and never splits an invalid mbstring sequence.
func (r *run) utf8Case(input Value, s string, upper bool) Value {
	start := 0
	for start < len(s) {
		k := min(stringWindow, len(s)-start)
		n := asciiPrefix([]byte(s[start : start+k]))
		start += n
		if n < k {
			break
		}
		if start < len(s) {
			r.poll()
		}
	}
	if start == len(s) {
		return r.asciiCase(input, s, upper)
	}
	r.byteWork(len(s))
	special := mbFullLower
	if upper {
		special = mbFullUpper
	}
	var b strings.Builder
	previous := false
	from, next := 0, stringWindow
	for i := 0; i < len(s); {
		if i >= next {
			r.poll()
			next = i + min(len(s)-i, stringWindow)
		}
		cp, n := utf8.DecodeRuneInString(s[i:])
		mapped := cp
		var extra string
		if cp == utf8.RuneError && n == 1 {
			n, _ = mbRune(s[i:])
			mapped = '?'
		} else if cp < 128 {
			if upper && cp >= 'a' && cp <= 'z' || !upper && cp >= 'A' && cp <= 'Z' {
				mapped ^= 32
			}
		} else {
			mapped = simpleCase(cp, upper)
			extra = special[cp]
			if !upper && cp == 'Σ' && previous && !r.nextCased(s[i+n:]) {
				mapped = 'ς'
			}
		}
		if !upper && !caseIgnored(cp) {
			previous = isCased(cp)
		}
		if mapped != cp || extra != "" {
			if from == 0 {
				caseHint(&b, r, len(s))
			}
			r.alloc(i - from)
			r.writeCharged(&b, s[from:i])
			if extra != "" {
				r.alloc(len(extra))
				b.WriteString(extra)
			} else {
				r.alloc(utf8.RuneLen(mapped))
				b.WriteRune(mapped)
			}
			from = i + n
		}
		i += n
	}
	if from == 0 {
		if input.kind == KindString {
			return input
		}
		return String(s)
	}
	r.alloc(len(s) - from)
	r.writeCharged(&b, s[from:])
	return String(b.String())
}

var cp1252 = [32]rune{'€', 0x81, '‚', 'ƒ', '„', '…', '†', '‡', 'ˆ', '‰', 'Š', '‹', 'Œ', 0x8d, 'Ž', 0x8f, 0x90, '‘', '’', '“', '”', '•', '–', '—', '˜', '™', 'š', '›', 'œ', 0x9d, 'ž', 'Ÿ'}

// Keep the common conversion in one allocation. Do not speculate on
// large inputs or use this capacity hint in place of charging each output.
func caseHint(b *strings.Builder, r *run, n int) {
	if n > 0 && n <= stringWindow && int64(n) <= r.memory {
		b.Grow(n)
	}
}

// Concrete byte orders keep the two- and four-byte input views on the
// stack. A binary.ByteOrder interface would allocate for each code unit.
func (c textCodec) unit16(s string) rune {
	if c.little {
		return rune(binary.LittleEndian.Uint16([]byte(s[:2])))
	}
	return rune(binary.BigEndian.Uint16([]byte(s[:2])))
}
func (c textCodec) put16(dst []byte, cp rune) {
	if c.little {
		binary.LittleEndian.PutUint16(dst, uint16(cp))
	} else {
		binary.BigEndian.PutUint16(dst, uint16(cp))
	}
}

func (c textCodec) decode(r *run, s string, search bool) string {
	r.byteWork(len(s))
	if c.bom {
		if c.enc == mbUTF16 {
			s, c.little = utf16Body(s, c.enc)
		} else if strings.HasPrefix(s, "\xff\xfe\x00\x00") {
			c.little = true
			s = s[4:]
		} else if strings.HasPrefix(s, "\x00\x00\xfe\xff") {
			s = s[4:]
		}
	}
	var b strings.Builder
	hint := len(s)
	if c.enc == mbUCS4 {
		hint /= 2
	}
	caseHint(&b, r, hint)
	next := stringWindow
	for len(s) > 0 {
		if b.Len() >= next {
			r.poll()
			next = b.Len() + stringWindow
		}
		var cp rune
		switch c.enc {
		case mbBytes:
			cp = rune(s[0])
			s = s[1:]
			if cp >= 128 && !c.latin {
				cp = -1
			} else if c.win && cp >= 128 && cp < 160 {
				cp = cp1252[cp-128]
			}
		case mbUCS4:
			if len(s) < 4 {
				cp = -1
				s = ""
			} else {
				if c.little {
					cp = rune(binary.LittleEndian.Uint32([]byte(s[:4])))
				} else {
					cp = rune(binary.BigEndian.Uint32([]byte(s[:4])))
				}
				s = s[4:]
			}
		default:
			if len(s) < 2 {
				cp = -1
				s = ""
				break
			}
			cp = c.unit16(s)
			s = s[2:]
			if c.enc != mbUCS2 && cp >= 0xd800 && cp <= 0xdbff && len(s) >= 2 {
				second := c.unit16(s)
				if second >= 0xdc00 && second <= 0xdfff {
					cp = utf16.DecodeRune(cp, second)
					s = s[2:]
				}
			}
		}
		if !utf8.ValidRune(cp) {
			if search {
				// Invalid code units compare with each other during search,
				// never with a literal question mark in valid input.
				r.alloc(1)
				b.WriteByte(0xff)
				continue
			}
			cp = '?'
		}
		r.alloc(utf8.RuneLen(cp))
		b.WriteRune(cp)
	}
	return b.String()
}

func (c textCodec) encode(r *run, s string) string {
	var b strings.Builder
	if len(s) <= stringWindow {
		width := 2
		if c.enc == mbBytes {
			width = 1
		} else if c.enc == mbUCS4 {
			width = 4
		}
		caseHint(&b, r, width*len(s))
	}
	var tmp [4]byte
	next := stringWindow
	for i, cp := range s {
		if i >= next {
			r.poll()
			next = i + stringWindow
		}
		size := 2
		switch c.enc {
		case mbBytes:
			size = 1
			if c.win && (cp >= 256 || cp >= 128 && cp < 160) {
				found := rune('?')
				for j, x := range cp1252 {
					if x == cp {
						found = rune(128 + j)
						break
					}
				}
				cp = found
			}
			if cp >= 256 || !c.latin && cp >= 128 {
				cp = '?'
			}
			tmp[0] = byte(cp)
		case mbUCS4:
			size = 4
			if c.little {
				binary.LittleEndian.PutUint32(tmp[:], uint32(cp))
			} else {
				binary.BigEndian.PutUint32(tmp[:], uint32(cp))
			}
		default:
			if cp > 0xffff && c.enc == mbUCS2 {
				cp = '?'
			}
			if cp > 0xffff {
				hi, lo := utf16.EncodeRune(cp)
				c.put16(tmp[:], hi)
				c.put16(tmp[2:], lo)
				size = 4
			} else {
				c.put16(tmp[:], cp)
			}
		}
		r.alloc(size)
		b.Write(tmp[:size])
	}
	return b.String()
}
