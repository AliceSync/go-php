package php_test

import (
	"errors"
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"

	php "github.com/AliceSync/go-php"
)

// Use a separate ordered model. Overwrites never move an existing key.
// Generate duplicates both within a table and between different tables.
func TestArrayReplaceOrder(t *testing.T) {
	const src = `function replace_three($a,$b,$c){return array_replace($a,$b,$c);}`
	p, err := php.Compile(src)
	must(t, err)
	raw, err := p.MarshalBinary()
	must(t, err)
	q, err := php.LoadProgram(raw)
	must(t, err)
	var hosts []*php.VM
	for _, program := range []*php.Program{p, q} {
		for _, fast := range []bool{false, true} {
			vm := php.New(php.WithOptimizations(fast))
			_, err = vm.Run(ctx, program)
			must(t, err)
			hosts = append(hosts, vm)
		}
	}

	rng := rand.New(rand.NewPCG(145, 212))
	widths := []int{0, 1, 2, 7, 8, 9, 16, 32}
	for n := range 2048 {
		first := make(map[php.Value]int)
		var want []php.Pair
		var tables [3]php.Value
		var snapshots [3][]php.Pair
		for layer := range tables {
			var entries []php.Pair
			for j := range widths[(n>>(3*layer))&7] {
				x := rng.IntN(20)
				k := php.Int(int64(x))
				switch n >> 9 {
				case 0:
					k = php.Int(int64(j))
				case 1:
					k = php.Int(int64(x - 9))
				case 2:
					k = php.String(fmt.Sprintf("k%d", x))
				case 3:
					if x%2 == 0 {
						k = php.String(fmt.Sprintf("%02d-key", x))
					}
				}
				entry := php.Pair{Key: k, Value: php.Int(int64(100*layer + j))}
				if i, ok := first[k]; ok {
					want[i] = entry
				} else {
					first[k] = len(want)
					want = append(want, entry)
				}
				entries = append(entries, entry)
			}
			tables[layer], err = php.Array(entries...)
			must(t, err)
			snapshots[layer] = tables[layer].Pairs()
		}
		for mode, vm := range hosts {
			got, e := vm.Call(ctx, "replace_three", tables[:]...)
			if e != nil || got.Kind() != php.KindArray || !slices.Equal(got.Pairs(), want) {
				t.Fatalf("case=%d mode=%d got=%v error=%v want=%v", n, mode, got.Pairs(), e, want)
			}
			for i, tab := range tables {
				if !slices.Equal(tab.Pairs(), snapshots[i]) {
					t.Fatalf("case=%d mode=%d mutated table %d", n, mode, i)
				}
			}
		}
	}
}

func TestArrayReplaceErrors(t *testing.T) {
	for _, tc := range []struct{ src, kind string }{
		{`array_replace()`, "ArgumentCountError"},
		{`array_replace([1],replacements:[2])`, "ArgumentCountError"},
		{`array_replace(0)`, "TypeError"},
		{`array_replace(array:null)`, "TypeError"},
		{`array_replace([],[],false)`, "TypeError"},
		{`array_replace(...[[],new stdClass])`, "TypeError"},
	} {
		p, e := php.Compile("return " + tc.src + ";")
		must(t, e)
		sameExecution(t, p, php.Limits{}, nil)
		vm := php.New()
		_, e = vm.Run(ctx, p)
		if !errors.Is(e, php.ErrorKind(tc.kind)) {
			t.Fatalf("%s: %v", tc.src, e)
		}
		got, e := vm.Eval(ctx, "try {"+tc.src+";}catch("+tc.kind+" $e){return true;} return false;")
		want(t, got, e, php.Bool(true))
	}
}

// Align each possible step checkpoint with a bulk overwrite. The long
// prefix spans multiple checks. Source, loaded and fallback code must
// report the same remaining budget on cancellation or an injected error.
func TestArrayReplacePrefixBudget(t *testing.T) {
	p, err := php.Compile(`$s=array_replace($first,$second);return $s[0]+$s[7];`)
	must(t, err)
	raw, err := p.MarshalBinary()
	must(t, err)
	q, err := php.LoadProgram(raw)
	must(t, err)
	for _, n := range []int{7, 8, 9, 255, 256, 257, 513} {
		values := make([]php.Value, n)
		for i := range values {
			values[i] = php.Int(int64(i))
		}
		inputs := map[string]php.Value{"first": php.List(values...), "second": php.List(values[:min(n, 512)]...)}
		if n < 8 {
			inputs["second"] = php.List(append(values, php.Int(7))...)
		}
		x := checkPlanBudget(t, p, inputs, n == 8 || n == 257)
		if x.diagnostic != "" || sameExecution(t, q, php.Limits{}, inputs) != x {
			t.Fatalf("n=%d: %+v", n, x)
		}
	}
	list := "[" + strings.Repeat("3,", 512) + "3]"
	src := `$a=` + list + `;$x=&$a[2];$s=array_replace($a,` + list + `);$s[2]=9;return $x;`
	p, err = php.Compile(src)
	must(t, err)
	raw, err = p.MarshalBinary()
	must(t, err)
	q, err = php.LoadProgram(raw)
	must(t, err)
	for _, when := range []int32{10, 11, 12, 13, 14} {
		checkPolls(t, q, when, 8192, 1)
	}
}

func TestArrayReplaceLimits(t *testing.T) {
	const src = `$a=[9=>2,'s'=>3];$x=&$a[9];$q=array_replace($a,['s'=>7],[9=>6]);return [$q,$x];`
	p, e := php.Compile(src)
	must(t, e)
	checkPlanBudget(t, p, nil, true)
	vm := php.New(php.WithLimits(php.Limits{MaxArray: 2}))
	v, e := vm.Eval(ctx, `return array_replace([1,2],[4,3],[6])===[6,3];`)
	want(t, v, e, php.Bool(true))
	for _, src := range []string{`return array_replace([1,2],[9=>3]);`, `return array_replace([],['a'=>2,'b'=>3],['c'=>4]);`} {
		_, e = vm.Eval(ctx, src)
		var d *php.LimitError
		if !errors.Is(e, php.LimitArray) || !errors.As(e, &d) || d.Limit != 2 || d.Used != 2 || d.Requested != 1 {
			t.Fatalf("%s: %v %+v", src, e, d)
		}
	}
	key := strings.Repeat("k", 4096)
	large, e := php.Compile(`return array_replace(['` + key + `'=>2],['` + key + `'=>5]);`)
	must(t, e)
	checkPlanBudget(t, large, nil, true)
}
