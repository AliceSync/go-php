package php

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func TestBuiltinMultibyteCase(t *testing.T) {
	ctx := context.Background()
	vm := New()
	for _, test := range []struct{ enc, in, lo, hi string }{
		{"UTF-8", "Straße ΣΣ ΟΣ Ι ﬃ", "straße σς ος ι ﬃ", "STRASSE ΣΣ ΟΣ Ι FFI"},
		{"UTF-8", "aΣ\u0301a AΣ\u0301", "aσ\u0301a aς\u0301", "AΣ\u0301A AΣ\u0301"},
		{"UTF-8", "a\xc3Z", "a?z", "A?Z"},
		{"ASCII", "A\xffz", "a?z", "A?Z"},
		{"Windows-1252", "\x9a\x9f\xdf", "\x9a\xff\xdf", "\x8a\x9fSS"},
		{"ISO-8859-1", "\xff\xe6\xdf", "\xff\xe6\xdf", "?\xc6SS"},
		{"UTF-16", "\xff\xfeA\x00z\x00", "\x00a\x00z", "\x00A\x00Z"},
		{"UTF-16LE", "A\x00\x3d\xd8\x00\xde", "a\x00\x3d\xd8\x00\xde", "A\x00\x3d\xd8\x00\xde"},
		{"UTF-16BE", "\x00A\xd8\x00\x00z\x00", "\x00a\x00?\x00z\x00?", "\x00A\x00?\x00Z\x00?"},
		{"UTF-32", "\xff\xfe\x00\x00A\x00\x00\x00", "\x00\x00\x00a", "\x00\x00\x00A"},
		{"UCS-2LE", "\xdf\x00", "\xdf\x00", "S\x00S\x00"},
		{"UCS-4LE", "\xdf\x00\x00\x00", "\xdf\x00\x00\x00", "S\x00\x00\x00S\x00\x00\x00"},
	} {
		for fn, want := range map[string]string{"mb_strtolower": test.lo, "mb_strtoupper": test.hi} {
			v, err := vm.Call(ctx, fn, String(test.in), String(test.enc))
			if err != nil || v != String(want) {
				t.Errorf("%s/%s input %x: got %q (%v), want %q", fn, test.enc, test.in, v, err, want)
			}
		}
	}
	for _, tc := range []struct {
		offset int64
		want   Value
	}{
		{-3, Int(1)}, {-1, Int(2)}, {0, Int(1)}, {3, Bool(false)}, {4, Null()}, {-4, Null()},
	} {
		got, err := vm.Call(ctx, "mb_strpos", String("💬字字"), String("字"), Int(tc.offset))
		if tc.want.IsNull() {
			if !errors.Is(err, ErrorKind("ValueError")) {
				t.Errorf("offset %d expected ValueError, got %v", tc.offset, err)
			}
		} else if err != nil || got != tc.want {
			t.Errorf("offset %d got %v/%v", tc.offset, got, err)
		}
	}
	if _, err := vm.Call(ctx, "mb_strtoupper", String("abc"), String("GBK")); !errors.Is(err, ErrorKind("ValueError")) {
		t.Fatal(err)
	}
	small := New(WithLimits(Limits{MaxMemory: 2048}))
	if _, err := small.Call(ctx, "mb_strtoupper", String(strings.Repeat("ΐ", 512))); !errors.Is(err, ErrLimit) {
		t.Fatalf("expansion must be charged: %v", err)
	}
	if v, err := small.Call(ctx, "mb_strtolower", String("OK")); err != nil || v != String("ok") {
		t.Fatal(v, err)
	}
}

func BenchmarkBuiltinEncoding(b *testing.B) {
	for _, tc := range []struct{ enc, in, upper string }{
		{"UTF-8", "aßZ中", "ASSZ中"},
		{"Windows-1252", "a\xdfZ\xc6", "ASSZ\xc6"},
		{"UTF-16LE", "a\x00\xdf\x00Z\x00\x2d\x4e", "A\x00S\x00S\x00Z\x00\x2d\x4e"},
		{"UTF-32BE", "\x00\x00\x00a\x00\x00\x00\xdf\x00\x00\x00Z\x00\x00\x4e\x2d", "\x00\x00\x00A\x00\x00\x00S\x00\x00\x00S\x00\x00\x00Z\x00\x00\x4e\x2d"},
	} {
		b.Run(tc.enc, func(b *testing.B) {
			vm := New()
			ctx := context.Background()
			input, enc, want := String(strings.Repeat(tc.in, 256)), String(tc.enc), String(strings.Repeat(tc.upper, 256))
			b.ReportAllocs()
			b.SetBytes(int64(input.Len()))
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				v, err := vm.Call(ctx, "mb_strtoupper", input, enc)
				if err != nil || v != want {
					b.Fatalf("wrong case conversion: %v", err)
				}
			}
		})
	}
}
