//go:build goexperiment.simd && go1.27 && !purego

package php

import (
	"encoding/binary"
	"simd"
)

const hasPortableVectors = true

// Subtraction wraps, placing just the ASCII letter range at -128..-103.
func foldCaseVectors(buf []byte, first byte) int {
	if len(buf) < 64 || simd.Emulated() {
		return 0
	}
	base := simd.BroadcastUint8s(first + 128)
	limit := simd.BroadcastInt8s(-102)
	toggle := simd.BroadcastUint8s(0x20)
	width := base.Len()
	i := 0
	for len(buf)-i >= width {
		v := simd.LoadUint8s(buf[i:])
		letters := v.Sub(base).BitsToInt8().Less(limit)
		v.Xor(toggle.Masked(letters)).Store(buf[i:])
		i += width
	}
	return i
}

// Each lane accumulates a count for one byte position. Only the high
// bytes of the UTF-16 code units participate in the final reduction.
// The last unit is lookahead, so a pair may cross a chunk boundary.
func utf16PairVectors(s string, le bool) (done, pairs int) {
	const chunk = 2048
	if len(s) < 768 || simd.Emulated() {
		return
	}
	mask := simd.BroadcastUint8s(0xfc)
	high := simd.BroadcastUint8s(0xd8)
	low := simd.BroadcastUint8s(0xdc)
	ones := simd.BroadcastUint8s(1)
	width := mask.Len()
	if width < 16 || width > chunk || width%2 != 0 {
		return
	}
	offset := 0
	if le {
		offset = 1
	}
	// A chunk contains at most 128 vectors (at least 16 bytes each).
	var buf [chunk + 2]byte
	for len(s) >= width+2 {
		n := copy(buf[:], s)
		var count simd.Uint8s
		i := 0
		for n-i >= width+2 {
			a, b := simd.LoadUint8s(buf[i:]), simd.LoadUint8s(buf[i+2:])
			m := a.Xor(high).Or(b.Xor(low)).And(mask).Equal(simd.Uint8s{})
			count = count.Add(ones.Masked(m))
			i += width
		}
		count.Store(buf[:])
		for j := offset; j < width; j += 2 {
			pairs += int(buf[j])
		}
		s = s[i:]
		done += i
	}
	return
}

// With first=0 skip plain JSON bytes. Otherwise skip until an ASCII
// letter in [first, first+25]. A single hit sends the entire affected
// chunk to the scalar scanner. No architecture-specific mask layout.
func prefixVectors(s string, first byte, slash bool) (done int) {
	const chunk = 512
	if len(s) < 1024 || simd.Emulated() {
		return 0
	}
	base := simd.BroadcastUint8s(first)
	last := simd.BroadcastUint8s(25)
	width := base.Len()
	if width < 16 || width > chunk || width%8 != 0 {
		return 0
	}
	space := simd.BroadcastInt8s(' ')
	quote, escape := simd.BroadcastUint8s('"'), simd.BroadcastUint8s('\\')
	forward := simd.BroadcastUint8s('/')
	var buf [chunk]byte
	for len(s) >= width {
		n := copy(buf[:], s)
		var stop simd.Mask8s
		i := 0
		if first != 0 {
			// Subtraction wraps. A letter maps to 0..25. A single
			// comparison of the per-lane minima covers the entire chunk.
			nearest := simd.BroadcastUint8s(255)
			other := nearest
			for n-i >= 2*width {
				a, b := simd.LoadUint8s(buf[i:]), simd.LoadUint8s(buf[i+width:])
				nearest = nearest.Min(a.Sub(base))
				other = other.Min(b.Sub(base))
				i += 2 * width
			}
			nearest = nearest.Min(other)
			if n-i >= width {
				v := simd.LoadUint8s(buf[i:])
				nearest = nearest.Min(v.Sub(base))
				i += width
			}
			stop = nearest.SubSaturated(last).Equal(simd.Uint8s{})
		} else {
			for n-i >= 2*width {
				x, y := simd.LoadUint8s(buf[i:]), simd.LoadUint8s(buf[i+width:])
				// Signed minima catch controls and non-ASCII bytes in
				// either vector. A hit sends the chunk to the scalar reader.
				low := x.BitsToInt8().Min(y.BitsToInt8()).Less(space)
				symbols := x.Equal(quote).Or(y.Equal(quote)).Or(x.Equal(escape)).Or(y.Equal(escape))
				if slash {
					symbols = symbols.Or(x.Equal(forward)).Or(y.Equal(forward))
				}
				stop = stop.Or(low).Or(symbols)
				i += 2 * width
			}
			if n-i >= width {
				v := simd.LoadUint8s(buf[i:])
				m := v.BitsToInt8().Less(space).Or(v.Equal(quote)).Or(v.Equal(escape))
				if slash {
					m = m.Or(v.Equal(forward))
				}
				stop = stop.Or(m)
				i += width
			}
		}
		simd.BroadcastUint8s(1).Masked(stop).Store(buf[:])
		for j := 0; j < width; j += 8 {
			if binary.LittleEndian.Uint64(buf[j:]) != 0 {
				return done
			}
		}
		done += i
		s = s[i:]
	}
	return done
}

// Count the continuation bytes accepted by mbstring. A valid two-byte
// prefix of an incomplete three-byte character counts as one character.
// Lane i examines the four-byte window starting at i, so no carry state
// is needed across vectors or scratch buffers.
func countMBVectors(s string) (done, count int) {
	const chunk = 1024
	if len(s) < 768 || simd.Emulated() {
		return 0, 0
	}
	ones := simd.BroadcastUint8s(1)
	width := ones.Len()
	if width < 16 || width > chunk || width > len(s)-3 {
		return 0, 0
	}
	cont := simd.BroadcastInt8s(-64)
	a0, b90 := simd.BroadcastInt8s(-96), simd.BroadcastInt8s(-112)
	e0, ed := simd.BroadcastUint8s(0xe0), simd.BroadcastUint8s(0xed)
	f0, f4 := simd.BroadcastUint8s(0xf0), simd.BroadcastUint8s(0xf4)
	var buf [chunk + 3]byte
	skipped := 0
	for len(s)-done >= width+3 {
		n := copy(buf[:], s[done:])
		i := 0
		// At most 64 vectors, each lane contributes at most three.
		var extra simd.Uint8s
		for n-i >= width+3 {
			x := simd.LoadUint8s(buf[i:])
			y := simd.LoadUint8s(buf[i+1:]).BitsToInt8()
			z := simd.LoadUint8s(buf[i+2:]).BitsToInt8()
			w := simd.LoadUint8s(buf[i+3:]).BitsToInt8()
			// Rotate 0xc2..0xf4 to -128..-78. A continuation is -128..-65.
			lead := x.Sub(simd.BroadcastUint8s(0x42)).BitsToInt8().Less(simd.BroadcastInt8s(-77))
			second := lead.And(y.Less(cont))
			bad := x.Equal(e0).And(y.Less(a0)).Or(x.Equal(ed).And(a0.LessEqual(y))).
				Or(x.Equal(f0).And(y.Less(b90))).Or(x.Equal(f4).And(b90.LessEqual(y)))
			third := x.BitsToInt8().GreaterEqual(simd.BroadcastInt8s(-32)).And(z.Less(cont))
			fourth := third.And(x.BitsToInt8().GreaterEqual(simd.BroadcastInt8s(-16))).And(w.Less(cont))
			add := ones.Add(ones.Masked(third)).Add(ones.Masked(fourth))
			extra = extra.Add(add.Masked(second).AndNot(simd.BroadcastUint8s(0xff).Masked(bad)))
			i += width
		}
		extra.Store(buf[:])
		for _, k := range buf[:width] {
			skipped += int(k)
		}
		done += i
	}
	// A final prefix can consume up to three of the lookahead bytes.
	for j := done - 3; j < done; j++ {
		if n, _ := mbRune(s[j:]); j+n > done {
			done = j + n
			break
		}
	}
	return done, done - skipped
}

// Check complete UTF-8 sequences by looking at the preceding three bytes
// of each position. A continuation is required exactly one byte after
// any lead, two after E0..F4 and three after F0..F4. Discard a chunk on
// any mismatch. The caller identifies the first bad byte or JSON escape.
func countUTF8Vectors(s string, mask byte) (done, count int) {
	const chunk = 1024
	if len(s) < 768 || simd.Emulated() {
		return 0, 0
	}
	ones := simd.BroadcastUint8s(1)
	width := ones.Len()
	if width < 16 || width > chunk || width%8 != 0 {
		return 0, 0
	}
	c0, e0, f0 := simd.BroadcastUint8s(0xc0), simd.BroadcastUint8s(0xe0), simd.BroadcastUint8s(0xf0)
	ed, f4 := simd.BroadcastUint8s(0xed), simd.BroadcastUint8s(0xf4)
	a0, b90 := simd.BroadcastInt8s(-96), simd.BroadcastInt8s(-112)
	fe := simd.BroadcastUint8s(0xfe)
	// The initial three zero bytes represent a valid ASCII prefix.
	var buf [chunk + 3]byte
outer:
	for len(s)-done >= width {
		if done != 0 {
			copy(buf[:3], s[done-3:done])
		}
		n := copy(buf[3:], s[done:])
		var reject simd.Mask8s
		var extra simd.Uint8s
		i := 0
		for n-i >= width {
			p3 := simd.LoadUint8s(buf[i:])
			p2 := simd.LoadUint8s(buf[i+1:])
			p := simd.LoadUint8s(buf[i+2:])
			x := simd.LoadUint8s(buf[i+3:])
			expected := p.And(c0).Equal(c0).Or(p2.And(e0).Equal(e0)).Or(p3.And(f0).Equal(f0))
			y := x.BitsToInt8()
			cont := y.Less(simd.BroadcastInt8s(-64))
			// C0, C1 and F5..FF are never valid UTF-8 bytes.
			invalid := x.And(fe).Equal(c0).Or(x.Min(simd.BroadcastUint8s(0xf5)).Equal(simd.BroadcastUint8s(0xf5)))
			bad := p.Equal(e0).And(y.Less(a0)).Or(p.Equal(ed).And(a0.LessEqual(y))).
				Or(p.Equal(f0).And(y.Less(b90))).Or(p.Equal(f4).And(b90.LessEqual(y)))
			reject = reject.Or(invalid).Or(bad).Or(expected.ToInt8s().NotEqual(cont.ToInt8s()))
			if mask != 0 {
				stop := x.SubSaturated(simd.BroadcastUint8s(31)).Equal(simd.Uint8s{}).
					Or(x.Equal(simd.BroadcastUint8s('"'))).Or(x.Equal(simd.BroadcastUint8s('\\')))
				if mask&jsonUnescapedSlashes != 0 {
					stop = stop.Or(x.Equal(simd.BroadcastUint8s('/')))
				}
				// The scalar tail distinguishes U+2028/U+2029 from other E2 sequences.
				if mask&jsonEscapeLines != 0 {
					stop = stop.Or(x.Equal(simd.BroadcastUint8s(0xe2)))
				}
				reject = reject.Or(stop)
			}
			extra = extra.Add(ones.Masked(cont))
			i += width
		}
		ones.Masked(reject).Store(buf[:])
		for j := 0; j < width; j += 8 {
			if binary.LittleEndian.Uint64(buf[j:]) != 0 {
				break outer
			}
		}
		extra.Store(buf[:])
		count += i
		for _, k := range buf[:width] {
			count -= int(k)
		}
		done += i
	}
	// Leave an incomplete trailing sequence for the caller. A subsequent
	// rejected chunk might contain the rest of a previously accepted lead.
	if done >= 3 {
		for j := done - 3; j < done; j++ {
			if int(utf8Leads[s[j]].width) > done-j {
				count--
				done = j
				break
			}
		}
	}
	return
}
