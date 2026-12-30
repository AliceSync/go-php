package php_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"math"
	"testing"

	php "github.com/AliceSync/go-php"
)

func TestScalarHelperSafety(t *testing.T) {
	for i, src := range []string{
		`function f(int $x):int{return $x<=100?0:(int)(($x-1)/100);} $s=0; foreach($a as $x){$s+=f($x);} return $s;`,
		`function f(int $x,int $y):int{if($x<$y)return $x%7;return ($x+$y*3)%5;} $v=0;foreach($a as $x){$v+=f($x,9);}return $v;`,
		`$f=static fn(int $x):int=>($x%7)===2 ? $x>>3 : $x&31;return array_map($f,$a);`,
		`class X {function useIt($v){return ($v>1)?(int)($v/9):($v<<4);}} $s=0;$o=new X;foreach($a as $x){$s+=$o->useIt($x);}return $s;`,
		`function f($x){$y=$x%7;return (int)(100/$y);} $v=0;try{foreach($a as $x){$v+=f($x);}}catch(DivisionByZeroError $e){return $x;}return $v;`,
		`function f($x){return $x>5?($x|7):($x^3);}return array_map('f',$a);`,
		`function f($x,$y){return ($x*3+($y%7))%11;}return array_reduce($a,'f',1);`,
	} {
		t.Run(fmt.Sprint(i), func(t *testing.T) {
			p, e := php.Compile(src)
			must(t, e)
			image, e := p.MarshalBinary()
			must(t, e)
			p, e = php.LoadProgram(image)
			must(t, e)
			var listing bytes.Buffer
			must(t, p.Disassemble(&listing))
			if !bytes.Contains(listing.Bytes(), []byte("[int.local]")) {
				t.Fatalf("missing scalar plan\n%s", listing.Bytes())
			}
			var data [35]php.Value
			for j := range data {
				data[j] = php.Int(int64(j*97 - 7))
			}
			in := map[string]php.Value{"a": php.List(data[:]...)}
			ref := sameExecution(t, p, php.Limits{}, in)
			if ref.diagnostic != "" {
				t.Fatal(ref)
			}
			for n := int64(1); n <= ref.stats.Steps+2; n += 5 {
				sameExecution(t, p, php.Limits{MaxSteps: n}, in)
			}
			for _, n := range []int64{192, 512, 1024, ref.stats.MemoryCharged - 1, ref.stats.MemoryCharged} {
				sameExecution(t, p, php.Limits{MaxMemory: n}, in)
			}
			for _, n := range []int{1, 2, 3} {
				sameExecution(t, p, php.Limits{MaxDepth: n}, in)
			}
			for _, v := range []php.Value{php.Float(2.3), php.String("3"), php.Int(math.MinInt64), php.Int(math.MaxInt64), php.Null(), php.List()} {
				data[1] = v
				in["a"] = php.List(data[:]...)
				sameExecution(t, p, php.Limits{}, in)
			}
		})
	}
}

// A fast host call has no active PHP frame. Require the same steps, result,
// fallback errors and depth as a warmed ordinary invocation.
func TestScalarHostCall(t *testing.T) {
	ctx := context.Background()
	for _, src := range []string{
		`function f(int $x,int $y):int {return $x%$y;}`,
		`function f($x,$y):int {return (int)($x/$y);}`,
		`function f($x,$y){return $x<=>$y;}`,
		`function f($x,$y){return $x>$y?($x-$y):($x+$y);}`,
		`function f($x,$y){return $x<<$y;}`,
		`function f($x,$y){$s=($x^$y);return $s>=0?($s|1):($s&127);}`,
	} {
		p, e := php.Compile(src)
		must(t, e)
		a, b := php.New(), php.New(php.WithOptimizations(false))
		for _, vm := range []*php.VM{a, b} {
			_, e = vm.Run(ctx, p)
			must(t, e)
		}
		for _, x := range []int64{1, -1, 0, math.MaxInt64, math.MinInt64, 1<<53 + 1, 3} {
			for _, y := range []int64{1, 0, 2, -1, 9, -7, 65} {
				got, e1 := a.Call(ctx, "f", php.Int(x), php.Int(y))
				want, e2 := b.Call(ctx, "f", php.Int(x), php.Int(y))
				sa, ea := a.LastStats()
				sb, eb := b.LastStats()
				if ea != nil || eb != nil || sa != sb || got != want || fmt.Sprint(e1) != fmt.Sprint(e2) || errors.Is(e1, php.ErrorKind("InternalError")) {
					t.Fatalf("%s (%d,%d) fast=%v %v %+v generic=%v %v %+v", src, x, y, got, e1, sa, want, e2, sb)
				}
			}
		}
	}
}
