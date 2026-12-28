//go:build phpref

package scripts_test

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"io"
	"math"
	randv2 "math/rand/v2"
	"strings"
	"testing"

	php "github.com/AliceSync/go-php"
	"github.com/AliceSync/go-php/internal/phpref"
)

func integerInputs() [][]any {
	divisors := []int64{1, 2, 7, 37, 211, math.MaxInt32, 1 << 31, math.MaxUint32, 1 << 32, 1<<32 + 1, math.MaxInt64, -1, -37, -1 << 32, math.MinInt64}
	edges := []int64{-1 << 32, -2, -1, 0, 1, 1 << 31, math.MaxUint32, 1 << 32, 1<<53 + 1, -1<<53 - 1}
	rng := randv2.New(randv2.NewPCG(11, 73))
	var inputs [][]any
	for n := 0; n < 512; n++ {
		keys := make([]any, 81)
		vals := make([]int64, len(keys))
		for j := range vals {
			keys[j] = j
			vals[j] = rng.Int64N(1 << 31)
			if j%9 == 0 || j >= 31 && j <= 33 {
				vals[j] = edges[rng.IntN(len(edges))]
			}
		}
		switch n % 4 {
		case 1:
			keys[24] = -17
		case 2:
			keys[31] = "007"
		case 3:
			keys[48], keys[53] = 95, 7
		}
		inputs = append(inputs, []any{keys, vals, divisors[n%len(divisors)]})
	}
	return inputs
}

// Exercise periodic key tests, signed remainders, and an indexed copy on
// write. Only the fixed function below enters the PHP source. The corpus
// travels over stdin as data, including integers too large for float64.
func TestNativeIntegers(t *testing.T) {
	const code = `
function integerRules(array $input): array {
    [$keys, $values, $m] = $input;
    $rows = [];
    foreach ($keys as $i => $key) $rows[$key] = $values[$i];
    $sum = 0;
    foreach ($rows as $key => $v) $sum += $key % 7 < 5 ? $v * 5 - 2 : $v * 3;

    $copy = $values;
    for ($i = 1; $i < 80; ++$i) $copy[$i] = ($copy[$i] * 3 + 5) % $m;
    return [[$sum], $copy, $values];
}
`
	const driver = `
foreach (json_decode(stream_get_contents(STDIN), true, 16, JSON_THROW_ON_ERROR) as $input) {
    echo json_encode(integerRules($input), JSON_THROW_ON_ERROR), "\n";
}
`
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	inputs := integerInputs()
	body, e := json.Marshal(inputs)
	check(e)
	results := phpref.Run(t, code+driver, nil, body)
	p, e := php.Compile(code + `return integerRules($input);`)
	check(e)
	var listing strings.Builder
	check(p.Disassemble(&listing))
	if !strings.Contains(listing.String(), "[foreach.select]") || !strings.Contains(listing.String(), "[range.update]") {
		t.Fatal(listing.String())
	}
	wire, e := p.MarshalBinary()
	check(e)
	plain, e := php.LoadProgram(wire)
	check(e)
	var secret [32]byte
	_, e = rand.Read(secret[:])
	check(e)
	box, e := p.Seal(secret[:], nil)
	check(e)
	sealed, e := php.OpenProgram(secret[:], box, nil)
	check(e)
	for idx, input := range inputs {
		var expected [][]int64
		check(results.Decode(&expected))
		if len(expected) != 3 || len(expected[0]) != 1 || len(expected[1]) != 81 || len(expected[2]) != 81 {
			t.Fatal(idx, "invalid PHP result")
		}
		val, e := php.FromGo(input)
		check(e)
		var reference php.Stats
		for path, program := range []*php.Program{p, p, plain, sealed} {
			vm := php.New(php.WithOptimizations(path != 0))
			check(vm.Set("input", val))
			got, err := vm.Run(context.Background(), program)
			check(err)
			stats, err := vm.LastStats()
			check(err)
			if path == 0 {
				reference = stats
			}
			if stats != reference || got.Kind() != php.KindArray || got.Len() != 3 {
				t.Fatal(idx, path, stats, reference)
			}
			for i, row := range expected {
				entry, ok := got.PairAt(i)
				if !ok || entry.Key != php.Int(int64(i)) || entry.Value.Kind() != php.KindArray || entry.Value.Len() != len(row) {
					t.Fatal(idx, path, i)
				}
				for j, v := range row {
					pair, ok := entry.Value.PairAt(j)
					if !ok || pair.Key != php.Int(int64(j)) || pair.Value != php.Int(v) {
						t.Fatalf("set %d path %d row %d item %d: got %v want %d", idx, path, i, j, pair, v)
					}
				}
			}
		}
	}
	if err := results.Decode(new(any)); err != io.EOF {
		t.Fatal("extra PHP output", err)
	}
	t.Logf("%d integer datasets x 4 execution paths", len(inputs))
}
