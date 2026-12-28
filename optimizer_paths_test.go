package php_test

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"
	"testing"
	"time"

	php "github.com/AliceSync/go-php"
)

// Match the interpreter on warm and cold frames, with and without a
// deadline. Each call gets a fresh budget. Compare the exact exhausted
// instruction, including failed calls following a less expensive branch.
func TestIntPaths(t *testing.T) {
	for i, tc := range []struct {
		body    string
		planned bool
	}{
		{`if($x<5)return 90; if($x<=21)return 90+($x-5)*4; return 154+($x-21)*7;`, true},
		{`if($x%4===2){return $x+8;}elseif($x>8){return 2*$x-9;}else{return 9-$x;}`, true},
		{`if($x!=8)return $x+$x*3;return 2;`, true},
		{`if($x)return 12-$x*2;return 500;`, true},
		{`return 0;`, true},
		{`if($x<=6)return $x*$x;return 4;`, false},
		{`if($x<=3)return $x*9223372036854775807-9223372036854775807;return $x;`, false},
		{`if($x<30)return 9;`, false},
		{`if($x<5)return 10; echo "!";return 20;`, false},
		{`if($x>50)return 4;return $x%0;`, false},
		{`if($x<4)return $x+1;return 20/(1+$x);`, false},
		{`if($x>0)return $x+5;return 1+$notSet;`, false},
		{`if($x>4){$x=1;}return 4;`, false},
		{`if($x===1)return 2;return 10+$x*2+1;`, true},
	} {
		t.Run(fmt.Sprint(i), func(t *testing.T) {
			p, e := php.Compile(`declare(strict_types=1);function BandCost(int $x):int{` + tc.body + `}`)
			must(t, e)
			raw, e := p.MarshalBinary()
			must(t, e)
			p, e = php.LoadProgram(raw)
			must(t, e)
			var listing strings.Builder
			must(t, p.Disassemble(&listing))
			if strings.Contains(listing.String(), "[int.paths]") != tc.planned {
				t.Fatal(listing.String())
			}
			for limit := int64(2); limit < 35; limit++ {
				vms := [2]*php.VM{}
				var logs [2]strings.Builder
				for i := range vms {
					vms[i] = php.New(php.WithLimits(php.Limits{MaxSteps: limit}), php.WithOutput(&logs[i]), php.WithOptimizations(i != 0))
					_, e = vms[i].Run(ctx, p)
					must(t, e)
				}
				background, cancel := context.WithTimeout(ctx, time.Minute)
				defer cancel()
				for j, x := range []int64{1, 0, 5, -66, 20, 21, 22, 4, 6, -1, math.MinInt32, math.MaxInt32, math.MaxInt32 + 1, math.MaxInt64, math.MinInt64, 50, 33, 10, 2, 1, 1} {
					c, name := ctx, "BandCost"
					if j%5 == 3 {
						c = background
					}
					if j%6 == 0 {
						name = "\\BANDCOST"
					}
					var pair [2]observation
					for k, vm := range vms {
						v, e := vm.Call(c, name, php.Int(x))
						stats, err := vm.LastStats()
						must(t, err)
						pair[k] = observation{fmt.Sprintf("%v:%v / %s", v.Kind(), v, logs[k].String()), fmt.Sprint(e), stats}
					}
					if pair[0] != pair[1] {
						t.Fatalf("x=%d steps=%d baseline=%+v optimized=%+v", x, limit, pair[0], pair[1])
					}
				}
			}
		})
	}
}

func TestCachedDispatchAndInput(t *testing.T) {
	vm := php.New()
	data, err := php.FromGo([]map[string]any{{"k": []int{1, 2, 3}}, {"k": []int{4, 5, 6}}})
	must(t, err)
	if e := php.New(php.WithLimits(php.Limits{MaxArray: 2})).Set("x", data); e == nil {
		t.Fatal("nested array limit ignored")
	}
	for i := 1; i <= 3; i++ {
		_, err := vm.Eval(ctx, fmt.Sprintf(`function CalcCost($a){return $a[1]["k"][0]+%d;}`, i))
		must(t, err)
		for _, name := range []string{"CalcCost", "CalcCost", "\\CalcCost", "calccost", "CALCCOST"} {
			x, e := vm.Call(ctx, name, data)
			want(t, x, e, php.Int(int64(4+i)))
		}
		c, cancel := context.WithCancel(ctx)
		cancel()
		if _, e := vm.Call(c, "CalcCost", data); !errors.Is(e, context.Canceled) {
			t.Fatal(e)
		}
		obj, e := vm.Eval(ctx, `class Token{} return new Token();`)
		must(t, e)
		wrapped, e := php.FromGo([]map[string]any{{"nested": []any{obj}}})
		must(t, e)
		if e = vm.Set("input", wrapped); e != nil {
			t.Fatal(e)
		}
		if e = php.New().Set("input", wrapped); e == nil {
			t.Fatal("foreign object accepted")
		}
		must(t, vm.Reset())
		if e = vm.Set("input", wrapped); e == nil {
			t.Fatal("stale object accepted")
		}
		if _, e = vm.Call(ctx, "CalcCost", data); e == nil {
			t.Fatal("stale function")
		}
	}
}

func TestDenseGroup(t *testing.T) {
	input := make([]php.Value, 315)
	for i := range input {
		input[i] = php.Int(int64((i*17 + 7) % 128))
	}
	for i, src := range []string{
		`foreach($items as $key=>$v){$a[$v]=($a[$v]??3)+1;}`,
		`foreach($items as $v){$a[$v]=($a[$v]??3)-$v;}`,
		`foreach($items as $v){$a[$v]=($a[$v]??9223372036854775806)+1;}`,
		`foreach($items as $v){$a[$v]=($a[$v]??0)+1;}$s=$a;unset($a[14]);$a[1000]="one";`,
		`foreach($items as $v){$a[$v]=($a[$v]??0)+1;}$s=$a;ksort($a);`,
		`foreach($items as $v){$a[$v]=($a[$v]??0)+1;}$s=$a;sort($a);`,
	} {
		t.Run(fmt.Sprint(i), func(t *testing.T) {
			p, e := php.Compile(`$a=[];` + src + `$a[]=3;return [$a,$v,$s,$key];`)
			must(t, e)
			for _, v := range []php.Value{php.Int(9), php.Int(-20), php.Int(128), php.String("2"), php.String("00"), php.Float(1.3), php.Null(), php.List()} {
				items := append([]php.Value(nil), input...)
				items[35] = v
				params := map[string]php.Value{"items": php.List(items...)}
				got := sameExecution(t, p, php.Limits{}, params)
				for _, k := range []int64{4, 47, 112, 180, 200, 270, 442, 631, 1025, got.stats.Steps - 3} {
					sameExecution(t, p, php.Limits{MaxSteps: k}, params)
				}
				for _, k := range []int{2, 8, 10, 17, 33, 127} {
					sameExecution(t, p, php.Limits{MaxMemory: int64(k*128 + 1000)}, params)
				}
			}
		})
	}
}

// Recycled storage must never overwrite a retained array, including a
// snapshot taken in PHP after the indexed writes or a nested child.
func TestPrivateIndexedCopies(t *testing.T) {
	p, e := php.Compile(`function mapData($a){
		for ($i=0;$i<12;$i++)$a[$i]=$a[$i]*3+2;
		return $a[4]+$a[7];
	}
	function keep($a){
		for ($i=0;$i<12;$i++)$a[$i]=$a[$i]*2;
		return $a;
	}
	function keepBoth($a){
		$orig=$a;
		for ($i=0;$i<12;$i++) $a[$i]=$a[$i]+10;
		$snapshot=$a;
		$a[4]=7;
		return [$orig,$snapshot,$a];
	}
	function readNested($a){
		for ($i=0;$i<12;$i++) $a[$i]=$a[$i]+5;
		return $a[12][0]+$a[0];
	}`)
	must(t, e)
	for _, opt := range []bool{false, true} {
		vm := php.New(php.WithOptimizations(opt))
		_, e = vm.Run(ctx, p)
		must(t, e)
		values := make([]php.Value, 13)
		for i := range values {
			values[i] = php.Int(int64(i))
		}
		values[12] = php.List(php.Int(7))
		source := php.List(values...)
		a, e := vm.Call(ctx, "keep", source)
		must(t, e)
		b, e := vm.Call(ctx, "keepBoth", source)
		must(t, e)
		before := b.Pairs()
		for j := 0; j < 60; j++ {
			v, e := vm.Call(ctx, "mapData", source)
			want(t, v, e, php.Int(37))
			v, e = vm.Call(ctx, "readNested", source)
			want(t, v, e, php.Int(12))
			next, e := vm.Call(ctx, "keep", source)
			must(t, e)
			if n, _ := next.Lookup(php.Int(10)); n != php.Int(20) {
				t.Fatal(n)
			}
			if j == 30 {
				must(t, vm.Reset())
				_, e = vm.Run(ctx, p)
				must(t, e)
			}
		}
		for j, check := range []php.Value{source, a, before[0].Value, before[1].Value, before[2].Value} {
			if v, ok := check.Lookup(php.Int(4)); !ok || v != php.Int([]int64{4, 8, 4, 14, 7}[j]) {
				t.Fatal("corrupted snapshot", j, v)
			}
		}
	}
}
