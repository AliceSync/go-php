package php_test

import (
	"context"
	"fmt"
	"math"
	"testing"
	"time"

	php "github.com/AliceSync/go-php"
)

// Exercise both direct host calls and in-script calls. Compare budgets and
// errors even on the call following a failed or cancelled invocation.
func TestArgumentFormula(t *testing.T) {
	for i, tc := range []struct {
		src      string
		eligible bool
	}{
		{`function f(int $x,int $y):int{return $x*$y+1;}`, true},
		{`function f($x,$y){return $y-$x;}`, true},
		{`function f($x,$y,$z){return ($x*$y+$z)%$y;}`, true},
		{`function f(int $x,$y,int $z){return $y*$x-$z;}`, true},
		{`function f($x,$y){return $x%$y;}`, true},
		{`function f($x,$y=1){return $x+$y;}`, false},
		{`function f(&$x,$y){return $x+$y;}`, false},
		{`function f($x,...$y){return $x+1;}`, false},
		{`function f($x,$y):float{return $x*$y;}`, false},
		{`function f($x,float $y){return $x*$y;}`, false},
		{`function f($x,$y){return $x+$unused;}`, false},
		{`function f($x,$y){return ($x+$y)*$x;}`, true},
		{`function f($x,$y,$z){return $x+$y+$z;}`, true},
		{`function f(int $x, int $y,int $z):int{return $x-$z-$y;}`, true},
		{`function f($x,$y,$z){return ($x%$y)*$z;}`, true},
		{`function f($x,$y){return ($x+$y)*($x-$y);}`, false},
		{`function f($x,$y){return ($x+$y)+$unused;}`, false},
		{`function f($x,$y){return $x+($y=5);}`, false},
		{`function f($x,$y){return $x/$y;}`, false},
	} {
		t.Run(fmt.Sprint(i), func(t *testing.T) {
			p := checkedPlan(t, tc.src, "int.formula", tc.eligible)
			cc, cancel := context.WithCancel(ctx)
			cancel()
			test := func(l php.Limits) {
				t.Helper()
				slow := php.New(php.WithLimits(l), php.WithOptimizations(false))
				fast := php.New(php.WithLimits(l))
				for _, vm := range []*php.VM{slow, fast} {
					_, err := vm.Run(ctx, p)
					must(t, err)
				}
				check := func(c context.Context, args ...php.Value) {
					t.Helper()
					a, e := slow.Call(c, "f", args...)
					b, g := fast.Call(c, "f", args...)
					left, _ := slow.LastStats()
					right, _ := fast.LastStats()
					if a != b || fmt.Sprint(e) != fmt.Sprint(g) || left != right {
						t.Fatalf("limits %+v arguments %v baseline %v %v %+v optimized %v %v %+v", l, args, a, e, left, b, g, right)
					}
				}
				x, y, z := php.Int(6), php.Int(3), php.Int(4)
				for j := 0; j < 2; j++ {
					check(ctx, x, y)
					check(nil, x, y, z)
					check(context.TODO(), x, y, z)
					check(cc, x, y)
					check(cc, x, y, z)
				}
				for _, a := range []php.Value{php.String("8"), php.Float(2), php.Bool(true), php.Null(), php.Int(math.MaxInt64), php.Int(math.MinInt64), php.Int(-1), php.Int(0)} {
					check(ctx, x, a)
					check(ctx, a, y)
					check(ctx, x, a, z)
					check(ctx, x, y, a)
				}
				check(ctx, x)
				check(ctx, x, y, z, y)
				check(ctx, x, y)
				check(ctx, x, y, z)
			}
			for _, l := range []php.Limits{{}, {MaxMemory: 300}, {MaxDepth: 1}, {Timeout: time.Second}} {
				test(l)
			}
			if tc.eligible {
				for n := int64(3); n < 16; n++ {
					test(php.Limits{MaxSteps: n})
				}
			}
		})
	}
	for _, src := range []string{
		`function f($a,$b,$c){return $a+$b+$c;}return [f(2,3,4),f(c:1,a:5,b:4),f(8,c:1,b:-3),f(a:7,b:PHP_INT_MAX,c:-11)];`,
		`function f(int $a,int $b,int $c){return ($a-$b)*$c;}return [f(2,3,4),f(...["b"=>3,"a"=>9,"c"=>5]),f(1,2,b:7)];`,
		`function f($a,$b){return ($a+$b)*$a;}return [f(2,1),f(1,b:4),f(b:2,typo:6)];`,
		`function f(int $a,int $b){return $a-$b;}return [f(2,1),f(15,6),f(b:3,a:8),f(...[9,8])];`,
		`function f($a,$b,$c){return ($a*$b+$c)%$b;}return [f(2,3,4),f(7,4,6),f(c:6,a:7,b:4),f(1,0,2)];`,
		`function f($a,$b){return $a*$b+3;}return [f(1,2),f(9223372036854775807,2),f(7,4),f('x',4)];`,
	} {
		p := checkedPlan(t, src, "int.formula", true)
		checkPlanBudget(t, p, nil, true)
	}
}
