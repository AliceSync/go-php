package php_test

import (
	"fmt"
	"math"
	"math/rand"
	"slices"
	"strings"
	"testing"

	php "github.com/AliceSync/go-php"
)

func TestOptimizedEdgePaths(t *testing.T) {
	xs := make([]php.Value, 138)
	for i := range xs {
		xs[i] = php.Int(int64(i*127%213 - 99))
	}
	input := map[string]php.Value{"items": php.List(xs...)}
	for i, src := range []string{
		`$s=3;foreach($items as $key=>$v){if($v<28)$s+=$v;elseif($v%7!=1)$s-=$v;else ++$s;}return [$s,$key,$v];`,
		`$s=1;foreach($items as $key=>$v){if($v%2){--$s;}else{$s+=4;}}return [$s,$key,$v];`,
		`$s=9223372036854775790;foreach($items as $v){if($v>=0)$s+=$v;else $s-=$v;}return $s;`,
		`$items[66]="12";$s=17;foreach($items as $v){if($v%2==0){$s+=$v;}elseif($v>0){$s-=2;}}return $s;`,
		`$items[80]=1.7;$s=77;foreach($items as $v){if($v!==23)$s+=$v;else $s-=3;}return $s;`,
		`$s=3;$v=&$s;foreach($items as $v){if($v<12)$s+=$v;}return $s;`,
		`$s=3;$key=&$s;foreach($items as $key=>$v){if($v<12)$s+=$v;}return $s;`,
		`$s=2;$s=&$items[93];foreach($items as $v)if($v<=5)$s+=$v;return [$s,$items];`,
		`$s=15;for($i=-180;$i<55;++$i)$s+=$i*7-48;return $s;`,
		`$n=100;$s=1;$m=-123;for($i=-105;$i<=$n;++$i)$s+=$i*$m+6;return $s;`,
		`$s=1;$m=233;for($i=0;$i<=691;++$i)$s+=($i*33+8)%$m;return $s;`,
		`$s=1;$m=233;for($i=-27;$i<=691;++$i)$s+=($i*33+8)%$m;return $s;`,
		`$s=1;$m=233;for($i=0;$i<=691;++$i)$s+=($i*33+8)%1;return $s;`,
		`$s=9223372036854775700;$m=233;for($i=0;$i<=89;++$i)$s+=($i*33+8)%$m;return $s;`,
		`$s="seed";for($i=-20;$i<=119;++$i)$s.=$i;return $s;`,
		`$s="seed";for($i=-10;$i<119;++$i)$s.="a\0".$i;return $s;`,
		`$s="seed";for($i=-10;$i<119;++$i)$s.=$i."ß";return $s;`,
		`$s="seed";for($i=-10;$i<119;++$i)$s.="[".$i."]";return $s;`,
		`function rate(int $x):int{return $x*5+1;}$a=[];foreach($items as $v)$a[]=rate($v);return $a;`,
		`function rate(int $x):int{return ($x*22+15)%13;}$s=0;foreach($items as $v)$s+=rate($v);return $s;`,
		`class T{function __construct(public $m){} function cost(int $x):int{return $x*$this->m+2;}}
 $o=new T(3);$s=&$o->m;foreach($items as $x)$s+=$o->cost($x);return $s;`,
		`class T{function __get($n){echo ".";return 4;}function cost(int $x):int{return $x*$this->m+2;}}
 $o=new T();$s=0;foreach($items as $x)$s+=$o->cost($x);return $s;`,
		`class T{private $m=13;function cost(int $x):int{return $x*$this->m-7;}}
 class C extends T{private $m=100;} $o=new C();$s=0;foreach($items as $x)$s+=$o->cost($x);return $s;`,
		`class T{protected $m=5;function cost(int $x):int{return $x*$this->m+2;}}
 class C extends T{protected $m=17;}$o=new C();$a=[];foreach($items as $x)$a[]=$o->cost($x);return $a;`,
		`function cost(int $x):int{return $x*3;} $items[59]=9223372036854775807;$s=0;foreach($items as $v)$s+=cost($v);return $s;`,
		`function cost(int $x):int{return $x*3;} $items[59]="bad";$s=0;foreach($items as $v)$s+=cost($v);return $s;`,
		`function cost(int &$x):int{$x++;return $x*3;} $s=0;foreach($items as $v)$s+=cost($v);return [$s,$v];`,
		`function cost(int $x):int{return $x*3;} $s=0;foreach($items as $v)$s+=cost(x:$v);return $s;`,
		`function cost(int $x):int{return $x*3;} $s=0;foreach($items as $v)$s+=cost(bad:$v);return $s;`,
	} {
		t.Run(fmt.Sprint(i), func(t *testing.T) {
			p, e := php.Compile(src)
			must(t, e)
			raw, e := p.MarshalBinary()
			must(t, e)
			p, e = php.LoadProgram(raw)
			must(t, e)
			ref := sameExecution(t, p, php.Limits{}, input)
			for _, k := range []int64{67, 253, 512, 810, 979, ref.stats.Steps - 2, ref.stats.Steps} {
				sameExecution(t, p, php.Limits{MaxSteps: k}, input)
			}
			for _, k := range []int64{2100, 4406, 16422, ref.stats.MemoryCharged - 1} {
				sameExecution(t, p, php.Limits{MaxMemory: k}, input)
			}
		})
	}
}

func TestDenseSortBoundaries(t *testing.T) {
	rng := rand.New(rand.NewSource(4912))
	for _, name := range []string{"sort", "rsort"} {
		p, e := php.Compile(`$a=$items;` + name + `($a);return $a;`)
		must(t, e)
		for j := 0; j < 72; j++ {
			n := rng.Intn(255) + 32
			vs := make([]php.Value, n)
			base := []int64{-60, math.MinInt64, math.MaxInt64 - int64(n), 0}[j%4]
			for i := range vs {
				vs[i] = php.Int(base + int64(rng.Intn(n)))
			}
			if j%5 == 0 {
				vs[3] = php.Int(math.MinInt64)
				vs[4] = php.Int(math.MaxInt64)
			}
			if j%7 == 0 {
				vs[9] = php.String("002")
			}
			sameExecution(t, p, php.Limits{}, map[string]php.Value{"items": php.List(vs...)})
		}
	}
}

func TestBoundedPlanDisassembly(t *testing.T) {
	p, e := php.Compile(workloads + strings.TrimPrefix(extended, "<?php\ndeclare(strict_types=1);"))
	must(t, e)
	var s strings.Builder
	must(t, p.Disassemble(&s))
	for _, name := range []string{"range.reduce", "range.concat", "range.append", "foreach.branch", "foreach.int-call", "foreach.append", "yield.enum", "yield.int", "foreach.enum.reduce", "int.return"} {
		if !strings.Contains(s.String(), "["+name+"]") {
			t.Errorf("missing %s", name)
		}
	}
}
func TestRecursiveCacheBudgets(t *testing.T) {
	for i, src := range []string{
		`function compute(int $n):int{if($n<=1)return $n;return compute($n-1)+compute($n-2);}return compute(13);`,
		`function compute(int $n):int{if($n<=1)return $n;return compute($n-2)+compute($n-1);}return compute(11);`,
		`function twice($x){if($x<=1)return 3;return twice($x-1)+twice($x-1);} return twice(8)+twice(6);`,
		`function recur($n){if($n<=1)return $n;echo ".";return recur($n-1)+recur($n-2);}return recur(6);`,
		`function recur($n){static $k=0;if($n<=1)return ++$k;return recur($n-1)+recur($n-2);}return recur(8);`,
		`function recur($n){if($n<=1)return $n;return recur($n-1)+recur($n-2);}return recur(9.75);`,
	} {
		t.Run(fmt.Sprint(i), func(t *testing.T) {
			p, e := php.Compile(src)
			must(t, e)
			ref := sameExecution(t, p, php.Limits{}, nil)
			for k := 1; k <= 14; k++ {
				sameExecution(t, p, php.Limits{MaxDepth: k}, nil)
			}
			for k := int64(1); k < ref.stats.Steps; k += 211 {
				sameExecution(t, p, php.Limits{MaxSteps: k}, nil)
			}
			for k := int64(1); k < ref.stats.MemoryCharged; k += 811 {
				sameExecution(t, p, php.Limits{MaxMemory: k}, nil)
			}
			sameExecution(t, p, php.Limits{MaxMemory: ref.stats.MemoryCharged - 1}, nil)
			sameExecution(t, p, php.Limits{MaxSteps: ref.stats.Steps - 1}, nil)
		})
	}
}
func TestImmutableInputOwnership(t *testing.T) {
	outer := php.List(php.List(php.Int(1), php.Int(2), php.Int(3)))
	vm := php.New(php.WithLimits(php.Limits{MaxArray: 2}))
	if e := vm.Set("x", outer); e == nil {
		t.Fatal("nested array size")
	}
	deep := php.List()
	for i := 0; i < 257; i++ {
		deep = php.List(deep)
	}
	if e := php.New().Set("x", deep); e == nil {
		t.Fatal("nested depth")
	}
	foreign, e := php.New().Eval(ctx, `return new stdClass();`)
	must(t, e)
	mixed := php.List(outer, php.List(php.List(foreign)))
	if e := php.New().Set("x", mixed); e == nil {
		t.Fatal("foreign handle")
	}
	owner := php.New()
	must(t, owner.Set("a", outer))
	changed, e := owner.Eval(ctx, `$a[0][1]=new stdClass;return $a;`)
	must(t, e)
	if e := php.New().Set("x", changed); e == nil {
		t.Fatal("writable clone kept input summary")
	}
	check := php.New()
	must(t, check.Set("x", outer))
	v, e := check.Eval(ctx, `return $x[0][1];`)
	want(t, v, e, php.Int(2))
}

func TestGeneralExecutionParity(t *testing.T) {
	for _, set := range []struct {
		src   string
		cases []testInput
	}{{extended, extendedInputs()}, {general, generalInputs(t)}, {representative, businessInputs(t)}, {validation, validationInputs(t)}} {
		for _, tc := range set.cases {
			t.Run(tc.name, func(t *testing.T) {
				p, e := php.Compile(set.src + "\nreturn " + tc.name + "($host);")
				must(t, e)
				b, e := p.MarshalBinary()
				must(t, e)
				p, e = php.LoadProgram(b)
				must(t, e)
				in := map[string]php.Value{"host": tc.arg}
				ref := sameExecution(t, p, php.Limits{}, in)
				if ref.diagnostic != "" {
					t.Fatal(ref)
				}
				for _, k := range []int64{110, 270, 510, 1077, ref.stats.Steps / 2, ref.stats.Steps - 1, ref.stats.Steps} {
					sameExecution(t, p, php.Limits{MaxSteps: k}, in)
				}
				for _, k := range []int64{950, 4700, ref.stats.MemoryCharged / 2, ref.stats.MemoryCharged - 1} {
					sameExecution(t, p, php.Limits{MaxMemory: k}, in)
				}
			})
		}
	}
}

func TestPackedIntegerWrites(t *testing.T) {
	for _, n := range []int{3, 4, 5, 31, 32, 33, 128, 1031} {
		vals := make([]int64, n)
		for i := range vals {
			vals[i] = int64((i*73)%19-9) * 1103
		}
		vals[0], vals[n-1] = math.MinInt64, math.MaxInt64
		for _, op := range []string{"sort", "rsort"} {
			sorted := slices.Clone(vals)
			slices.Sort(sorted)
			if op == "rsort" {
				slices.Reverse(sorted)
			}
			for _, pre := range []string{"", `$a[100000]=42;unset($a[100000]);`, `$tmp=$a;$a=[];foreach($tmp as $k=>$v)$a["x".$k]=$v;`, `$snapshot=$a;`} {
				p, err := php.Compile(`$a=[];foreach($input as $x)$a[]=$x;` + pre + op + `($a);$a[]=71;return $a;`)
				must(t, err)
				for _, fast := range []bool{false, true} {
					vm := php.New(php.WithOptimizations(fast))
					must(t, vm.Set("input", vals))
					for rep := 0; rep < 2; rep++ {
						got, err := vm.Run(ctx, p)
						must(t, err)
						if got.Len() != n+1 {
							t.Fatalf("size %d, want %d", got.Len(), n+1)
						}
						for j, pair := range got.Pairs() {
							want := int64(71)
							if j < n {
								want = sorted[j]
							}
							if pair.Key != php.Int(int64(j)) || pair.Value != php.Int(want) {
								t.Fatalf("%s %d #%d got %v want %d", op, n, j, pair, want)
							}
						}
						if before, ok := vm.Get("snapshot"); ok {
							if before.Len() != n {
								t.Fatal("snapshot size changed")
							}
							for i, pair := range before.Pairs() {
								if pair.Key != php.Int(int64(i)) || pair.Value != php.Int(vals[i]) {
									t.Fatal("snapshot changed")
								}
							}
						}
					}
				}
			}
		}
	}
}

func TestIntegerReductionBoundaries(t *testing.T) {
	p, e := php.Compile(`$s=0;foreach($input as $key=>$v){$s+=$v;}return [$s,$key,$v];`)
	must(t, e)
	for _, pos := range []int{0, 1, 31, 32, 33, 63, 64, 65} {
		for _, bad := range []php.Value{php.Int(math.MaxInt64), php.Int(math.MinInt64), php.String("3"), php.Float(0.75), php.String("bad")} {
			rows := make([]php.Pair, 79)
			for j := range rows {
				x := int64(1)
				if bad == php.Int(math.MinInt64) {
					x = -1
				}
				rows[j] = php.Pair{Key: php.String(fmt.Sprint("row", j)), Value: php.Int(x)}
			}
			rows[pos].Value = bad
			v, e := php.Array(rows...)
			must(t, e)
			input := map[string]php.Value{"input": v}
			ref := sameExecution(t, p, php.Limits{}, input)
			for _, limit := range []int64{8, 166, 170, 322, ref.stats.Steps - 1, ref.stats.Steps} {
				sameExecution(t, p, php.Limits{MaxSteps: limit}, input)
			}
		}
	}
}

func TestLinearReductionBoundaries(t *testing.T) {
	local := checkedPlan(t, `foreach($items as $key=>$v)$s+=$v*$rate+$bias;
		return [$s,$key,$v];`, "foreach.reduce", true)
	method := checkedPlan(t, `declare(strict_types=1);
		final class Price {
			function __construct(private int $rate){}
			function line(int $v):int{return $v*$this->rate-19;}
		}
		$p=new Price($rate);
		foreach($items as $key=>$v)$s+=$p->line($v);
		return [$s,$key,$v];`, "foreach.int-call", true)
	const bound = 1 << 25
	for _, p := range []*php.Program{local, method} {
		for _, tc := range []struct {
			start, rate, bias int64
			item              php.Value
		}{
			{1<<62 - 1, -bound, bound, php.Int(math.MinInt32)},
			{-(1 << 62) + 1, bound, -bound, php.Int(math.MinInt32)},
			{1 << 62, bound + 1, -bound - 1, php.Int(math.MaxInt32 + 1)},
			{-(1 << 62), -bound - 1, bound + 1, php.Int(math.MinInt32 - 1)},
			{0, 1 << 40, -19, php.Int(1 << 23)},
			{0, 2, -19, php.Int(math.MaxInt64)},
			{0, -1, 0, php.Int(math.MinInt64)},
			{0, 1, -19, php.Int(math.MinInt64 + 2)},
			{0, 1, 19, php.Int(math.MaxInt64 - 2)},
			{math.MaxInt64 - 20, 7, -19, php.Int(1 << 20)},
			{math.MinInt64 + 20, 7, -19, php.Int(-(1 << 20))},
			{3, 7, -19, php.Float(0.75)},
			{3, 7, -19, php.String("42")},
			{3, 7, -19, php.String("x")},
		} {
			for _, pos := range []int{1, 31, 32, 33, 63, 64, 65} {
				rows := make([]php.Value, 73)
				for i := range rows {
					rows[i] = php.Int(0)
				}
				rows[pos] = tc.item
				in := map[string]php.Value{
					"items": php.List(rows...), "s": php.Int(tc.start),
					"rate": php.Int(tc.rate), "bias": php.Int(tc.bias),
				}
				checkPlanBudget(t, p, in, false)
			}
		}
	}
	// Exercise all 32 terms at the bound, including a negative scale.
	// The first iteration of a method call does the normal binding.
	for _, sign := range []int64{-1, 1} {
		rows := make([]php.Value, 65)
		for i := range rows {
			rows[i] = php.Int(math.MinInt32)
		}
		for _, p := range []*php.Program{local, method} {
			checkPlanBudget(t, p, map[string]php.Value{
				"items": php.List(rows...), "s": php.Int(sign * (1<<62 - 1)),
				"rate": php.Int(-sign * bound), "bias": php.Int(sign * bound),
			}, false)
		}
	}
	// An intermediate float promotion is visible even if the next term
	// would bring an exact mathematical sum back inside the integer range.
	for _, sign := range []int64{-1, 1} {
		rows := make([]php.Value, 40)
		for i := range rows {
			rows[i] = php.Int(sign * (1 - 2*int64(i%2)))
		}
		checkPlanBudget(t, local, map[string]php.Value{
			"items": php.List(rows...), "s": php.Int(sign * (math.MaxInt64 - 1)),
			"rate": php.Int(3), "bias": php.Int(0),
		}, true)
	}
}

func TestSortReassignment(t *testing.T) {
	items := make([]php.Value, 64)
	for i := range items {
		items[i] = php.Int(int64(len(items) - 1 - i))
	}
	input := map[string]php.Value{"input": php.List(items...)}
	for _, body := range []string{
		`$a=$input;sort($a);$x=$a;$a=$input;rsort($a);return [$a,$x];`,
		`$a=$input;sort($a);$x=&$a[0];$a=$input;rsort($a);$x=600;return [$a,$x];`,
		`$a=$input;sort($a);$x=[];foreach($a as $key=>$v){if(!$key){$a=$input;rsort($a);}$x[]=$v;}return [$x,$a];`,
		`$a=$input;sort($a);$x=[];foreach($a as $key=>&$v){if(!$key){$a=$input;rsort($a);}$x[]=$v;}unset($v);return [$x,$a];`,
		`$a=$input;sort($a);$x=fn()=>$a;$a=$input;rsort($a);return [$x(),$a];`,
		`$a=$input;sort($a);$x=&$a;$a=$input;rsort($a);return [$x,$a];`,
		`$a=$input;sort($a);$a=$a;rsort($a);$a[]=3;return $a;`,
	} {
		p, e := php.Compile(body)
		must(t, e)
		ref := sameExecution(t, p, php.Limits{}, input)
		for _, limit := range []int64{512, 8800, ref.stats.MemoryCharged - 1, ref.stats.MemoryCharged} {
			sameExecution(t, p, php.Limits{MaxMemory: limit}, input)
		}
		for _, limit := range []int64{462, 500, ref.stats.Steps - 1, ref.stats.Steps} {
			sameExecution(t, p, php.Limits{MaxSteps: limit}, input)
		}
	}
}

func TestProjectedSortReassignment(t *testing.T) {
	pairs := make([]php.Pair, 73)
	for i := range pairs {
		pairs[i] = php.Pair{Key: php.String(fmt.Sprintf("row-%d", i)), Value: php.Int(int64(i*53%73 - 36))}
	}
	rows, err := php.Array(pairs...)
	must(t, err)
	input := map[string]php.Value{"input": rows}
	for _, cmp := range []string{
		`fn($l,$r)=>($l%5)<=>($r%5)`, // ties retain input order
		`fn(int $l,int $r):int=>($r*2+1)<=>($l*2+1)`,
		`fn($l,$r)=>($l*PHP_INT_MAX)<=>($r*PHP_INT_MAX)`,
		`function($x,$y){throw new LogicException("no");}`,
	} {
		for _, setup := range []string{``, `$x=$a;`, `$x=&$a[2];`} {
			src := `$a=$input;usort($a,fn($x,$y)=>$x<=>$y);` + setup + `$a=$input;try{usort($a,` + cmp + `);}catch(LogicException $e){$s=$e->getMessage();}return $a;`
			p, e := php.Compile(src)
			must(t, e)
			raw, e := p.MarshalBinary()
			must(t, e)
			image, e := php.LoadProgram(raw)
			must(t, e)
			for _, prog := range []*php.Program{p, image} {
				result := sameExecution(t, prog, php.Limits{}, input)
				for _, n := range []int64{2, 251, 252, 253, 254, 255, 256, 257, 2048, result.stats.Steps / 2, result.stats.Steps - 2, result.stats.Steps - 1, result.stats.Steps} {
					sameExecution(t, prog, php.Limits{MaxSteps: n}, input)
				}
				for _, n := range []int64{1024, 10000, result.stats.MemoryCharged - 1, result.stats.MemoryCharged} {
					sameExecution(t, prog, php.Limits{MaxMemory: n}, input)
				}
				sameExecution(t, prog, php.Limits{MaxDepth: 1}, input)
			}
		}
	}
}

// The result of a projected comparison is built from the ordered indices.
// Assignment, sorting, nested updates and append must each preserve the
// appropriate COW boundary, including the source's deleted integer key.
func TestProjectedRowsCopy(t *testing.T) {
	const rows = `
	$a=[];$labels=["z","\0A","A","A\0","A\0\0","AB","中文","中文X","","\xff"];
	for($i=0;$i<41;$i++){
		$a[$i%2 ? $i+4 : "k".$i]=["x"=>$labels[$i%10],"y"=>($i*7)%11,"z"=>["id"=>$i]];
	}
	$a[91]=null;unset($a[91]);`
	for _, method := range []string{"usort", "uasort"} {
		for i, compare := range []string{
			`fn($a,$b)=>$a["y"]<=>$b["y"]`,
			`fn($a,$b)=>$b["x"]<=>$a["x"]`,
			`fn($a,$b)=>($a["x"]<=>$b["x"])?:($b["y"]<=>$a["y"])`,
			`fn($a,$b)=>($b["y"]<=>$a["y"])?:($a["x"]<=>$b["x"])`,
		} {
			for j, change := range []string{"", `$alias=&$a[9];`, `$x=3;$a[7]["y"]=&$x;`, `foreach($a as &$x){}unset($x);`} {
				t.Run(fmt.Sprintf("%s/%d/%d", method, i, j), func(t *testing.T) {
					p, err := php.Compile(rows + change + `$snapshot=$a;` + method + `($a,` + compare + `);
					foreach($a as $key=>$v){$a[$key]["z"]["id"]=-7;break;}
					$a[]="tail";$snapshot["k0"]["x"]="new";$snapshot[]="old";
					return [$a,$snapshot];`)
					must(t, err)
					b, err := p.MarshalBinary()
					must(t, err)
					q, err := php.LoadProgram(b)
					must(t, err)
					full := sameExecution(t, p, php.Limits{}, nil)
					if full.diagnostic != "" {
						t.Fatal(full.diagnostic)
					}
					if got := sameExecution(t, q, php.Limits{}, nil); got != full {
						t.Fatal("round trip changed execution")
					}
					for _, n := range []int64{full.stats.Steps / 2, full.stats.Steps - 220, full.stats.Steps - 42, full.stats.Steps - 1} {
						sameExecution(t, q, php.Limits{MaxSteps: n}, nil)
					}
					sameExecution(t, q, php.Limits{MaxDepth: 1}, nil)
					sameExecution(t, q, php.Limits{MaxMemory: full.stats.MemoryCharged - 1}, nil)
				})
			}
		}
	}
}
