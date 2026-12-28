package php_test

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	php "github.com/AliceSync/go-php"
)

// The embedded Context is canceled deterministically on a later check.
// This exercises compiler polling without a timing-sensitive sleep.
type checkedContext struct {
	context.Context
	cancel context.CancelFunc
	checks atomic.Int32
}

func (c *checkedContext) Err() error {
	if c.checks.Add(1) == 6 {
		c.cancel()
	}
	return c.Context.Err()
}

func TestCompileCancellation(t *testing.T) {
	for _, eval := range []bool{false, true} {
		ctx, cancel := context.WithCancel(context.Background())
		cc := &checkedContext{Context: ctx, cancel: cancel}
		src := strings.Repeat("$x=1;\n", 10000)
		var err error
		if eval {
			vm := php.New()
			_, err = vm.Eval(cc, src)
			if _, ok := vm.Get("x"); ok {
				t.Error("canceled compilation ran script")
			}
		} else {
			_, err = php.CompileFileContext(cc, "large.php", src)
			var pe *php.Error
			if !errors.As(err, &pe) || pe.File != "large.php" {
				t.Fatal(err)
			}
		}
		cancel()
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("eval=%v %d polls: %v", eval, cc.checks.Load(), err)
		}
	}
	ctx, cancel := context.WithDeadline(ctx, time.Now().Add(-time.Millisecond))
	defer cancel()
	if _, e := php.CompileContext(ctx, "return 3;"); !errors.Is(e, context.DeadlineExceeded) {
		t.Fatal(e)
	}
}
func TestStepAndDepthAccounting(t *testing.T) {
	m, e := php.CompileModules(map[string]string{
		"body.php":  `return inner();`,
		"entry.php": `function inner(){return host();}return require "body.php";`,
	})
	must(t, e)
	for _, depth := range []int{3, 4} {
		vm := php.New(php.WithModules(m), php.WithLimits(php.Limits{MaxDepth: depth}))
		must(t, vm.Bind("host", func() int { return 9 }))
		v, e := vm.RunFile(ctx, "entry.php")
		if depth == 3 && !errors.Is(e, php.ErrLimit) {
			t.Fatal(v, e)
		}
		if depth == 4 {
			want(t, v, e, php.Int(9))
		}
		s, e := vm.LastStats()
		must(t, e)
		if s.PeakDepth != depth || s.ModulesLoaded != 2 || s.Steps <= 1 {
			t.Fatal(s)
		}
	}
	vm := php.New(php.WithLimits(php.Limits{MaxSteps: 50}))
	must(t, vm.Register("fanout", func(c *php.Call, _ []php.Value) (php.Value, error) {
		for i := 0; i < 100; i++ {
			if _, err := c.Call("add", php.Int(1)); err != nil {
				break
			}
		}
		return php.Int(1), nil
	}))
	must(t, vm.Bind("add", func(x int64) int64 { return x + 1 }))
	if _, e := vm.Call(ctx, "fanout"); !errors.Is(e, php.ErrLimit) {
		t.Fatal(e)
	}
	s, e := vm.LastStats()
	must(t, e)
	if s.Steps != 50 || s.PeakDepth != 2 {
		t.Fatal(s)
	}
}
func TestFusedControlFlow(t *testing.T) {
	for _, s := range []string{
		`$i='01';$n='05';$s=0;while($i<$n){$s+=$i;$i++;}return $s===10;`,
		`$s=0;for($i=1,$j=5;$i<=5;++$i,--$j){$s+=$j;}return $s===15;`,
		`$x=PHP_INT_MAX;$x++;return is_float($x);`,
		`$a=[null,false,true,1,2,2.5,'0','abc',[],NAN];foreach($a as $i){foreach($a as $j){$b=$i<$j;if($i<$j){if(!$b)return false;}elseif($b)return false;}}return true;`,
		`$s=0;for(;;){if($s>=4)break;++$s;}return $s===4;`,
	} {
		v, e := php.New().Eval(ctx, s)
		want(t, v, e, php.Bool(true))
	}
}
func TestDeadlineWhileStreaming(t *testing.T) {
	vm := php.New(php.WithTimeout(time.Second))
	g, e := vm.Eval(ctx, `function stream(){while(true)yield 7;}return stream();`)
	must(t, e)
	parent, cancel := context.WithCancel(ctx)
	_, v, ok, e := vm.Next(parent, g)
	want(t, v, e, php.Int(7))
	if !ok {
		t.Fatal("no item")
	}
	cancel()
	if _, _, _, e = vm.Next(parent, g); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
	must(t, vm.CloseGenerator(ctx, g))
}

func TestLargeDeclarationBudgetIsAtomic(t *testing.T) {
	vm := php.New(php.WithLimits(php.Limits{MaxSteps: 4}))
	for _, src := range []string{
		`function f(){}function b(){}function c(){}function d(){}function e(){}`,
		`class First{}class Named{const A=1;const B=2;const C=3;}`,
	} {
		_, e := vm.Eval(ctx, src)
		if !errors.Is(e, php.ErrLimit) {
			t.Fatal(src, e)
		}
	}
	if _, e := vm.Eval(ctx, `class First{}class Named{}function f(){}`); e != nil {
		t.Fatal("partially declared", e)
	}
}
func TestWideNamedArguments(t *testing.T) {
	vm := php.New()
	v, e := vm.Eval(ctx, `function gather($a,$b,$c,$d,$e,$f,$g,$h,$i,$j,...$tail){
  return [$a,$b,$c,$d,$e,$f,$g,$h,$i,$j,$tail];
 }
 return gather(j:10,a:1,c:3,b:2,e:5,f:6,d:4,h:8,g:7,i:9,z:42)===[1,2,3,4,5,6,7,8,9,10,['z'=>42]];`)
	want(t, v, e, php.Bool(true))
	if _, e := vm.Eval(ctx, `gather(1,2,3,4,5,6,7,8,9,10,a:2);`); e == nil {
		t.Fatal("duplicate argument accepted")
	}
}
func TestThrowableNamesDoNotMaskEngineErrors(t *testing.T) {
	vm := php.New(php.WithLimits(php.Limits{MaxSteps: 100}))
	v, e := vm.Eval(ctx, `class LimitError extends Exception{}try{throw new LimitError('user');}catch(Throwable $e){return $e->getMessage();}`)
	want(t, v, e, php.String("user"))
	if _, e := vm.Eval(ctx, `try{for(;;){}}catch(Throwable $e){return 4;}`); !errors.Is(e, php.ErrLimit) {
		t.Fatal(e)
	}
}
func TestSpecializedCallbackReentry(t *testing.T) {
	vm := php.New()
	var outer *php.Call
	must(t, vm.Bind("inner", func(n int64) int64 {
		if outer.Context() != nil {
			t.Error("outer token valid in nested binding")
		}
		return n + 1
	}))
	must(t, vm.Register("outer", func(c *php.Call, _ []php.Value) (php.Value, error) {
		outer = c
		v, e := c.Call("inner", php.Int(1))
		if outer.Context() == nil {
			t.Error("outer token invalid after reentry")
		}
		return v, e
	}))
	v, e := vm.Eval(ctx, `return outer();`)
	want(t, v, e, php.Int(2))
}
