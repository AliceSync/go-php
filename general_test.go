package php_test

import (
	_ "embed"
	php "github.com/AliceSync/go-php"
	"testing"
)

//go:embed testdata/general.php
var general string

func generalInputs(t testing.TB) []testInput {
	items := make([]php.Value, 128)
	rows := make([]php.Value, len(items))
	for i := range items {
		items[i] = php.Int(int64((i*619 + 17) % 1024))
		row, err := php.Array(
			php.Pair{Key: php.String("active"), Value: php.Bool(i%4 != 0)},
			php.Pair{Key: php.String("unit"), Value: php.Int(int64(i * 13 % 379))},
			php.Pair{Key: php.String("qty"), Value: php.Int(int64(i%7 + 1))},
		)
		if err != nil {
			t.Fatal(err)
		}
		rows[i] = row
	}
	a := php.List(items...)
	return []testInput{{"fibonacci", php.Int(16), 987}, {"invoice", php.List(rows...), 67907}, {"smoothing", a, 55801},
		{"lookupScore", a, 523}, {"groupSort", a, 1017}, {"bitScore", a, 48768}}
}

func TestGeneral(t *testing.T) {
	vm := php.New()
	if _, e := vm.Eval(ctx, general); e != nil {
		t.Fatal(e)
	}
	for _, tc := range generalInputs(t) {
		checkExtended(t, vm, tc, 3)
	}
}
func BenchmarkGeneral(b *testing.B) {
	p, e := php.Compile(general)
	if e != nil {
		b.Fatal(e)
	}
	for _, tc := range generalInputs(b) {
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
