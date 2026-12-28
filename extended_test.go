package php_test

import (
	_ "embed"
	php "github.com/AliceSync/go-php"
	"testing"
)

//go:embed testdata/extended.php
var extended string

type testInput struct {
	name string
	arg  php.Value
	want int64
}

func extendedInputs() []testInput {
	items := make([]php.Value, 1024)
	for i := range items {
		items[i] = php.Int(int64((i*619 + 17) % 1024))
	}
	a := php.List(items...)
	return []testInput{
		{"rangeSum", php.Int(8191), 33550194},
		{"transformSum", php.Int(4096), 2039268},
		{"totalItems", a, 524799}, {"orderedItems", a, 1534}, {"mapItems", a, 283},
		{"totalStream", php.Int(1024), 1575424}, {"bills", a, 2096128},
		{"branchSum", a, 173889}, {"labels", php.Int(100), 690}, {"price", php.Int(17), 53},
	}
}
func checkExtended(t testing.TB, vm *php.VM, tc testInput, n int) {
	t.Helper()
	want := php.Int(tc.want)
	for i := 0; i < n; i++ {
		v, err := vm.Call(ctx, tc.name, tc.arg)
		if err != nil || v != want {
			t.Fatalf("%s got %v %v, want %v", tc.name, v, err, want)
		}
	}
}
func TestExtended(t *testing.T) {
	vm := php.New()
	if _, err := vm.Eval(ctx, extended); err != nil {
		t.Fatal(err)
	}
	for _, tc := range extendedInputs() {
		checkExtended(t, vm, tc, 3)
	}
}
func BenchmarkExtended(b *testing.B) {
	p, err := php.Compile(extended)
	if err != nil {
		b.Fatal(err)
	}
	for _, tc := range extendedInputs() {
		b.Run(tc.name, func(b *testing.B) {
			vm := php.New()
			if _, err := vm.Run(ctx, p); err != nil {
				b.Fatal(err)
			}
			checkExtended(b, vm, tc, 100)
			b.ReportAllocs()
			b.ResetTimer()
			checkExtended(b, vm, tc, b.N)
		})
	}
}
