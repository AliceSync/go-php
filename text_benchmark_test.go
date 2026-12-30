package php_test

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"

	php "github.com/AliceSync/go-php"
)

type textInput struct {
	name, fn, s, encoding string
	start, length         int64
}

// Preserve valid input when the last repetition crosses a rune boundary.
func repeatText(s string, n int) string {
	raw := strings.Repeat(s, n/len(s)+1)[:n]
	if utf8.ValidString(s) && !utf8.ValidString(raw) {
		for !utf8.RuneStart(raw[len(raw)-1]) {
			raw = raw[:len(raw)-1]
		}
		raw = raw[:len(raw)-1] + strings.Repeat(" ", n-len(raw)+1)
	}
	return raw
}

func textInputs(fn string) (out []textInput) {
	switch fn {
	case "mb_strlen":
		for _, n := range []int{16, 1024, 65536} {
			for _, tc := range []struct{ name, s string }{
				{"ascii", "0123456789abcde "}, {"chinese", "价格表共九行"}, {"mixed", "中🙂Go-é / "}, {"invalid", "a\xe1\x80\x41\xff"},
			} {
				out = append(out, textInput{name: fmt.Sprintf("%s/%d", tc.name, n), fn: fn, s: repeatText(tc.s, n)})
			}
			for _, tc := range []struct{ name, encoding, units string }{
				{"utf16be", "UTF-16BE", "\x4e\x2d\xd8\x3d\xde\x00\x00\x41"},
				{"utf16le", "UTF-16LE", "\x2d\x4e\x3d\xd8\x00\xde\x41\x00"},
			} {
				out = append(out, textInput{name: fmt.Sprintf("%s/%d", tc.name, n), fn: fn, encoding: tc.encoding, s: strings.Repeat(tc.units, n/8)})
			}
		}
	case "strtolower":
		for _, n := range []int{24, 1024, 65536} {
			for _, tc := range []struct{ name, s string }{
				{"ascii", "foo13BAR/baz_12x"}, {"mixed", "费率A9_示例a"}, {"unchanged", "012345abcdef;,. "},
			} {
				out = append(out, textInput{name: fmt.Sprintf("%s/%d", tc.name, n), fn: fn, s: repeatText(tc.s, n)})
			}
		}
	case "mb_substr":
		for _, tc := range []struct{ name, s string }{{"ascii", "foo13BAR/baz_12x"}, {"mixed", "中🙂Go-é / "}} {
			s := repeatText(tc.s, 65536)
			for _, span := range []struct {
				name     string
				start, n int64
			}{{"prefix", 0, 8}, {"middle", 4096, 128}, {"end", -16, 8}, {"full", 0, 65536}} {
				out = append(out, textInput{name: tc.name + "/" + span.name, fn: fn, s: s, start: span.start, length: span.n})
			}
		}
	}
	return out
}

func (tc textInput) args() []php.Value {
	a := []php.Value{php.String(tc.s)}
	if tc.fn == "mb_substr" {
		a = append(a, php.Int(tc.start), php.Int(tc.length))
	}
	if tc.encoding != "" {
		a = append(a, php.String(tc.encoding))
	}
	return a
}

func BenchmarkMBLength(b *testing.B)    { benchmarkText(b, "mb_strlen") }
func BenchmarkStringCase(b *testing.B)  { benchmarkText(b, "strtolower") }
func BenchmarkMBSubstring(b *testing.B) { benchmarkText(b, "mb_substr") }

func benchmarkText(b *testing.B, fn string) {
	for _, tc := range textInputs(fn) {
		b.Run(tc.name, func(b *testing.B) {
			ctx := context.Background()
			vm := php.New()
			args := tc.args()
			expected, err := vm.Call(ctx, fn, args...)
			if err != nil || expected.IsNull() {
				b.Fatal(fn, err)
			}
			var got php.Value
			b.ReportAllocs()
			if fn != "mb_substr" {
				b.SetBytes(int64(len(tc.s)))
			}
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				got, err = vm.Call(ctx, fn, args...)
				if err != nil {
					b.Fatal(err)
				}
			}
			b.StopTimer()
			if got != expected {
				b.Fatal(fn)
			}
		})
	}
}
