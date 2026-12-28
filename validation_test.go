package php_test

import (
	_ "embed"
	"testing"

	php "github.com/AliceSync/go-php"
)

//go:embed testdata/validation.php
var validation string

func validationInputs(t testing.TB) []testInput {
	values, regions, packages := make([]php.Value, 96), make([]php.Value, 96), make([]php.Value, 96)
	for i := range values {
		n := int64((i*73 + 11) % 251)
		values[i] = php.Int(n)
		regions[i] = php.Int(n % 19)
		p, e := php.Array(
			php.Pair{Key: php.String("cm"), Value: php.Int(n % 23)},
			php.Pair{Key: php.String("mass"), Value: php.Int(int64(3 + i*17%41))},
			php.Pair{Key: php.String("id"), Value: php.Int(int64(i))},
			php.Pair{Key: php.String("paid"), Value: php.Bool(i%7 < 4)},
		)
		if e != nil {
			t.Fatal(e)
		}
		packages[i] = p
	}
	data, items := php.List(values...), php.List(packages...)
	return []testInput{{"tierCharge", php.Int(379), 1258}, {"adjustBins", data, 388}, {"regionCounts", php.List(regions...), 1964}, {"peakWindow", data, 954}, {"sortParcels", items, 635312}, {"dispatchCost", items, 1496}}
}
func TestValidation(t *testing.T) {
	vm := php.New()
	if _, e := vm.Eval(ctx, validation); e != nil {
		t.Fatal(e)
	}
	for _, tc := range validationInputs(t) {
		checkExtended(t, vm, tc, 3)
	}
}
func BenchmarkValidation(b *testing.B) {
	p, e := php.Compile(validation)
	if e != nil {
		b.Fatal(e)
	}
	for _, tc := range validationInputs(b) {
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
