package php_test

import (
	"context"
	"math"
	"math/big"
	"strings"
	"testing"

	php "github.com/AliceSync/go-php"
)

func TestDecimalBoundaries(t *testing.T) {
	ctx := context.Background()
	vm := php.New()
	// The smallest normal and the largest subnormal meet at
	// (2^53-1) * 2^-1075. Distinguish an exact tie from a nonzero
	// suffix hundreds of digits after the last stored digit.
	midpoint := new(big.Int).Exp(big.NewInt(5), big.NewInt(1075), nil)
	midpoint.Mul(midpoint, big.NewInt((1<<53)-1))
	midpoint.Mul(midpoint, new(big.Int).Exp(big.NewInt(10), big.NewInt(512), nil))
	below := new(big.Int).Sub(midpoint, big.NewInt(1))
	normal := math.Float64frombits(1 << 52)
	const half = "100000000000000011102230246251565404236316680908203125"
	for i, tc := range []struct {
		s    string
		want float64
	}{
		{below.String() + "e-1587", math.Nextafter(normal, 0)},
		{midpoint.String() + "e-1587", normal},
		{half + strings.Repeat("0", 1000) + "e-1053", 1},
		{half + strings.Repeat("0", 1000) + "1e-1054", math.Nextafter(1, 2)},
		{"0." + strings.Repeat("0", 19999) + "7e+20000", 0.7},
		{"4" + strings.Repeat("0", 19999) + "e-0000020000", 4},
		{"-0." + strings.Repeat("0", 20500) + "7e+20501", math.Copysign(0, -1)},
		{"-0." + strings.Repeat("0", 20500) + "0e+20501", math.Copysign(0, -1)},
		{strings.Repeat("7", 65536) + "e-65536", math.Inf(1)},
	} {
		v, err := vm.Call(ctx, "json_decode", php.String(tc.s))
		if err != nil || v != php.Float(tc.want) {
			t.Fatalf("decode %d: %v, %v; want %g", i, v, err, tc.want)
		}
		if v = php.String(tc.s); math.Float64bits(v.Float()) != math.Float64bits(tc.want) {
			t.Fatalf("conversion %d: %g", i, v.Float())
		}
		v, err = php.New().Eval(ctx, "return "+tc.s+";")
		if err != nil || v != php.Float(tc.want) {
			t.Fatalf("literal %d: %v, %v; want %g", i, v, err, tc.want)
		}
	}
}

func TestDecimalIntegerEndpoint(t *testing.T) {
	// An exact negative endpoint remains an int. PHP 8.5 promotes
	// it to double if whitespace follows the last digit.
	const source = `
    $a = " -9223372036854775808";
    $b = "-09223372036854775808\t";
    $c = "-9223372036854775807 ";
    if (!is_int($a+0) || !is_float($b+0) || !is_int($c+0)) return false;
    return json_encode([$a,$b,$c,"00123","123a"],JSON_NUMERIC_CHECK);
`
	for _, opt := range []bool{true, false} {
		v, err := php.New(php.WithOptimizations(opt)).Eval(context.Background(), source)
		if err != nil || v != php.String(`[-9223372036854775808,-9.223372036854776e+18,-9223372036854775807,123,"123a"]`) {
			t.Fatalf("%t: %v %v", opt, v, err)
		}
	}
}
