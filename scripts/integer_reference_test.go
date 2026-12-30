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

// Compare the final arm, key, return value and promoted sum as well as
// ordinary nonnegative periods. Send all generated operands as data.
func TestNativeEnumStream(t *testing.T) {
	const code = `
enum Adjustment:int { case Add = 7; case Subtract = -4; }
function adjustments($lo,$hi,$offset,$mod,$test) {
    for ($i=$lo; $i<$hi; ++$i) {
        yield ($i+$offset)%$mod !== $test ? Adjustment::Add : Adjustment::Subtract;
    }
    return $i;
}
function netAmount($lo,$hi,$offset,$mod,$test,$sum) {
    $g = adjustments($lo,$hi,$offset,$mod,$test);
    foreach ($g as $key=>$v) $sum += $v->value;
    return json_encode([$sum,is_int($sum),$key,$v->name,$g->getReturn()],JSON_THROW_ON_ERROR);
}
`
	const driver = `
foreach(json_decode(stream_get_contents(STDIN),true,512,JSON_THROW_ON_ERROR) as $args)
    echo netAmount(...$args),"\n";
`
	rng := randv2.New(randv2.NewPCG(43, 119))
	var inputs [1024][6]int64
	for i := range inputs {
		lo := rng.Int64N(101) - 25
		mod := []int64{1, 2, 3, 5, 17, 509, math.MaxInt64, -7}[i%8]
		test := []int64{0, 1, -1, mod - 1, rng.Int64N(17)}[i%5]
		sum := []int64{-327, 0, math.MaxInt64 - 11, math.MinInt64 + 8, 95, 150, 20}[i%7]
		inputs[i] = [6]int64{lo, lo + 1 + rng.Int64N(256), rng.Int64N(32) - 8, mod, test, sum}
	}
	input, err := json.Marshal(inputs)
	if err != nil {
		t.Fatal(err)
	}
	want := phpref.Run(t, code+driver, nil, input)
	p, err := php.Compile(code)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	vm := php.New()
	if _, err = vm.Run(ctx, p); err != nil {
		t.Fatal(err)
	}
	for i, row := range inputs {
		var raw json.RawMessage
		if err = want.Decode(&raw); err != nil {
			t.Fatal(i, err)
		}
		var args [6]php.Value
		for j, x := range row {
			args[j] = php.Int(x)
		}
		got, err := vm.Call(ctx, "netAmount", args[:]...)
		if err != nil || got != php.String(string(raw)) {
			t.Fatalf("case %d %v: got %v (%v), want %s", i, row, got, err, raw)
		}
	}
	if err = want.Decode(new(any)); err != io.EOF {
		t.Fatal("unexpected extra result", err)
	}
	t.Logf("%d enum streams matched PHP", len(inputs))
}

// Mix coefficients at the proof boundaries with non-integers, overflow
// and cancellation. Include the last key and value even on TypeError.
func linearInputs(rng *randv2.Rand) [][4]any {
	factors := []int64{0, 1, -1, 19, -19, 1 << 25, -1 << 25, 1<<25 + 1, -1<<25 - 1, 1 << 31, -1 << 31, 1 << 39, -1 << 50, math.MaxInt64, math.MinInt64}
	starts := []int64{0, 5, -3, 1<<62 - 1, 1 << 62, -1<<62 + 1, -1 << 62, math.MinInt64 + 1000, math.MaxInt64 - 1000, math.MinInt64, math.MaxInt64}
	other := []any{int64(1 << 31), int64(-1<<31 - 1), int64(math.MinInt64), int64(math.MaxInt64), int64(1 << 32), int64(1 << 58), 0, 9, "3", "bad", 0.75, false}
	lengths := []int{1, 4, 5, 8, 13, 31, 32, 33, 34, 47, 53, 63, 64, 65, 66, 95, 96, 97, 129, 257}
	inputs := make([][4]any, 1024)
	for i := range inputs {
		values := make([]any, lengths[rng.IntN(len(lengths))])
		scale, bias := factors[rng.IntN(len(factors))], factors[rng.IntN(len(factors))]
		start := starts[rng.IntN(len(starts))]
		if i%3 == 0 {
			scale, bias = int64(rng.IntN(1<<26+1)-(1<<25)), -19
		}
		for j := range values {
			x := int64(int32(rng.Uint32()))
			switch i % 7 {
			case 0:
				x = math.MinInt32
			case 1:
				x = math.MaxInt32
			case 2:
				x = int64(j%2*2 - 1)
			case 3:
				x = int64(j*5 - 2)
			}
			values[j] = x
		}
		if i%2 == 0 {
			values[rng.IntN(len(values))] = other[rng.IntN(len(other))]
		}
		inputs[i] = [4]any{values, scale, bias, start}
	}
	return inputs
}

func TestNativeLinearSums(t *testing.T) {
	const program = `<?php declare(strict_types=1);
class Line {
    function __construct(private int $k) {}
    function apply(int $v): int { return $v*$this->k-19; }
}
function invoice(array $values, int $k, int $b, int $start) {
    $s=$start; $bad=false;
    try { foreach ($values as $key=>$v) $s+=$v*$k+$b; }
    catch (TypeError $e) { $bad=true; }
    $totals=[$s,is_int($s),$bad,$key,$v];

    $o=new Line($k); $s=$start; $bad=false;
    try { foreach ($values as $key=>$v) $s+=$o->apply($v); }
    catch (TypeError $e) { $bad=true; }
    return json_encode([$totals,$s,is_int($s),$bad,$key,$v],JSON_THROW_ON_ERROR|JSON_PRESERVE_ZERO_FRACTION);
}`
	const driver = `require 'program.php';
foreach (json_decode(stream_get_contents(STDIN),true,10,JSON_THROW_ON_ERROR) as $args) {
    echo invoice(...$args),"\n";
}`
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	ctx := context.Background()
	p, err := php.Compile(program)
	check(err)
	data, err := p.MarshalBinary()
	check(err)
	image, err := php.LoadProgram(data)
	check(err)
	var vms [4]*php.VM
	for i, prog := range []*php.Program{p, p, image, image} {
		vm := php.New(php.WithOptimizations(i%2 != 0))
		_, err = vm.Run(ctx, prog)
		check(err)
		vms[i] = vm
	}
	rng := randv2.New(randv2.NewPCG(19, 192))
	count := 0
	// Bound the PHP process working set. Only data goes through stdin.
	for range 16 {
		inputs := linearInputs(rng)
		body, err := json.Marshal(inputs)
		check(err)
		results := phpref.Run(t, driver, []byte(program), body)
		for _, row := range inputs {
			var want json.RawMessage
			check(results.Decode(&want))
			var args [4]php.Value
			for j, value := range row {
				args[j], err = php.FromGo(value)
				check(err)
			}
			var baseline php.Stats
			for i, vm := range vms {
				got, err := vm.Call(ctx, "invoice", args[:]...)
				if err != nil || got != php.String(string(want)) {
					t.Fatalf("case %d path %d: got %v (%v), want %s, input %v", count, i, got, err, want, row)
				}
				stats, err := vm.LastStats()
				check(err)
				if i == 0 {
					baseline = stats
				}
				if stats != baseline {
					t.Fatalf("case %d path %d: %+v, want %+v", count, i, stats, baseline)
				}
			}
			count++
		}
		if results.Decode(new(any)) != io.EOF {
			t.Fatal("unexpected extra result")
		}
	}
	t.Logf("%d linear sums x 2 formulas x 4 execution paths", count)
}
