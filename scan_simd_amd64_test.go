//go:build goexperiment.simd && amd64 && !purego

package php

import (
	"simd/archsimd"
	"strings"
	"testing"
)

// Comparing only final strings would miss a vector backend that always
// reports zero work. Also run with GODEBUG=cpu.avx2=off.
func TestAVX2Dispatch(t *testing.T) {
	active := archsimd.X86.AVX2()
	t.Logf("AVX2=%t", active)
	check := func(name string, got, want int) {
		t.Helper()
		if !active {
			want = 0
		}
		if got != want {
			t.Errorf("%s processed %d, want %d", name, got, want)
		}
	}
	text := strings.Repeat("汉a📦", 512)
	wantBytes, wantChars := len(text), 1536
	if !active {
		wantBytes, wantChars = countUTF8Vectors(text, jsonSpecial)
	}
	n, count := countUTF8Blocks(text, jsonSpecial)
	if n != wantBytes || count != wantChars {
		t.Fatalf("JSON processed %d bytes / %d characters", n, count)
	}
	if !active {
		wantBytes, wantChars = countMBVectors(text)
	}
	n, count = countMBBlocks(text)
	if n != wantBytes || count != wantChars {
		t.Fatalf("mbstring processed %d bytes / %d characters", n, count)
	}
	for i, units := range []string{"\xd8\x3d\xdc\xe6", "\x3d\xd8\xe6\xdc"} {
		n, count = utf16PairBlocks(strings.Repeat(units, 1024), i == 1)
		check("UTF-16 prefix", n, 4094)
		check("UTF-16 pairs", count, 1024)
	}
	ascii := strings.Repeat("B", 4096)
	wantJSON, wantCase := len(ascii), len(ascii)
	if !active {
		wantJSON = prefixVectors(ascii, 0, true)
		wantCase = prefixVectors(ascii, 'a', false)
	}
	if plainJSONBlocks(ascii, true) != wantJSON || casePrefixBlocks(ascii, 'a') != wantCase {
		t.Fatal("incorrect prefix scanner dispatch")
	}
	buf := []byte(ascii)
	check("case conversion", caseAVX2(buf, 'A'), len(ascii))
	if active {
		ascii = strings.Repeat("b", len(buf))
	}
	if string(buf) != ascii {
		t.Error("unexpected case conversion")
	}
}
