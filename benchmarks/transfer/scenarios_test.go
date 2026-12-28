//go:build transfer

package transfer_test

import (
	"context"
	_ "embed"
	"testing"

	php "github.com/AliceSync/go-php"
)

//go:embed scenarios.php
var scenarios string

// Results checked with the PHP 8.5.4 CLI on each of four inputs.
var scenarioCases = []workload{
	{"billBatch", 0, [4]int64{8246, 9953, 10159, 7635}},
	{"coveredMinutes", 0, [4]int64{164, 166, 172, 152}},
	{"teamBacklog", 0, [4]int64{306, 464, 325, 425}},
	{"dispatchWindow", 0, [4]int64{208, 2069, 5635, 6089}},
	{"receiptBytes", 0, [4]int64{130, 130, 138, 137}},
}

func scenarioInputs(t testing.TB, vm *php.VM) [4]php.Value {
	t.Helper()
	ctx := context.Background()
	if _, err := vm.Eval(ctx, scenarios); err != nil {
		t.Fatal(err)
	}
	var data [4]php.Value
	for i := range data {
		var err error
		data[i], err = vm.Call(ctx, "scenarioRows", php.Int(int64(i)))
		if err != nil {
			t.Fatal(err)
		}
	}
	return data
}

func TestScenarios(t *testing.T) {
	for _, fast := range []bool{false, true} {
		vm := php.New(php.WithOptimizations(fast))
		data := scenarioInputs(t, vm)
		for _, c := range scenarioCases {
			c.run(t, vm, data, 32)
		}
	}
}

func BenchmarkScenarios(b *testing.B) {
	for _, c := range scenarioCases {
		b.Run(c.name, func(b *testing.B) {
			vm := php.New()
			data := scenarioInputs(b, vm)
			c.run(b, vm, data, 100)
			b.ReportAllocs()
			b.ResetTimer()
			c.run(b, vm, data, b.N)
		})
	}
}
