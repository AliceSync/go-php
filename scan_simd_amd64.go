//go:build goexperiment.simd && amd64 && !purego

package php

import (
	"math/bits"
	"simd/archsimd"
)

// Stage bounded chunks on the stack. A string-to-byte conversion per
// vector forces a runtime copy on some toolchains. Never use unsafe.
// All vector loads are in bounds. Without AVX2, try the portable
// vector prefix scanner where applicable. The scalar path handles tails.
// Keep vector temporaries local to each chunk. Clear the upper
// registers before another copy or a return to scalar Go code.
func countUTF8Blocks(s string, mask byte) (int, int) {
	return scanUTF8Blocks(s, mask, false)
}

// Length and offset scans can count malformed sequences in place.
// Emitting replacement characters still requires the exact break point.
func countMBBlocks(s string) (int, int) { return scanUTF8Blocks(s, 0, true) }

func scanUTF8Blocks(s string, mask byte, mb bool) (i, count int) {
	if !archsimd.X86.AVX2() {
		if mb {
			return countMBVectors(s)
		}
		return countUTF8Vectors(s, mask)
	}
	var buf [1024]byte
	for len(s)-i >= 32 {
		n := copy(buf[:], s[i:])
		done, runes := countUTF8Bytes(buf[:n], mask, mb)
		archsimd.ClearAVXUpperBits()
		i += done
		count += runes
		if done+32 <= n {
			break
		}
	}
	return i, count
}

func countUTF8Bytes(s []byte, mask byte, mb bool) (i, count int) {
	for len(s)-i >= 32 {
		x := loadBytes32(s[i:])
		if mask != 0 {
			stop := x.Less(archsimd.BroadcastUint8x32(0x20)).
				Or(x.Equal(archsimd.BroadcastUint8x32('"'))).
				Or(x.Equal(archsimd.BroadcastUint8x32('\\')))
			if mask&jsonUnescapedSlashes != 0 {
				stop = stop.Or(x.Equal(archsimd.BroadcastUint8x32('/')))
			}
			// U+2028/U+2029 start with E2. Let the scalar scanner
			// distinguish them without crossing a vector boundary.
			if mask&jsonEscapeLines != 0 {
				stop = stop.Or(x.Equal(archsimd.BroadcastUint8x32(0xe2)))
			}
			if stop.ToBits() != 0 {
				break
			}
		}
		high := x.AsInt8x32().Less(archsimd.Int8x32{}).ToBits()
		if high == 0 {
			i += 32
			count += 32
			continue
		}
		// A lead byte requires one, two or three continuation bytes.
		// Signed byte comparisons classify 80..bf, 80..df and 80..ef.
		cont := x.AsInt8x32().Less(archsimd.BroadcastInt8x32(-64)).ToBits()
		lead := high &^ cont
		three := high &^ x.AsInt8x32().Less(archsimd.BroadcastInt8x32(-32)).ToBits()
		four := high &^ x.AsInt8x32().Less(archsimd.BroadcastInt8x32(-16)).ToBits()
		// Map 0xc2..0xf4 to the first 51 signed byte values.
		validLead := x.Sub(archsimd.BroadcastUint8x32(0x42)).AsInt8x32().Less(archsimd.BroadcastInt8x32(-77)).ToBits()
		invalid := lead &^ validLead
		// Reject overlong sequences, UTF-16 surrogates and > U+10FFFF.
		e0 := x.Equal(archsimd.BroadcastUint8x32(0xe0)).ToBits()
		ed := x.Equal(archsimd.BroadcastUint8x32(0xed)).ToBits()
		var disallowed uint32
		if e0|ed != 0 {
			belowA0 := x.AsInt8x32().Less(archsimd.BroadcastInt8x32(-96)).ToBits()
			disallowed = e0<<1&belowA0 | ed<<1&^belowA0
		}
		if four != 0 {
			below90 := x.AsInt8x32().Less(archsimd.BroadcastInt8x32(-112)).ToBits()
			disallowed |= x.Equal(archsimd.BroadcastUint8x32(0xf0)).ToBits()<<1&below90 |
				x.Equal(archsimd.BroadcastUint8x32(0xf4)).ToBits()<<1&^below90
		}
		// Leave an incomplete suffix (and its lead byte) for the next
		// iteration. No state carries across blocks or polling boundaries.
		take := 32
		switch {
		case lead&(1<<31) != 0:
			take = 31
		case three&(1<<30) != 0:
			take = 30
		case four&(1<<29) != 0:
			take = 29
		}
		if invalid|disallowed == 0 && cont == lead<<1|three<<2|four<<3 {
			count += 32 - bits.OnesCount32(cont)
			if take != 32 {
				count--
			}
		} else if !mb {
			break
		} else {
			// A continuation contributes no new character only if every
			// earlier byte in that prefix was accepted. A stray one counts
			// as one replacement. Never join across a rejected second byte.
			second := cont & ((lead &^ invalid) << 1) &^ disallowed
			third := cont & (second << 1) & (three << 2)
			fourth := cont & (third << 1) & (four << 3)
			cont = second | third | fourth
			count += take - bits.OnesCount32(cont&(^uint32(0)>>(32-take)))
		}
		i += take
	}
	return i, count
}

// Skip plain ASCII until a quote, backslash, control byte, non-ASCII
// character or (when escaping slashes) a forward slash is encountered.
func plainJSONBlocks(s string, slash bool) int {
	if !archsimd.X86.AVX2() {
		return prefixVectors(s, 0, slash)
	}
	i := 0
	var buf [1024]byte
	for len(s)-i >= 32 {
		n := copy(buf[:], s[i:])
		done := plainJSONBytes(buf[:n], slash)
		archsimd.ClearAVXUpperBits()
		i += done
		if done+32 <= n {
			break
		}
	}
	return i
}

func plainJSONBytes(s []byte, slash bool) int {
	i := 0
	space := archsimd.BroadcastInt8x32(32)
	quotation := archsimd.BroadcastUint8x32('"')
	backslash := archsimd.BroadcastUint8x32('\\')
	forward := archsimd.BroadcastUint8x32('/')
	for len(s)-i >= 32 {
		x := loadBytes32(s[i:])
		stop := x.AsInt8x32().Less(space).
			Or(x.Equal(quotation)).
			Or(x.Equal(backslash))
		if slash {
			stop = stop.Or(x.Equal(forward))
		}
		if mask := stop.ToBits(); mask != 0 {
			return i + bits.TrailingZeros32(mask)
		}
		i += 32
	}
	return i
}

const hasVectorScan = true

func portableJSONScan() bool { return hasPortableVectors && !archsimd.X86.AVX2() }

// After subtracting first+128 the ASCII range maps to signed -128..-103.
// Other bytes, including all high-bit bytes, remain outside that interval.
func caseAVX2(s []byte, first byte) int {
	if len(s) < 192 || !archsimd.X86.AVX2() {
		return 0
	}
	base := archsimd.BroadcastUint8x32(first + 128)
	limit := archsimd.BroadcastInt8x32(-102)
	toggle := archsimd.BroadcastUint8x32(0x20)
	i := 0
	for len(s)-i >= 32 {
		x := loadBytes32(s[i:])
		inRange := x.Sub(base).AsInt8x32().Less(limit)
		storeBytes32(s[i:], x.Xor(toggle.Masked(inRange)))
		i += 32
	}
	archsimd.ClearAVXUpperBits()
	return i
}

// Scan full vectors only. The caller bounds each input to one poll
// window and checks the first possible match again with scalar code.
func casePrefixBlocks(s string, first byte) int {
	if !archsimd.X86.AVX2() {
		return prefixVectors(s, first, false)
	}
	i := 0
	var buf [1024]byte
	for len(s)-i >= 32 {
		n := copy(buf[:], s[i:])
		done := casePrefixBytes(buf[:n], first)
		archsimd.ClearAVXUpperBits()
		i += done
		if done+32 <= n {
			break
		}
	}
	return i
}

func casePrefixBytes(s []byte, first byte) int {
	base := archsimd.BroadcastUint8x32(first + 128)
	limit := archsimd.BroadcastInt8x32(-102)
	j := 0
	for len(s)-j >= 32 {
		if loadBytes32(s[j:]).Sub(base).AsInt8x32().Less(limit).ToBits() != 0 {
			break
		}
		j += 32
	}
	return j
}

// Keep one bit per code unit. A high surrogate at the end of a vector
// can pair with the first low surrogate of the next. Return the last
// unit to the scalar tail so it can look one unit ahead as well.
func utf16PairBlocks(s string, le bool) (int, int) {
	if !archsimd.X86.AVX2() || len(s) < 32 {
		return 0, 0
	}
	lanes := uint32(0x55555555)
	if le {
		lanes <<= 1
	}
	var buf [1024]byte
	var carry uint32
	done, pairs := 0, 0
	for len(s)-done >= 32 {
		n := min(len(buf), len(s)-done) &^ 31
		copy(buf[:n], s[done:done+n])
		k, next := utf16PairBytes(buf[:n], lanes, carry)
		archsimd.ClearAVXUpperBits()
		carry = next
		pairs += k
		done += n
	}
	return done - 2, pairs
}

func utf16PairBytes(s []byte, lanes, carry uint32) (int, uint32) {
	mask := archsimd.BroadcastUint8x32(0xfc)
	high := archsimd.BroadcastUint8x32(0xd8)
	low := archsimd.BroadcastUint8x32(0xdc)
	pairs := 0
	for len(s) >= 32 {
		x := loadBytes32(s).And(mask)
		hi := x.Equal(high).ToBits() & lanes
		lo := x.Equal(low).ToBits()
		pairs += bits.OnesCount32((hi<<2 | carry) & lo)
		carry = hi >> 30
		s = s[32:]
	}
	return pairs, carry
}
