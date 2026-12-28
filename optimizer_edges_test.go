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
