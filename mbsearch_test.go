package php

import (
	"context"
	"errors"
	"math"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestBuiltinSearchBoundaries(t *testing.T) {
	ctx := context.Background()
	vm := New()
	cases := []struct {
		input, needle, encoding string
		off                     int64
		want                    Value
	}{
		{"\x80A", "A", "UTF-8", 0, Int(0)},
		{"\x80A", "A", "UTF-8", 1, Int(0)},
		{"\x80A", "A", "UTF-8", -2, Null()},
		{"\xc0\xafA", "A", "UTF-8", 2, Int(1)},
		{"\xe0\x80A", "A", "UTF-8", 1, Bool(false)},
		{"\xe1A", "A", "UTF-8", 1, Null()},
		{"\xf0\x9fA", "", "UTF-8", 1, Null()},
		{"a\xc2", "a", "UTF-8", 2, Null()},
		{"X", "\x80", "UTF-8", math.MinInt64, Null()},
		{"X", "", "UTF-8", math.MaxInt64, Null()},
		{"\xff?A", "?", "ASCII", 0, Int(1)},
		{"\xff?A", "\x80", "ASCII", 0, Int(0)},
		{"\xff?A", "\x80", "8bit", 0, Bool(false)},
		{"\xd8\x00\x00?\x00A", "\x00?", "UTF-16BE", 0, Int(1)},
		{"\xd8\x00\x00?\x00A", "\xdc\x00", "UTF-16BE", 0, Int(0)},
		{"\xff\xfeA\x00Z\x00", "\x00Z", "UTF-16", 0, Int(1)},
		{"\x00A\x00z\x00", "\x00", "UTF-16BE", -1, Int(2)},
	}
	for i, tc := range cases {
		got, err := vm.Call(ctx, "mb_strpos", String(tc.input), String(tc.needle), Int(tc.off), String(tc.encoding))
		if tc.want.IsNull() {
			if !errors.Is(err, ErrorKind("ValueError")) {
				t.Errorf("%d: expected ValueError, got %v, %v", i, got, err)
			}
		} else if err != nil || got != tc.want {
			t.Errorf("%d: got %v, %v, want %v", i, got, err, tc.want)
		}
	}
}

func TestBuiltinSearchWindows(t *testing.T) {
	ctx := context.Background()
	vm := New()
	for _, part := range []string{"a", "π", "中", "💻", "aπ中💻"} {
		prefix := strings.Repeat(part, stringWindow+11)
		s := String(prefix + "!end")
		n := int64(utf8.RuneCountInString(prefix))
		for _, off := range []int64{0, 8, n - 1, n, -4, -n, -n - 4} {
			v, err := vm.Call(ctx, "mb_strpos", s, String("!"), Int(off))
			if err != nil || v != Int(n) {
				t.Errorf("%q off=%d: got %v %v, want %d", part, off, v, err, n)
			}
		}
	}
	// All possible input bytes in each lane, including a window's tail.
	raw := strings.Repeat("\x80", stringWindow+23)
	for k := 0; k <= 8; k++ {
		input := raw + strings.Repeat("x", k) + "!"
		v, err := vm.Call(ctx, "mb_strpos", String(input), String("!"), Int(-1))
		if err != nil || v != Int(int64(k)) {
			t.Errorf("k=%d got %v, %v", k, v, err)
		}
	}
	for lane := 0; lane < 8; lane++ {
		for b := 0; b < 256; b++ {
			word := uint64(0x8080808080808080)&^(uint64(255)<<(lane*8)) | uint64(b)<<(lane*8)
			if (searchStarts(word) == 1) != utf8.RuneStart(byte(b)) {
				t.Fatalf("lane=%d, byte=%x", lane, b)
			}
		}
	}
}
