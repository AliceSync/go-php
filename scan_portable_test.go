//go:build goexperiment.simd && go1.27 && !purego

package php

import (
	"simd"
	"strings"
	"testing"
)

func TestVectorCaseDispatch(t *testing.T) {
	width := simd.BroadcastUint8s(0).Len()
	t.Logf("emulated=%t width=%d", simd.Emulated(), width)
	buf := []byte(strings.Repeat("Q", 4099))
	n := foldCaseVectors(buf, 'A')
	want := len(buf) / width * width
	if simd.Emulated() {
		want = 0
	}
	if n != want || string(buf) != strings.Repeat("q", want)+strings.Repeat("Q", len(buf)-want) {
		t.Fatalf("case conversion covered %d bytes, want %d", n, want)
	}
	// Cover all byte values and lengths near the threshold. The
	// caller converts the scalar tail, so it must be left untouched.
	for _, first := range []byte{'a', 'A'} {
		for _, size := range []int{63, 64, 65, 64 + width - 1, 255, 256, 257, 512, 1023, 1024, 1025} {
			buf := make([]byte, size)
			for i := range buf {
				buf[i] = byte(i)
			}
			n := foldCaseVectors(buf, first)
			want := size / width * width
			if size < 64 || simd.Emulated() {
				want = 0
			}
			if n != want {
				t.Fatalf("size %d: processed %d, want %d", size, n, want)
			}
			for i, got := range buf {
				c := byte(i)
				if i < n && c-first < 26 {
					c ^= 0x20
				}
				if got != c {
					t.Fatalf("first %c size %d at %d: %#x, want %#x", first, size, i, got, c)
				}
			}
		}
	}
}

// Exercise this backend directly even when AVX2 has higher dispatch priority.
func TestVectorUTF16Dispatch(t *testing.T) {
	width := simd.BroadcastUint8s(0).Len()
	for i, units := range []string{"\xd8\x3d\xdc\xe6", "\x3d\xd8\xe6\xdc"} {
		for _, m := range []int{1, 767, 768, 769, 1023, 1024, 2047, 2048, 2049, 2050, 2051, 4095, 4096, 4098, 32768, 32770} {
			input := ("\x00\x00" + strings.Repeat(units, m/4+1))[:m&^1]
			n, count := utf16PairVectors(input, i != 0)
			if simd.Emulated() || len(input) < 768 {
				if n != 0 || count != 0 {
					t.Fatalf("processed %d bytes on fallback", n)
				}
				continue
			}
			want := (len(input) - 2) / width * width
			if n != want || count != utf16Pairs([]byte(input[:n+2]), i != 0) {
				t.Fatalf("endian %d length %d: processed %d, counted %d", i, m, n, count)
			}
		}
	}
}

// Every byte with and without slash escaping. A match can send its
// whole chunk back to the scalar loop but cannot be skipped.
func TestVectorPrefixDispatch(t *testing.T) {
	width := simd.BroadcastUint8s(0).Len()
	// Leave either a scalar tail or one unpaired vector followed by
	// that tail. The last full vector must participate in the check.
	for _, length := range []int{4099, 4099 + width} {
		buf := []byte(strings.Repeat("=", length))
		for _, mode := range []struct {
			first byte
			slash bool
		}{{'A', false}, {'a', false}, {0, false}, {0, true}} {
			for _, index := range []int{0, width - 1, width, 2*width - 1, 511, 512, 1023, 1024, 2047, 3072, 4096, length - 4, length - 1} {
				for i := range 256 {
					c := byte(i)
					buf[index] = c
					n := prefixVectors(string(buf), mode.first, mode.slash)
					stop := c-mode.first < 26
					if mode.first == 0 {
						stop = c < 32 || c >= 128 || c == '"' || c == '\\' || mode.slash && c == '/'
					}
					want := len(buf) / width * width
					if simd.Emulated() {
						want = 0
					} else if stop && index < want {
						want = index / 512 * 512
					}
					if n != want {
						t.Fatalf("length %d, mode %+v, index %d, byte %#x: processed %d, want %d", length, mode, index, c, n, want)
					}
				}
				buf[index] = '='
			}
		}
	}
}

func TestVectorMBDispatch(t *testing.T) {
	for _, unit := range []string{"\xf0\x9f\x93\xa6", "\xe0\xa0!", "\xf4\x90\x80\x80", "\xed\xa0\x80", "a世é"} {
		data := strings.Repeat(unit, 4098/len(unit)+1)
		for _, size := range []int{767, 768, 769, 1023, 1024, 1025, 1026, 1027, 2048, 2049, 4098} {
			s := data[:size]
			n, count := countMBVectors(s)
			if simd.Emulated() || size < 768 {
				if n != 0 || count != 0 {
					t.Fatalf("fallback %d/%d", n, count)
				}
			} else if n == 0 || count == 0 {
				t.Fatalf("no progress for %d-byte window of %q", size, unit)
			}
			checkScan(t, s)
		}
	}
}

func TestVectorUTF8Dispatch(t *testing.T) {
	width := simd.BroadcastUint8s(1).Len()
	text := strings.Repeat("汉a📦", 1024)
	for _, mask := range []byte{0, jsonSpecial, jsonSpecial | jsonUnescapedSlashes | jsonEscapeLines} {
		n, runes := countUTF8Vectors(text, mask)
		if simd.Emulated() {
			if n != 0 || runes != 0 {
				t.Fatalf("fallback processed %d bytes", n)
			}
		} else if n != len(text) || runes != 3072 {
			t.Fatalf("mask %x processed %d bytes / %d characters", mask, n, runes)
		}
	}
	// Move each incomplete, invalid or escapable sequence across the
	// vector, scratch-buffer and look-behind boundaries.
	for _, pivot := range []int{width, 1024, 2048} {
		for i := pivot - 4; i <= pivot+3; i++ {
			for _, seq := range []string{"\xe0\x9f\x80", "\xed\xa0\x80", "\xf0\x8f\xbf\xbf", "\xf4\x90\x80\x80", "\xc0\x80", "\xc1\xbf", "\xf5\x80\xbf\x80", "\xff", "\x80", "é", "本", "📦", "\u2028", "\u2029", "\n", "\"", "\\", "/"} {
				checkScan(t, strings.Repeat("a", i)+seq+text[:1024])
				checkScan(t, strings.Repeat("a", i)+seq)
			}
		}
	}
}
