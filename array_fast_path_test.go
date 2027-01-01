package php_test

import (
	"fmt"
	"math"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"

	php "github.com/AliceSync/go-php"
)

// The optimized set tables cover at most 256 inputs and 1,024 total
// elements. Check the last fast and first fallback sizes and both signs.
func TestIntegerSetBoundaries(t *testing.T) {
	const code = `$a=$sets[0];$d=array_diff(...$sets);$i=array_intersect(...$sets);
 $u=array_unique($a);$v=array_unique($a,SORT_LOCALE_STRING);
 $d[]=7;$i[]=7;$u[]=7;$v[]=7;return [$d,$i,$u,$v,$a];`
	p, err := php.Compile(code)
	must(t, err)
	for _, n := range []int{0, 1, 2, 7, 8, 9, 31, 32, 64, 255, 256, 257, 511, 512, 513, 1023, 1024, 1025} {
		for _, k := range []int{1, 2, 3, 255, 256, 257} {
			if k > 3 && n > 9 {
				continue
			}
			t.Run(fmt.Sprintf("%dx%d", k, n), func(t *testing.T) {
				tables := make([]php.Value, k)
				for i := range tables {
					row := make([]php.Value, n)
					for j := range row {
						x := int64((j*19+13*i)%387) - 170
						switch j % 17 {
						case 0:
							x = math.MinInt64
						case 1:
							x = math.MaxInt64
						case 2:
							x = 255
						case 3:
							x = 256
						}
						row[j] = php.Int(x)
					}
					tables[i] = php.List(row...)
				}
				in := map[string]php.Value{"sets": php.List(tables...)}
				check := sameExecution(t, p, php.Limits{}, in)
				if check.diagnostic != "" {
					t.Fatal(check.diagnostic)
				}
				for _, limit := range []php.Limits{
					{MaxSteps: check.stats.Steps - 1}, {MaxSteps: check.stats.Steps / 2},
					{MaxMemory: check.stats.MemoryCharged - 1}, {MaxMemory: check.stats.MemoryCharged / 2},
				} {
					sameExecution(t, p, limit, in)
				}
			})
		}
	}
}

// A host validation cache proves that the outer array holds no reference
// cells. It can still contain a second owner of the child being written.
func cachedOwnerFunctions(depth int) string {
	return fmt.Sprintf(`function empty_outer($k) {
    $a=[$k=>7]; unset($a[$k]);
    return %s$a%s;
}
function empty_tail($holder,$drop,$op) {
    $b=$holder%s;
    if ($drop) unset($holder);
    switch($op) {
        case 1: sort($b); break;
        case 2: ksort($b); break;
        case 3: $b=array_replace($b); break;
        case 4: asort($b); break;
        case 5: array_multisort($b); break;
        case 6: $b=array_keys($b); break;
        case 7: $b=array_map(static fn($x)=>$x,$b); break;
    }
    $b[0]=3; $b[]=4;
    return array_key_last($b);
}`, strings.Repeat("[", depth), strings.Repeat("]", depth), strings.Repeat("[0]", depth))
}

func cachedOwnerCases(check func(key, drop, op, expected int)) {
	for _, key := range []int{0, 3, 7, 8, 90} {
		for drop := range 2 {
			for op := range 8 {
				expected := 1
				if drop != 0 && op != 3 && (key >= 8 || op == 1 || op == 4) {
					expected = key + 1
				}
				check(key, drop, op, expected)
			}
		}
	}
}

func TestArrayEmptyCachedOwners(t *testing.T) {
	for _, depth := range []int{1, 2, 8, 32} {
		p, err := php.Compile(cachedOwnerFunctions(depth))
		must(t, err)
		raw, err := p.MarshalBinary()
		must(t, err)
		q, err := php.LoadProgram(raw)
		must(t, err)
		for _, program := range []*php.Program{p, q} {
			for _, fast := range []bool{false, true} {
				vm := php.New(php.WithOptimizations(fast))
				_, err := vm.Run(ctx, program)
				must(t, err)
				cachedOwnerCases(func(key, drop, op, expected int) {
					outer, err := vm.Call(ctx, "empty_outer", php.Int(int64(key)))
					must(t, err)
					// Pass the same tree back twice, once with a cold shape
					// and again after publishing its validation proof.
					for i := range 2 {
						got, err := vm.Call(ctx, "empty_tail", outer, php.Int(int64(drop)), php.Int(int64(op)))
						if err != nil || got != php.Int(int64(expected)) {
							t.Fatalf("depth=%d key=%d drop=%d op=%d fast=%t call=%d: got %v %v want %d", depth, key, drop, op, fast, i, got, err, expected)
						}
					}
				})
			}
		}
	}
}

func TestArrayEmptyCachedBudget(t *testing.T) {
	vm := php.New()
	empty, err := vm.Eval(ctx, `$a=[90=>1];unset($a[90]);return $a;`)
	must(t, err)
	must(t, vm.SetValue("empty", empty))
	p, err := php.Compile(`$b=$outer[0][0];$b[0]=3;$b[]=4;return array_key_last($b);`)
	must(t, err)
	raw, err := p.MarshalBinary()
	must(t, err)
	q, err := php.LoadProgram(raw)
	must(t, err)
	input := map[string]php.Value{"outer": php.List(php.List(empty))}
	seen := checkPlanBudget(t, p, input, true)
	if seen.diagnostic != "" || sameExecution(t, q, php.Limits{}, input) != seen {
		t.Fatalf("unexpected owner result %+v", seen)
	}

	// An unrelated, validated tree contains no historical tables.
	// Increasing it must not consume the step or memory budgets.
	code, err := php.Compile(`$a=[90=>1];unset($a[90]);$b=$a;unset($a);$b[0]=2;$b[]=8;return array_key_last($b);`)
	must(t, err)
	rows := make([]php.Value, 32768)
	for i := range rows {
		rows[i] = php.List(php.Int(int64(i)))
	}
	var first observation
	for _, size := range []int{0, 1, 16, 256, 2048, len(rows)} {
		values := map[string]php.Value{"rows": php.List(rows[:size]...)}
		got := sameExecution(t, code, php.Limits{}, values)
		if size == 0 {
			first = got
		}
		if got.diagnostic != "" || got != first {
			t.Fatalf("unrelated host rows=%d got %+v want %+v", size, got, first)
		}
	}
}

// Separate shared empty arrays with and without storage history. A first
// insertion must not skip the budget checks that precede appendPair.
func TestArrayEmptyWrites(t *testing.T) {
	for i, start := range []string{
		`$a=[];`,
		`$a=[3];unset($a[0]);`,
		`$a=[90=>3];unset($a[90]);`,
		`$a=[3,'x'=>1];unset($a[0],$a['x']);`,
		`$a=array_intersect([1,2],[]);`,
		`$a=[];for($i=0;$i<17;$i++)$a[]=$i;for($i=0;$i<17;$i++)unset($a[$i]);`,
	} {
		for j, hold := range []string{"", "unset($a);", "$h=&$b;unset($a);", "$h=[$b];unset($a);"} {
			for k, write := range []string{"$b[0]=3;", "$b['0']=3;", "$b[]=3;", "$b[-1]=3;$b[0]=4;"} {
				t.Run(fmt.Sprintf("%d/%d/%d", i, j, k), func(t *testing.T) {
					src := start + "$b=$a;" + hold + write + "return $b;"
					p, e := php.Compile(src)
					must(t, e)
					raw, e := p.MarshalBinary()
					must(t, e)
					q, e := php.LoadProgram(raw)
					must(t, e)
					got := checkPlanBudget(t, p, nil, false)
					if got.diagnostic != "" {
						t.Fatal(got.diagnostic)
					}
					limits := []php.Limits{{}, {MaxArray: 1}, {MaxArray: 2}}
					for _, delta := range []int64{-129, -128, -127, -1, 0, 1} {
						if m := got.stats.MemoryCharged + delta; m > 0 {
							limits = append(limits, php.Limits{MaxMemory: m})
						}
					}
					for _, lim := range limits {
						if a, b := sameExecution(t, p, lim, nil), sameExecution(t, q, lim, nil); a != b {
							t.Fatalf("%s: %+v vs %+v, limits %+v", src, a, b, lim)
						}
					}
				})
			}
		}
	}
}

func TestArrayFastPathBudgets(t *testing.T) {
	const refs = `$a=[2,3,4,5,6,7,8,9,10,11,12,13,14,15,16,17];foreach($a as &$x){}unset($x);`
	for i, src := range []string{
		`$a=[90=>8];unset($a[90]);sort($a);$a[0]=2;$x=&$a[0];$b=array_merge([],$a);unset($x);$b[0]=9;return [$b,$a];`,
		`$a=[1,2];$x=&$a[0];$b=iterator_to_array($a,false);unset($x);$b[0]=9;return [$a,$b];`,
		`$a=[7=>75];$x=&$a[7];$b=array_diff($a,[6,2],[5,4]);unset($x);$b[7]=2;return [$a,$b,array_diff([5],[1,3],[5,new stdClass])];`,
		refs + `$x=&$a[7];$b=array_filter($a,static fn(int $v):bool=>$v%2===1);$b[7]=1;return [$x,$a,$b];`,
		refs + `$x=&$a[4];$b=array_map(static fn($v)=>$v*3,$a);return [$b,$x];`,
		refs + `$x=&$a[5];$b=array_filter($a,static function(&$v){$v++;return $v>4;});return [$x,$b];`,
		refs + `$y=&$a[0];$x=[&$y];unset($y);$b=array_replace($a,[2=>1,"k"=>4]);return [$b,$x];`,
		`$a=[90=>1];unset($a[90]);$b=$a;unset($a);$b[0]=7;$b[]=2;return $b;`,
		`$a=[90=>1];unset($a[90]);$b=$a;$h=[&$b];unset($a);$b[0]=7;$b[]=2;return $b;`,
		`$a=[3,3,-1,256,255,2,2,256];return [array_unique($a),array_diff($a,[3,255]),array_intersect($a,[2,3,3],[2,2,-1])];`,
		`$a=[['k'=>2],['k'=>5],['k'=>7],['k'=>9],['k'=>10],['k'=>3],['k'=>12]];$b=array_filter($a,static fn(array $v):bool=>$v['k']>4);$b[1]['k']=55;return [$a,$b];`,
		`function copy_one($v){$a=$v;$a[0]=19;return $a[0];}$v=[1,2,3,4,5,6,7,8,9];return [copy_one($v),copy_one($v),$v];`,
	} {
		t.Run(fmt.Sprint(i), func(t *testing.T) {
			p, err := php.Compile(src)
			must(t, err)
			raw, err := p.MarshalBinary()
			must(t, err)
			q, err := php.LoadProgram(raw)
			must(t, err)
			a := checkPlanBudget(t, p, nil, true)
			if a.diagnostic != "" || sameExecution(t, q, php.Limits{}, nil) != a {
				t.Fatalf("unexpected outcome: %+v", a)
			}
			for _, at := range []int32{2, 3, 5} {
				checkPolls(t, q, at, 1024, 1)
			}
		})
	}
}

// Check signed remainders and transitions between the int32 batch,
// the checked int64 transform and ordinary PHP arithmetic.
func TestSignedCallbackBoundaries(t *testing.T) {
	edge := []int64{math.MinInt64, math.MaxInt64, math.MinInt32 - 1, math.MinInt32, math.MaxInt32, math.MaxInt32 + 1, -9, -8, -1, 0, 1, 8}
	for _, expr := range []string{
		`array_map(static fn($x)=>$x*2147483647+1,$a)`,
		`array_map(static fn($x)=>$x*2147483648-1,$a)`,
		`array_map(static fn($x)=>$x%8,$a)`,
		`array_filter($a,static fn($x)=>$x%1)`,
		`array_filter($a,static fn($x)=>$x%2)`,
		`array_filter($a,static fn($x)=>$x%4294967296)`,
		`array_filter($a,static fn($x)=>($x*3-1)%8)`,
		`array_filter($a,static fn($x)=>$x%-2)`,
	} {
		p, err := php.Compile("$bound=&$a[7];$s=" + expr + ";$bound=15;return [$a,$s];")
		must(t, err)
		raw, err := p.MarshalBinary()
		must(t, err)
		q, err := php.LoadProgram(raw)
		must(t, err)
		for i, x := range edge {
			rows := make([]php.Value, 67)
			for j := range rows {
				rows[j] = php.Int(int64(j - 33))
			}
			rows[(i*5+3)%len(rows)] = php.Int(x)
			input := map[string]php.Value{"a": php.List(rows...)}
			ref := sameExecution(t, p, php.Limits{}, input)
			if ref.diagnostic != "" || sameExecution(t, q, php.Limits{}, input) != ref {
				t.Fatalf("callback %s input %d: %+v", expr, i, ref)
			}
			for _, lim := range []php.Limits{
				{MaxSteps: ref.stats.Steps - 1}, {MaxSteps: ref.stats.Steps / 2},
				{MaxMemory: ref.stats.MemoryCharged - 1}, {MaxMemory: ref.stats.MemoryCharged / 2},
			} {
				sameExecution(t, q, lim, input)
			}
		}
	}
}

// Each VM keeps its own reference cells. Shared Go input, program data
// and snapshots exported before ResetForReuse must remain readable.
func TestArrayReferenceVMIsolation(t *testing.T) {
	p, e := php.Compile(`$a=$input;$x=&$a[129];$b=array_replace($a,[0=>$token]);
 $b[129]=$token;$h=[&$x];unset($x);$c=$b;unset($c[1]);$c[129]++;
 $d=array_filter($c,static fn($n)=>$n>0);$d[129]++;
 return [$a[129],$b[129],$h[0],$c[129],$d[129],count($d),$h,$b];`)
	must(t, e)
	raw, e := p.MarshalBinary()
	must(t, e)
	q, e := php.LoadProgram(raw)
	must(t, e)
	items := make([]php.Value, 256)
	for i := range items {
		items[i] = php.Int(int64(1 + i))
	}
	input := php.List(items...)
	var wg sync.WaitGroup
	for worker := range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			program := p
			if worker&1 != 0 {
				program = q
			}
			vm := php.New(php.WithOptimizations(worker&2 == 0))
			var previous php.Value
			for i := range 40 {
				token := int64(1000 + worker*100 + i)
				if e := vm.ResetForReuse(); e != nil {
					t.Error(e)
					return
				}
				if e := vm.Set("input", input); e != nil {
					t.Error(e)
					return
				}
				if e := vm.Set("token", token); e != nil {
					t.Error(e)
					return
				}
				got, e := vm.Run(ctx, program)
				if e != nil || got.Len() != 8 {
					t.Errorf("VM %d run %d: %v %v", worker, i, got, e)
					return
				}
				for j, want := range []int64{token + 2, token + 2, token + 2, token + 2, token + 2, 255} {
					if v, ok := got.Lookup(php.Int(int64(j))); !ok || v != php.Int(want) {
						t.Errorf("VM %d run %d row %d: got %v want %d", worker, i, j, v, want)
						return
					}
				}
				if i > 0 {
					for j, k := range []int64{0, 129} {
						h, _ := previous.Lookup(php.Int(int64(6 + j)))
						if v, ok := h.Lookup(php.Int(k)); !ok || v != php.Int(token+1) {
							t.Errorf("VM %d stale snapshot at %d: %v", worker, i, v)
							return
						}
					}
				}
				previous = got
				if worker == 0 && i%10 == 0 {
					runtime.GC()
				}
			}
		}()
	}
	wg.Wait()
	for i, v := range items {
		if got, ok := input.Lookup(php.Int(int64(i))); !ok || got != v {
			t.Fatalf("shared input changed at %d", i)
		}
	}
}

// Warm the same VM with different lengths and element kinds. Hold every
// exported copy across later calls, including calls that do reuse storage.
func TestPrivateOffsetSnapshots(t *testing.T) {
	const src = `function retain($v,$new){$a=$v;$a[1]=$new;return $a;}
 function first($v,$new){$a=$v;$a[1]=$new;return $a[1];}
 function child($v){$a=$v;$a[0]=17;$a[2][0]=11;return $a[2];}
 function through(&$v){$a=$v;$a[1]=9;return $v;}`
	p, e := php.Compile(src)
	must(t, e)
	raw, e := p.MarshalBinary()
	must(t, e)
	q, e := php.LoadProgram(raw)
	must(t, e)
	for _, fast := range []bool{true, false} {
		for _, prog := range []*php.Program{p, q} {
			vm := php.New(php.WithOptimizations(fast))
			type saved struct {
				value  php.Value
				before []php.Pair
			}
			var history []saved
			for run := range 3 {
				must(t, vm.ResetForReuse())
				_, e = vm.Run(ctx, prog)
				must(t, e)
				for i, n := range []int{8, 9, 32, 31, 512, 3, 257, 4096, 4097, 64, 8} {
					row := make([]php.Value, n)
					for j := range row {
						row[j] = php.Int(int64(run*n + i - j))
					}
					val := php.String(fmt.Sprint(i))
					input := php.List(row...)
					for trial := range 3 {
						got, e := vm.Call(ctx, "first", input, val)
						want(t, got, e, val)
						if trial == 0 {
							got, e = vm.Call(ctx, "retain", input, val)
							must(t, e)
							kv, ok := got.Lookup(php.Int(1))
							if !ok || kv != val || got.Len() != n {
								t.Fatal(got)
							}
							history = append(history, saved{got, got.Pairs()})
						}
						val = php.Int(int64(i + trial + 7))
					}
					if v, _ := input.Lookup(php.Int(1)); v != row[1] {
						t.Fatal("mutated input")
					}
				}
				v, e := vm.Eval(ctx, `$v=[1,2,[3]];$x=child($v);$a=[1,2,3];$y=&$a[1];$b=through($a);return $v===[1,2,[3]]&&$x===[11]&&$y===9&&$b===[1,9,3];`)
				want(t, v, e, php.Bool(true))
			}
			for i, row := range history {
				if !slices.Equal(row.before, row.value.Pairs()) {
					t.Fatalf("copy %d changed", i)
				}
			}
		}
	}
}
