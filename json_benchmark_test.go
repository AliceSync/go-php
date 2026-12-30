package php_test

import (
	"context"
	"strings"
	"testing"

	php "github.com/AliceSync/go-php"
)

// All workloads are compact JSON. Checking the canonical round trip before
// and after timing guards keys, list positions, scalar kinds and escaping.
func jsonFlags(name string) int64 {
	if name == "escapedunicode" || name == "nested" {
		return 0
	}
	return 256 | 64 // unescaped Unicode and slashes
}

func jsonWorkloads() []struct{ name, s string } {
	line := `{"sku":"TEA-37","label":"热茶😀","price":128,"stock":true,"note":null}`
	nested := `{"id":"9007199254740993","lines":[["SKU",4,9.75],["BOX",2,0.125]],"ok":true,"path":"a\/b","notes":"\u4ef7\u683c\ud83d\ude00"}`
	return []struct{ name, s string }{
		{"escapedunicode", `"` + strings.Repeat(`\u4ef7\u683c\ud83d\ude00`, 2048) + `"`},
		{"nested", "[" + strings.Repeat(nested+",", 31) + nested + "]"},
		{"small", line},
		{"records", "[" + strings.Repeat(line+",", 127) + line + "]"},
		{"integers", "[" + strings.Repeat("23,", 1023) + "23]"},
		{"scalars", "[" + strings.Repeat("null,false,true,-450,0,19,3738,9223372036854775807,", 127) + "-9223372036854775808]"},
		{"ascii", `"` + strings.Repeat("abcdefghijklmnopqrstuvwxyz012345", 2048) + `"`},
		{"chinese", `"` + strings.Repeat("仓储价格", 5461) + `"`},
		{"escaped", `"` + strings.Repeat(`\n\\\"`, 1024) + `"`},
		{"mixed", `"` + strings.Repeat("编号 ABC-123 快递🚛 1.0 ", 2048) + `"`},
		{"messages", `"` + strings.Repeat(strings.Repeat("abcd", 66)+`\n`, 256) + `"`},
		{"unicodebreaks", `"` + strings.Repeat(strings.Repeat("仓储", 34)+`\n`, 256) + `"`},
		// The multibyte prefix ends just before an escape. It must not
		// count as a long span of mixed characters after that prefix.
		{"paragraphs", `"` + strings.Repeat(strings.Repeat("仓储", 682)+`\n`, 16) + `"`},
		{"separators", `"` + strings.Repeat(`123456789.123456789.123456789.123456789.\n`, 1024) + `"`},
	}
}

var jsonActions = []string{"encode", "decode", "object", "validate"}

func BenchmarkJSON(b *testing.B) {
	for _, tc := range jsonWorkloads() {
		for _, fn := range jsonActions {
			b.Run(tc.name+"/"+fn, func(b *testing.B) {
				ctx := context.Background()
				vm := php.New()
				raw := php.String(tc.s)
				flags := php.Int(jsonFlags(tc.name))
				assoc := php.Bool(fn != "object")
				val, err := vm.Call(ctx, "json_decode", raw, assoc)
				if err != nil || val.IsNull() {
					b.Fatal(val, err)
				}
				encoded, e := vm.Call(ctx, "json_encode", val, flags)
				if e != nil || encoded != raw {
					b.Fatalf("round trip: %.120s %v", encoded.String(), e)
				}
				b.ReportAllocs()
				b.SetBytes(int64(len(tc.s)))
				b.ResetTimer()
				var v php.Value
				for i := 0; i < b.N; i++ {
					switch fn {
					case "encode":
						v, err = vm.Call(ctx, "json_encode", val, flags)
					case "decode", "object":
						v, err = vm.Call(ctx, "json_decode", raw, assoc)
					case "validate":
						v, err = vm.Call(ctx, "json_validate", raw)
					}
					if err != nil || v.IsNull() || v == php.Bool(false) {
						b.Fatal(v, err)
					}
				}
				b.StopTimer()
				switch fn {
				case "decode", "object":
					v, err = vm.Call(ctx, "json_encode", v, flags)
				case "validate":
					if v != php.Bool(true) {
						b.Fatal(v)
					}
					return
				}
				if err != nil || v != raw {
					b.Fatalf("result %.120s %v", v.String(), err)
				}
			})
		}
	}
}
