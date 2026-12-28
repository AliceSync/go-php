package php_test

import (
	_ "embed"
	"testing"

	php "github.com/AliceSync/go-php"
)

//go:embed testdata/representative.php
var representative string

func businessInputs(t testing.TB) []testInput {
	group := []string{"north", "west", "south", "east"}
	rows := make([]php.Value, 64)
	for i := range rows {
		v, e := php.Array(
			php.Pair{Key: php.String("group"), Value: php.String(group[i%4])},
			php.Pair{Key: php.String("price"), Value: php.Int(int64((i*53 + 7) % 119))},
			php.Pair{Key: php.String("qty"), Value: php.Int(int64(i%5 + 1))},
			php.Pair{Key: php.String("active"), Value: php.Bool(i%7 != 3)},
		)
		if e != nil {
			t.Fatal(e)
		}
		rows[i] = v
	}
	input := php.List(rows...)
	return []testInput{
		{"groupedTotals", input, -405}, {"applyPolicy", input, 1462},
		{"rankedRows", input, 196}, {"textReport", input, 781},
	}
}

func TestRepresentative(t *testing.T) {
	vm := php.New()
	if _, e := vm.Eval(ctx, representative); e != nil {
		t.Fatal(e)
	}
	for _, tc := range businessInputs(t) {
		checkExtended(t, vm, tc, 3)
	}
}

func BenchmarkRepresentative(b *testing.B) {
	p, e := php.Compile(representative)
	if e != nil {
		b.Fatal(e)
	}
	for _, tc := range businessInputs(b) {
		b.Run(tc.name, func(b *testing.B) {
			vm := php.New()
			if _, e := vm.Run(ctx, p); e != nil {
				b.Fatal(e)
			}
			checkExtended(b, vm, tc, 100)
			b.ReportAllocs()
			b.ResetTimer()
			checkExtended(b, vm, tc, b.N)
		})
	}
}
