//go:build transfer

// Explicitly enabled tests with four input sets and frozen reference results.
package transfer_test

import (
	"context"
	_ "embed"
	"testing"

	php "github.com/AliceSync/go-php"
)

//go:embed transfer.php
var source string

type workload struct {
	name string
	pos  int64
	want [4]int64
}

var cases = []workload{
	{"balances", 0, [4]int64{789051, 654290, 520000, 399005}},
	{"pickBins", 1, [4]int64{290106, 160829, 30704, 263039}},
	{"bookTotals", 0, [4]int64{5970502, 5120375, 4050613, 5860580}},
	{"adjustFees", 0, [4]int64{4935, 1908, 723, 0}},
	{"effectiveAccess", 1, [4]int64{830, 790, 830, 830}},
	{"replaceOutliers", 0, [4]int64{-492, 317, -44, -78}},
	{"checkOrder", 0, [4]int64{-4295, -2077, 11753, -1576}},
	{"firstPage", 1, [4]int64{184, 160, 184, 192}},
}

func checkedInputs(t testing.TB, vm *php.VM, c workload) [4]php.Value {
	t.Helper()
	var inputs [4]php.Value
	p, err := php.Compile(source)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err = vm.Run(ctx, p); err != nil {
		t.Fatal(err)
	}
	for i := range inputs {
		pair, err := vm.Call(ctx, "transferInputs", php.Int(int64(i)))
		if err != nil {
			t.Fatal(err)
		}
		var ok bool
		inputs[i], ok = pair.Lookup(php.Int(c.pos))
		if !ok {
			t.Fatal("missing input", i)
		}
	}
	return inputs
}

func (c workload) run(t testing.TB, vm *php.VM, inputs [4]php.Value, n int) {
	t.Helper()
	ctx := context.Background()
	for i := 0; i < n; i++ {
		j := i & 3
		got, err := vm.Call(ctx, c.name, inputs[j])
		if err != nil || got != php.Int(c.want[j]) {
			t.Fatalf("%s %d got %v, want %d, err %v", c.name, j, got, c.want[j], err)
		}
	}
}

func TestTransfer(t *testing.T) {
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			vm := php.New()
			c.run(t, vm, checkedInputs(t, vm, c), 100)
		})
	}
}

func BenchmarkTransfer(b *testing.B) {
	for _, c := range cases {
		b.Run(c.name, func(b *testing.B) {
			vm := php.New()
			inputs := checkedInputs(b, vm, c)
			c.run(b, vm, inputs, 100)
			b.ReportAllocs()
			b.ResetTimer()
			c.run(b, vm, inputs, b.N)
		})
	}
}
