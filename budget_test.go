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

func TestTextCancellation(t *testing.T) {
	repeated := php.String(strings.Repeat("abc🙂", 1<<16))
	quoted := php.String(`"` + repeated.String() + `"`)
	for _, tc := range []struct {
		name string
		args []php.Value
	}{
		{"str_contains", []php.Value{repeated, php.String("missing")}},
		{"str_starts_with", []php.Value{repeated, repeated}},
		{"str_ends_with", []php.Value{repeated, repeated}},
		{"strpos", []php.Value{repeated, php.String("missing")}},
		{"mb_strlen", []php.Value{repeated}},
		{"mb_substr", []php.Value{repeated, php.Int(0)}},
		{"strtoupper", []php.Value{repeated}},
		{"strtolower", []php.Value{repeated}},
		{"json_validate", []php.Value{quoted}},
		{"json_validate", []php.Value{php.String(strings.Repeat(" ", 1<<19) + "0")}},
		{"strtolower", []php.Value{php.String(strings.Repeat("a", 1<<19) + "B")}},
		{"json_decode", []php.Value{quoted}},
		{"json_encode", []php.Value{repeated, php.Int(512)}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			parent, cancel := context.WithCancel(ctx)
			defer cancel()
			cc := &checkedContext{Context: parent, cancel: cancel}
			vm := php.New()
			if _, err := vm.Call(cc, tc.name, tc.args...); !errors.Is(err, context.Canceled) {
				t.Fatalf("polls %d: %v", cc.checks.Load(), err)
			}
			if v, e := vm.Call(ctx, "strlen", php.String("ok")); e != nil || v != php.Int(2) {
				t.Fatal(v, e)
			}
		})
	}
}

func TestLongStringWindows(t *testing.T) {
	vm := php.New()
	c, cancel := context.WithCancel(ctx)
	defer cancel()
	big := strings.Repeat("x", 1<<17)
	miss := php.String("z" + big[1:])
	for _, fn := range []string{"strpos", "str_contains", "str_starts_with", "str_ends_with"} {
		v, e := vm.Call(c, fn, php.String(big+"x"), miss)
		want(t, v, e, php.Bool(false))
	}
	v, e := vm.Call(c, "strtolower", php.String(big+"B"))
	want(t, v, e, php.String(big+"b"))
	for _, length := range []int{1, 7, 31, 32767, 32768, 32769, 64000} {
		word := strings.Repeat("x", length-1) + "y"
		for _, pos := range []int{0, 32760, 32767, 32768, 32769, 65535, 65536} {
			s := strings.Repeat(".", pos) + word + strings.Repeat(".", 32768)
			x, e := vm.Call(c, "strpos", php.String(s), php.String(word))
			if e != nil || x != php.Int(int64(pos)) {
				t.Fatalf("size %d offset %d: %v %v", length, pos, x, e)
			}
		}
	}
	for _, prefix := range []int{32765, 32766, 32767, 32768} {
		for _, tail := range []string{"🙂", "🙂\xff", "\x80\x80\x80\x80"} {
			text := php.String(strings.Repeat("a", prefix) + tail + strings.Repeat("b", 100))
			actual, e := vm.Call(c, "json_encode", text, php.Int(512))
			reference, refErr := vm.Call(ctx, "json_encode", text, php.Int(512))
			if e != nil || refErr != nil || actual != reference {
				t.Fatalf("prefix %d tail %x: %v %v", prefix, tail, e, refErr)
			}
		}
	}
}
