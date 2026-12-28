package php_test

import (
	_ "embed"
	"testing"

	php "github.com/AliceSync/go-php"
)

//go:embed testdata/mixed.php
var mixed string

type mixedCase struct {
	name string
	args [4]php.Value
	want [4]int64
}

func mixedInputs(t testing.TB) []mixedCase {
	t.Helper()
	var weights, entries, orders [4]php.Value
	for seed, w := range []int64{97, 549, 950, 1407} {
		weights[seed] = php.Int(w)
		numbers := make([]int, 128)
		for j := range numbers {
			numbers[j] = (j*47+seed*17+3)%101 - 50
		}
		rows := make([]map[string]any, 48)
		codes := []string{"tea", "red", "ink", "rice", "nut", "oil", "pen"}
		for j := range rows {
			net := (j*31+seed*13)%99 + 1
			spec := map[string]int{"base": net + 5}
			if (j+seed)%3 == 0 {
				spec["rebate"] = 4
			}
			rows[j] = map[string]any{"code": codes[(j*11+seed)%7], "id": j, "live": (j+seed)%5 != 0, "net": net, "qty": (j+seed*3)%8 + 1, "spec": spec}
		}
		var err error
		entries[seed], err = php.FromGo(numbers)
		if err != nil {
			t.Fatal(err)
		}
		orders[seed], err = php.FromGo(rows)
		if err != nil {
			t.Fatal(err)
		}
	}
	return []mixedCase{
		{"postage", weights, [4]int64{59, 944, 1746, 3117}},
		{"stockRange", entries, [4]int64{6377, 6332, 6385, 6341}},
		{"dayPrices", entries, [4]int64{352, 321, -13, 562}},
		{"cashTrace", entries, [4]int64{129472, 126505, 122831, 130469}},
		{"orderValue", orders, [4]int64{9462, 9006, 9108, 9938}},
		{"stockTags", orders, [4]int64{294, 295, 295, 295}},
		{"sortLabels", orders, [4]int64{394700, 441005, 810, 50615}},
		{"partialBasket", orders, [4]int64{2373, 2567, 2250, 2253}},
	}
}

func (tc *mixedCase) check(t testing.TB, vm *php.VM, n int) {
	t.Helper()
	for i := 0; i < n; i++ {
		j := i & 3
		v, err := vm.Call(ctx, tc.name, tc.args[j])
		if err != nil || v != php.Int(tc.want[j]) {
			t.Fatalf("%s seed=%d got %v %v, want %d", tc.name, j, v, err, tc.want[j])
		}
	}
}

func TestMixed(t *testing.T) {
	vm := php.New()
	if _, e := vm.Eval(ctx, mixed); e != nil {
		t.Fatal(e)
	}
	for _, tc := range mixedInputs(t) {
		tc.check(t, vm, 12)
	}
}
func BenchmarkMixed(b *testing.B) {
	p, e := php.Compile(mixed)
	if e != nil {
		b.Fatal(e)
	}
	for _, tc := range mixedInputs(b) {
		b.Run(tc.name, func(b *testing.B) {
			vm := php.New()
			if _, e := vm.Run(ctx, p); e != nil {
				b.Fatal(e)
			}
			tc.check(b, vm, 100)
			b.ReportAllocs()
			b.ResetTimer()
			tc.check(b, vm, b.N)
		})
	}
}
