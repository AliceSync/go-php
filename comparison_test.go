package php_test

import (
	_ "embed"
	"testing"

	php "github.com/AliceSync/go-php"
)

//go:embed testdata/workloads.php
var workloads string

// See testdata/measure.php for the native CLI driver. Both sides load the
// same file once and check every result. The Go measurement includes VM.Call.
func BenchmarkLanguage(b *testing.B) {
	p, err := php.Compile(workloads)
	if err != nil {
		b.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		want int64
	}{{"sum10000", 49995000}, {"sort256", 636}, {"stream256", 384}} {
		b.Run(tc.name, func(b *testing.B) {
			vm := php.New()
			if _, err := vm.Run(ctx, p); err != nil {
				b.Fatal(err)
			}
			expected := php.Int(tc.want)
			for i := 0; i < 100; i++ {
				v, err := vm.Call(ctx, tc.name)
				if err != nil || v != expected {
					b.Fatal(v, err)
				}
			}
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				v, err := vm.Call(ctx, tc.name)
				if err != nil || v != expected {
					b.Fatal(v, err)
				}
			}
		})
	}
}
