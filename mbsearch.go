package php

import (
	"math/bits"
	"unicode/utf8"
)

// Positions in mb_strpos count non-continuation bytes. This is different
// from mb_strlen's treatment of malformed UTF-8. The high bit of each byte
// below is set exactly when its two high bits are 10.
func searchStarts(word uint64) int {
	return 8 - bits.OnesCount64(word&^(word<<1)&textHighBits)
}

func (r *run) searchOffset(s string, offset int64) int {
	if offset > int64(len(s)) || offset < -int64(len(s)) {
		fail("ValueError", "mb_strpos(): offset out of range")
	}
	if offset < 0 {
		// A negative offset counts starts backwards, even in a damaged string.
		pos, remaining, checked := len(s), -int(offset), len(s)
		for remaining > 0 {
			if pos == 0 {
				fail("ValueError", "mb_strpos(): offset out of range")
			}
			if checked-pos >= stringWindow {
				r.poll()
				checked = pos
			}
			if pos >= 8 && remaining > 8 {
				remaining -= searchStarts(textWord(s[pos-8 : pos]))
				pos -= 8
			} else {
				pos--
				if utf8.RuneStart(s[pos]) {
					remaining--
				}
			}
		}
		return pos
	}
	// A positive offset advances by the width suggested by each lead
	// byte. Reject a truncated step before computing a slice boundary.
	pos, remaining, checked := 0, int(offset), 0
	for remaining > 0 {
		if pos >= len(s) {
			fail("ValueError", "mb_strpos(): offset out of range")
		}
		if pos-checked >= stringWindow {
			r.poll()
			checked = pos
		}
		if remaining >= 8 && len(s)-pos >= 8 && textWord(s[pos:])&textHighBits == 0 {
			pos += 8
			remaining -= 8
			continue
		}
		width := 1
		switch c := s[pos]; {
		case c >= 0xc2 && c < 0xe0:
			width = 2
		case c >= 0xe0 && c < 0xf0:
			width = 3
		case c >= 0xf0 && c <= 0xf4:
			width = 4
		}
		if width > len(s)-pos {
			fail("ValueError", "mb_strpos(): offset out of range")
		}
		pos += width
		remaining--
	}
	return pos
}

// Count only the bytes preceding the match, never the whole input for a
// near-start hit. The word and tail loops use the same character rule.
func (r *run) searchPosition(s, needle string, offset int64) Value {
	r.byteWork(len(s))
	start := r.searchOffset(s, offset)
	hit := r.indexString(s[start:], needle)
	if hit < 0 {
		return Bool(false)
	}
	prefix := s[:start+hit]
	r.byteWork(len(prefix))
	n := 0
	for len(prefix) >= 8 {
		size := min(stringWindow, len(prefix)&^7)
		for i := 0; i < size; i += 8 {
			n += searchStarts(textWord(prefix[i:]))
		}
		prefix = prefix[size:]
		if len(prefix) >= 8 {
			r.poll()
		}
	}
	for i := 0; i < len(prefix); i++ {
		if utf8.RuneStart(prefix[i]) {
			n++
		}
	}
	return Int(int64(n))
}
