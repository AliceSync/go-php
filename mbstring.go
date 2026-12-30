package php

import (
	"encoding/binary"
	"math/bits"
	"strings"
	"unicode/utf8"
)

// This VM has no process-wide locale, ini or encoding registry. These
// encodings can be counted without loading conversion tables or extensions.
type mbEncoding uint8

const (
	mbUTF8 mbEncoding = iota
	mbBytes
	mbUTF16
	mbUTF16LE
	mbUTF16BE
	mbUCS2
	mbUCS4
	mbGBK
	mbGB18030
	mbGB2312
	mbBig5
	mbSJIS
	mbSJISWin
)

func (r *run) encodingArg(a arguments, index int) string {
	if index >= len(a.values) || a.values[index].IsNull() {
		return "UTF-8"
	}
	return r.stringArg(a, index)
}

func lookupEncoding(enc string) mbEncoding {
	if enc == "UTF-8" || enc == "utf-8" {
		return mbUTF8
	}
	if len(enc) > 64 {
		fail("ValueError", "unsupported character encoding")
	}
	var key [64]byte
	for i := 0; i < len(enc); i++ {
		key[i] = lowerByte(enc[i])
	}
	switch string(key[:len(enc)]) {
	case "utf8", "utf-8":
		return mbUTF8
	case "ascii", "us-ascii", "us", "ansi_x3.4-1968", "iso-ir-6", "ansi_x3.4-1986", "iso_646.irv:1991", "iso646-us", "ibm367", "ibm-367", "cp367", "csascii",
		"8bit", "binary", "iso-8859-1", "iso8859-1", "latin1", "windows-1252", "cp1252":
		return mbBytes
	case "utf-16", "utf16":
		return mbUTF16
	case "utf-16be":
		return mbUTF16BE
	case "utf-16le":
		return mbUTF16LE
	case "ucs-2", "ucs2", "unicode", "iso-10646-ucs-2", "ucs-2be", "ucs-2le", "byte2be", "byte2le":
		return mbUCS2
	case "utf-32", "utf32", "utf-32be", "utf-32le", "ucs-4", "ucs4", "iso-10646-ucs-4", "ucs-4be", "ucs-4le", "byte4be", "byte4le":
		return mbUCS4
	case "gbk", "cp936", "cp-936":
		return mbGBK
	case "gb18030", "gb-18030", "gb-18030-2000", "gb18030-2022":
		return mbGB18030
	case "gb2312", "euc-cn", "cn-gb", "euc_cn", "euccn", "x-euc-cn":
		return mbGB2312
	case "big-5", "big5", "cn-big5", "big-five", "bigfive":
		return mbBig5
	case "sjis", "x-sjis", "shift-jis", "shift_jis":
		return mbSJIS
	case "sjis-win", "sjis-ms", "sjis-open", "cp932", "ms932", "windows-31j", "ms_kanji":
		return mbSJISWin
	}
	fail("ValueError", "unsupported character encoding")
	return 0
}

func (r *run) mbLength(s string, enc mbEncoding) int {
	switch enc {
	case mbBytes:
		return len(s)
	case mbUCS2:
		return len(s) / 2
	case mbUCS4:
		return len(s) / 4
	}
	r.byteWork(len(s))
	if enc == mbUTF8 {
		return r.utf8Length(s)
	}
	if enc == mbUTF16 || enc == mbUTF16LE || enc == mbUTF16BE {
		return r.utf16Length(s, enc)
	}
	n, next := 0, 32768
	for i := 0; i < len(s); n++ {
		if i >= next {
			r.poll()
			next = i + min(len(s)-i, stringWindow)
		}
		b := s[i]
		i++
		if b < 0x80 || i == len(s) {
			continue
		}
		var pair bool
		switch enc {
		case mbGBK, mbGB18030:
			pair = b >= 0x81 && b <= 0xfe
			if pair && enc == mbGB18030 && (b <= 0x84 || b >= 0x90 && b <= 0xe3) && s[i] >= '0' && s[i] <= '9' {
				i++
				if i < len(s) {
					third := s[i]
					i++
					if third >= 0x81 && third <= 0xfe && i < len(s) {
						i++
					}
				}
				continue
			}
		case mbGB2312:
			pair = b >= 0xa1 && b <= 0xa9 || b >= 0xb0 && b <= 0xf7
		case mbBig5:
			// 0xc8 has no mapping. mbstring retries a valid trail
			// byte as a new character, but consumes an invalid trail.
			second := s[i]
			retry := b == 0xc8 && (second >= 0x40 && second <= 0x7e || second >= 0xa1 && second <= 0xfe)
			pair = b >= 0xa1 && b <= 0xf9 && !retry
		case mbSJIS, mbSJISWin:
			pair = b >= 0x81 && b <= 0x9f || b >= 0xe0 && (b <= 0xef || enc == mbSJISWin && b <= 0xfc)
		}
		if pair {
			i++
		}
	}
	return n
}

func utf16Body(s string, enc mbEncoding) (string, bool) {
	le := enc == mbUTF16LE
	if enc == mbUTF16 && len(s) >= 2 {
		switch s[:2] {
		case "\xff\xfe":
			le = true
			s = s[2:]
		case "\xfe\xff":
			s = s[2:]
		}
	}
	return s, le
}

func (r *run) utf16Length(s string, enc mbEncoding) int {
	s, le := utf16Body(s, enc)
	// Exactly one character is lost for each high/low pair. Only a
	// complete code unit can participate. An odd final byte counts once.
	count := len(s)/2 + len(s)%2
	s = s[:len(s)&^1]
	for at := 0; at < len(s); {
		end := at + min(len(s)-at, stringWindow)
		start := max(at-2, 0) // include a possible high surrogate in the last unit
		if hasVectorScan && end-start >= 256 {
			done, pairs := utf16PairBlocks(s[start:end], le)
			if done == 0 {
				done, pairs = utf16PairVectors(s[start:end], le)
			}
			count -= pairs
			start += done
		}
		count -= utf16Pairs([]byte(s[start:end]), le)
		if end-at == stringWindow {
			r.poll()
		}
		at = end
	}
	return count
}

// Compare four adjacent pairs of high bytes in parallel. XOR leaves
// a zero lane for D8..DB followed by DC..DF. Adding 255 then sets bit
// eight in every other lane, without carrying across a 16-bit boundary.
func utf16Pairs(s []byte, le bool) int {
	const ones = 0x0001000100010001
	pairs, i := 0, 0
	if le {
		i = 1
	}
	for len(s)-i >= 10 {
		src := s[i : i+10]
		x := binary.LittleEndian.Uint64(src)
		y := binary.LittleEndian.Uint64(src[2:])
		mismatch := ((x ^ (0xd8 * ones)) | (y ^ (0xdc * ones))) & (0xfc * ones)
		pairs += 4 - bits.OnesCount64((mismatch+255*ones)&(256*ones))
		i += 8
	}
	for ; i+2 < len(s); i += 2 {
		if s[i]&0xfc == 0xd8 && s[i+2]&0xfc == 0xdc {
			pairs++
		}
	}
	return pairs
}

// A byte outside the valid range for the second byte ends a
// sequence immediately, including overlongs, surrogates and > U+10FFFF.
var utf8Leads = func() (t [256]struct{ width, lo, span byte }) {
	for i := 0xc2; i <= 0xf4; i++ {
		t[i].lo, t[i].span = 0x80, 0x40
		switch {
		case i < 0xe0:
			t[i].width = 2
		case i < 0xf0:
			t[i].width = 3
		default:
			t[i].width = 4
		}
	}
	t[0xe0].lo, t[0xe0].span = 0xa0, 0x20
	t[0xed].span = 0x20
	t[0xf0].lo, t[0xf0].span = 0x90, 0x30
	t[0xf4].span = 0x10
	return
}()

// A malformed UTF-8 sequence consumes its longest valid prefix in
// mbstring. For example E1 80 41 is one replacement followed by 'A'.
func mbRune(s string) (int, bool) {
	if s[0] < utf8.RuneSelf {
		return 1, true
	}
	return multibyteWidth(s)
}

func multibyteWidth(s string) (int, bool) {
	lead := utf8Leads[s[0]]
	// Unsigned subtraction rejects bytes below lo. An invalid lead
	// has an empty range, so even a zero second byte is rejected.
	if len(s) < 2 || s[1]-lead.lo >= lead.span {
		return 1, false
	}
	if lead.width == 2 {
		return 2, true
	}
	if len(s) < 3 || s[2]&0xc0 != 0x80 {
		return 2, false
	}
	if lead.width == 3 {
		return 3, true
	}
	if len(s) < 4 || s[3]&0xc0 != 0x80 {
		return 3, false
	}
	return 4, true
}

const textHighBits = 0x8080808080808080

func textWord(s string) uint64 { return binary.LittleEndian.Uint64([]byte(s[:8])) }

// Return a prefix of ASCII without reading beyond the polling window.
func asciiPrefix(s []byte) int {
	i := 0
	for len(s) >= 32 {
		block := s[:32]
		a, b := binary.LittleEndian.Uint64(block), binary.LittleEndian.Uint64(block[8:])
		c, d := binary.LittleEndian.Uint64(block[16:]), binary.LittleEndian.Uint64(block[24:])
		if (a|b|c|d)&textHighBits != 0 {
			// Expose a following sequence of three-byte characters even
			// when a short ASCII header precedes it.
			for len(s) >= 8 {
				word := binary.LittleEndian.Uint64(s) & textHighBits
				if word != 0 {
					return i + bits.TrailingZeros64(word)/8
				}
				i += 8
				s = s[8:]
			}
			break
		}
		i += 32
		s = s[32:]
	}
	return i
}

// Consume a run of three-byte UTF-8 characters. E1..EC needs no
// secondary range check. When escaping U+2028/U+2029, require E3..EC.
// Other leads go to the general decoder, including E0 and ED.
func triplePrefix(s string, escapeLines bool) int { return tripleBytes([]byte(s), escapeLines) }

func tripleBytes(s []byte, escapeLines bool) int {
	const ones uint64 = 0x0101010101010101
	const high = ones * 128
	// Three successive 8-byte words place the eight lead bytes in
	// disjoint lanes. Each of the other sixteen bytes must be 10xxxxxx.
	const a0 uint64 = 0x00ff0000ff0000ff
	const a1 uint64 = 0xff0000ff0000ff00
	const a2 uint64 = 0x0000ff0000ff0000
	bias := ones * 31 // masked lead + (128-0x61) sets bit 7 at E1
	if escapeLines {
		bias = ones * 29
	}
	i := 0
	for len(s) >= 24 {
		block := s[:24]
		x, y, z := binary.LittleEndian.Uint64(block), binary.LittleEndian.Uint64(block[8:]), binary.LittleEndian.Uint64(block[16:])
		if x&y&z&high != high || (x&^a0|y&^a1|z&^a2)&(high>>1) != 0 {
			break
		}
		leads := (x&a0 | y&a1 | z&a2) &^ high
		if (leads+bias)&^(leads+19*ones)&high != high {
			break
		}
		i += 24
		s = s[24:]
	}
	return i
}

// Each lane starts a possible UTF-8 sequence. Count a continuation
// only if the lead and every byte before it belong to a valid prefix.
// Look ahead by at most three bytes, including at a word boundary.
func countMBWords(s string) (int, int) { return countMBSlice([]byte(s)) }

func countMBSlice(s []byte) (pos, count int) {
	const ones uint64 = 0x0101010101010101
	const high = ones * 128
	var second, third, fourth uint64
	skipped := 0
	end := len(s)
	for len(s) >= 11 {
		x := binary.LittleEndian.Uint64(s)
		if x&high == 0 {
			second, third, fourth = 0, 0, 0
			s = s[8:]
			continue
		}
		y := binary.LittleEndian.Uint64(s[1:])
		z, w := binary.LittleEndian.Uint64(s[2:]), binary.LittleEndian.Uint64(s[3:])
		u := x &^ high
		// Bias the 7-bit payload, one byte at a time without carries.
		// The high bit marks a lead in C2..F4 followed by 80..BF.
		second = x & (u + 62*ones) &^ (u + 11*ones) & y &^ (y << 1) & high
		// E0 and F0 have a zero low nibble and disallow short forms.
		// ED disallows surrogates, F4 anything above U+10FFFF.
		a0, b90 := y<<2, y<<2|y<<3
		three, four := x<<2, x<<3
		e0f0 := three &^ ((u & (15 * ones)) + 127*ones)
		ed := (u + 19*ones) &^ (u + 18*ones)
		f4 := u + 12*ones
		second &^= e0f0&^(a0|four&b90) | ed&a0 | f4&b90
		third = second & three & z &^ (z << 1)
		fourth = third & four & w &^ (w << 1)
		// Each lane contributes 0..3. The sum of all eight lanes
		// fits in the top byte of the product.
		extra := second>>7 + third>>7 + fourth>>7
		skipped += int(extra * ones >> 56)
		s = s[8:]
	}
	// Lanes seven, six and five start sequences that can continue
	// past this word. Align their covered tail positions to bits
	// 0, 8 and 16. A position can only belong to one prefix.
	pos = end - len(s) + bits.OnesCount64(second>>63|third>>55|fourth>>47)
	return pos, pos - skipped
}

func (r *run) utf8Length(s string) int {
	_, count := r.utf8Prefix(s, len(s), nil)
	return count
}

// Consume at most want (possibly malformed) characters. Prefix
// scanners stay inside the window. The final scalar loop handles
// the tail without splitting an incomplete sequence. A substring
// only needs a buffer when an invalid byte is encountered.
func (r *run) utf8Prefix(s string, want int, out *strings.Builder) (pos, count int) {
	from, next := 0, 32768
	for pos < len(s) && count < want {
		if pos >= next {
			r.poll()
			next = pos + min(len(s)-pos, stringWindow)
		}
		n := min(len(s)-pos, want-count, next-pos)
		if n < 8 {
			width, valid := mbRune(s[pos:])
			if !valid && out != nil {
				r.alloc(pos - from + 1)
				out.WriteString(s[from:pos])
				out.WriteByte('?')
				from = pos + width
			}
			pos += width
			count++
			continue
		}
		block := s[pos : pos+n]
		ascii := asciiPrefix([]byte(block))
		block = block[ascii:]
		count += ascii
		if len(block) >= 24 && block[0]&0xf0 == 0xe0 && block[3]&0xf0 == 0xe0 {
			k := triplePrefix(block, false)
			count += k / 3
			block = block[k:]
		}
		if len(block) >= 128 {
			var consumed, chars int
			if out == nil {
				consumed, chars = countMBBlocks(block)
				if consumed == 0 {
					consumed, chars = countMBWords(block)
				}
			} else {
				consumed, chars = countUTF8Blocks(block, 0)
			}
			block = block[consumed:]
			count += chars
		}
		for len(block) >= 8 {
			if block[0] < utf8.RuneSelf {
				k := bits.TrailingZeros64(textWord(block)&textHighBits) / 8
				count += k
				block = block[k:]
				continue
			}
			width, valid := multibyteWidth(block)
			if !valid && out != nil {
				at := pos + n - len(block)
				r.alloc(at - from + 1)
				out.WriteString(s[from:at])
				out.WriteByte('?')
				from = at + width
			}
			count++
			block = block[width:]
		}
		pos += n - len(block)
	}
	if from != 0 {
		r.alloc(pos - from)
		out.WriteString(s[from:pos])
	}
	return
}

func (r *run) mbSubstring(s string, offset, length int64, enc mbEncoding) Value {
	switch enc {
	case mbUCS2:
		return r.fixedSubstring(s, offset, length, 2)
	case mbUCS4:
		return r.fixedSubstring(s, offset, length, 4)
	case mbUTF16, mbUTF16LE, mbUTF16BE:
		return r.utf16Substring(s, offset, length, enc)
	case mbBytes:
		start, end := substringRange(len(s), offset, length)
		return r.substring(s, start, end)
	case mbUTF8:
	default:
		fail("ValueError", "unsupported encoding for mb_substr")
	}
	if length == 0 || offset >= int64(len(s)) {
		return String("")
	}
	// A suffix can be located from the end when all traversed runes
	// are valid. Invalid sequences require mbstring's forward grouping.
	if offset < 0 && offset >= -4096 {
		pos, remaining := len(s), -offset
		for remaining > 0 && pos > 0 {
			c, n := utf8.DecodeLastRuneInString(s[:pos])
			if c == utf8.RuneError && n == 1 {
				break
			}
			pos -= n
			remaining--
		}
		if remaining == 0 || pos == 0 {
			r.byteWork(len(s) - pos)
			size, last := int(-offset-remaining), len(s)
			_, take := substringRange(size, 0, length)
			for drop := size - take; drop > 0; drop-- {
				_, n := utf8.DecodeLastRuneInString(s[:last])
				last -= n
			}
			return r.substring(s, pos, last)
		}
	}
	// Non-negative indices need only an upper bound. The scan ends
	// naturally if there are fewer characters than the caller requested.
	upper := len(s)
	if offset < 0 || length < 0 {
		upper = r.mbLength(s, enc)
	}
	start, end := substringRange(upper, offset, length)
	if start == end {
		return String("")
	}
	if end <= len(s)/4 {
		r.byteWork(4 * end)
	} else {
		r.byteWork(len(s))
	}
	from, _ := r.utf8Prefix(s, start, nil)
	if from == len(s) {
		return String("")
	}
	var out strings.Builder
	size, _ := r.utf8Prefix(s[from:], end-start, &out)
	if out.Len() != 0 {
		return String(out.String())
	}
	return r.substring(s, from, from+size)
}

// mbstring slices UCS-2, UCS-4 and UTF-32 as fixed-width strings.
// Negative indices use the number of complete units. A positive range
// extending beyond the last complete one includes any remaining bytes.
func (r *run) fixedSubstring(s string, start, length int64, width int) Value {
	units := int64(len(s) / width)
	if start < 0 {
		start = max(int64(0), units+start)
	}
	if start > units {
		return String("")
	}
	if length < 0 {
		length = max(int64(0), units+length-start)
	}
	from, end := int(start)*width, len(s)
	if length <= units-start {
		end = from + int(length)*width
	}
	return r.substring(s, from, end)
}

// UTF-16 (without an explicit byte order) consumes the BOM and emits
// big-endian units. With an explicit order U+FEFF is ordinary data.
func (r *run) utf16Substring(s string, start, length int64, enc mbEncoding) Value {
	if length == 0 {
		return String("")
	}
	size := len(s)/2 + len(s)%2
	if start < 0 || length < 0 {
		size = r.mbLength(s, enc)
	}
	first, last := substringRange(size, start, length)
	if first == last {
		return String("")
	}
	s, le := utf16Body(s, enc)
	if last <= len(s)/4 {
		r.byteWork(4 * last)
	} else {
		r.byteWork(len(s))
	}
	var out strings.Builder
	swap := le && enc == mbUTF16
	hi := 0
	if le {
		hi = 1
	}
	from, pos, next := -1, 0, stringWindow
	for j := 0; j < last && pos < len(s); j++ {
		if pos >= next {
			r.poll()
			next = pos + min(len(s)-pos, stringWindow)
		}
		if j == first {
			from = pos
		}
		width := min(len(s)-pos, 2)
		valid := width == 2
		if valid {
			high := s[pos+hi]
			if high >= 0xd8 && high < 0xe0 {
				valid = high < 0xdc && len(s)-pos >= 4 && s[pos+2+hi]&0xfc == 0xdc
				if valid {
					width = 4
				}
			}
		}
		if from >= 0 && (!valid || swap) {
			charge := width
			if !valid {
				charge = 2
			}
			r.alloc(pos - from + charge)
			out.WriteString(s[from:pos])
			if !valid {
				if enc == mbUTF16LE {
					out.WriteString("?\x00")
				} else {
					out.WriteString("\x00?")
				}
			} else {
				for j := 0; j < width; j += 2 {
					out.WriteByte(s[pos+j+1])
					out.WriteByte(s[pos+j])
				}
			}
			from = pos + width
		}
		pos += width
	}
	if from < 0 {
		return String("")
	}
	if out.Len() == 0 {
		return r.substring(s, from, pos)
	}
	r.alloc(pos - from)
	out.WriteString(s[from:pos])
	return String(out.String())
}
