package php_test

import (
	"context"
	"errors"
	"math"
	"strings"
	"testing"

	php "github.com/AliceSync/go-php"
)

func TestDeclarationFailureIsAtomic(t *testing.T) {
	vm := php.New()
	_, err := vm.Eval(ctx, `class Known{} function known(){return 1;}`)
	must(t, err)
	for _, source := range []string{
		`function fresh(){} function known(){}`,
		`class Clean{} class Conflict extends Missing{} function fresh(){}`,
		`class A extends B{} class B extends A{}`,
		`interface A {function go();}class B implements A{}`,
		`class Known{}`,
	} {
		if _, e := vm.Eval(ctx, source); e == nil {
			t.Fatalf("accepted %s", source)
		}
	}
	v, err := vm.Eval(ctx, `class A{} class B{} class Clean{} function fresh(){return 4;}return known()+fresh();`)
	want(t, v, err, php.Int(5))
	if _, e := vm.Call(ctx, "missing"); e == nil {
		t.Fatal("missing function accepted")
	}
	if _, e := vm.Run(ctx, new(php.Program)); e == nil {
		t.Fatal("zero program accepted")
	}
}
func TestNestedHostFailures(t *testing.T) {
	vm := php.New(php.WithLimits(php.Limits{MaxSteps: 200}))
	var expired *php.Call
	must(t, vm.Register("recurse", func(c *php.Call, args []php.Value) (php.Value, error) {
		expired = c
		if c.Context() != ctx {
			t.Fatal("context mismatch")
		}
		if _, err := vm.Call(ctx, "f"); !errors.Is(err, php.ErrBusy) {
			t.Fatalf("unexpected reentry %v", err)
		}
		if err := vm.Set("n", 1); !errors.Is(err, php.ErrBusy) {
			t.Fatal(err)
		}
		if err := c.Set("$n", 9); err != nil {
			t.Fatal(err)
		}
		if v, ok := c.Get("$n"); !ok || v.Int() != 9 {
			t.Fatal(v)
		}
		return c.Call("f", args...)
	}))
	v, e := vm.Eval(ctx, `function f($a){global $n;return $n+$a;}return recurse(7);`)
	want(t, v, e, php.Int(16))
	if _, err := expired.Call("f"); err == nil {
		t.Fatal("stale Call remained valid")
	}
	if _, ok := expired.Get("n"); ok {
		t.Fatal("stale Get")
	}
	if err := expired.Set("n", 1); err == nil {
		t.Fatal("stale Set")
	}
	must(t, vm.Register("ignore_failure", func(c *php.Call, args []php.Value) (php.Value, error) {
		_, _ = c.Invoke(args[0])
		return php.Bool(true), nil
	}))
	_, e = vm.Eval(ctx, `try {return ignore_failure(function(){while(true){}});}catch(Throwable $e){return "wrong";}`)
	if !errors.Is(e, php.ErrLimit) {
		t.Fatal(e)
	}
	v, e = vm.Call(ctx, "f", php.Int(8))
	want(t, v, e, php.Int(17))
}
func TestHostConversions(t *testing.T) {
	vm := php.New()
	must(t, vm.Bind("join_host", func(flag bool, s string, n uint16, b []byte, x float32, v php.Value, values []php.Value, pairs []php.Pair) ([]any, error) {
		return []any{flag, s, n, string(b), x, v, values[0], pairs[0].Key}, nil
	}))
	v, e := vm.Eval(ctx, `$x=join_host(true,"s",12,"hi",1.5,null,[42],["a"=>1]);return $x===[true,"s",12,"hi",1.5,null,42,"a"];`)
	want(t, v, e, php.Bool(true))
	for _, x := range []any{int8(-1), int16(-2), int32(-3), int64(-4), uint(4), uint8(2), uint16(8), uint32(10), uint64(7), float64(1.5), []byte("a"), [2]bool{}, []php.Pair{{Key: php.Int(0), Value: php.Int(2)}}} {
		if _, e := php.FromGo(x); e != nil {
			t.Errorf("%T: %v", x, e)
		}
	}
	for _, bad := range []any{nil, 12, func() (int, int) { return 1, 2 }, func(map[int]int) {}} {
		if vm.Bind("invalid", bad) == nil {
			t.Fatal("invalid signature accepted")
		}
	}
	must(t, vm.Bind("small", func(x int8) int8 { return x }))
	for _, arg := range []php.Value{php.Int(128), php.Int(-129), php.Float(1.5), php.Null(), php.String("1")} {
		if _, e := vm.Call(ctx, "small", arg); e == nil {
			t.Fatal("unchecked narrowing", arg)
		}
	}
	sentinel := errors.New("host sentinel")
	must(t, vm.Bind("stop_host", func() error { return php.Abort(sentinel) }))
	_, e = vm.Eval(ctx, `try {stop_host();}catch(Throwable $e){}`)
	if !errors.Is(e, sentinel) {
		t.Fatal(e)
	}
}
func TestByRefAndHostMethod(t *testing.T) {
	vm := php.New()
	must(t, vm.Bind("call_me", func(c *php.Call, o php.Value) (php.Value, error) { return c.CallMethod(o, "f", php.Int(3)) }))
	must(t, vm.Register("write", func(c *php.Call, a []php.Value) (php.Value, error) { return php.Null(), c.SetArg(0, php.Int(4)) }))
	v, e := vm.Eval(ctx, `class X {public $x=1;function f($n){return $this->x+$n;}} $o=new X; write($o->x);return call_me($o);`)
	want(t, v, e, php.Int(7))
	if _, e = vm.Eval(ctx, `write(2);`); e == nil {
		t.Fatal("write to literal accepted")
	}
}
func TestResourceEdges(t *testing.T) {
	for _, source := range []string{
		`$a=[];$a[0]=1;$a[1]=2;$a[2]=3;$a[3]=4;`,
		`$a=[1,2,3];$b=[...$a,4];`,
		`$a=[];while(true){$a[]=$a;}`,
		`function f(){return f();}f();`,
		`$x=[];while(true){$x=[$x,$x];}`,
		`$a=[2,1];usort($a,function($a,$b){while(true){}});`,
	} {
		_, e := php.New(php.WithLimits(php.Limits{MaxSteps: 5000, MaxDepth: 16, MaxMemory: 1 << 16, MaxArray: 3})).Eval(ctx, source)
		if !errors.Is(e, php.ErrLimit) {
			t.Fatalf("limit failed %s: %v", source, e)
		}
	}
	if _, e := php.Compile(strings.Repeat(" ", (1<<20)+1)); !errors.Is(e, php.ErrLimit) {
		t.Fatal(e)
	}
	if _, e := php.Compile(strings.Repeat(";", 130000)); !errors.Is(e, php.ErrLimit) {
		t.Fatal(e)
	}
	c, cancel := context.WithCancel(ctx)
	cancel()
	_, e := php.New().Eval(c, "echo 1;")
	if !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
}
func TestPositionsAndExceptions(t *testing.T) {
	vm := php.New()
	p, e := php.CompileFile("rules.php", "<?php\nfunction bad(){\n return 1/0;\n}\nbad();")
	must(t, e)
	_, e = vm.Run(ctx, p)
	if e == nil || !strings.Contains(e.Error(), "rules.php:3: DivisionByZeroError") {
		t.Fatal(e)
	}
	for _, source := range []string{
		`class Circle {const X=self::Y,Y=self::X;} return Circle::X;`,
		`abstract class C{}return new C;`,
		`function g():int {}return g();`,
		`class A{final public function go(){}}class B extends A{function go(){}}`,
		`class C{public $x=untrusted();}`,
		`$a=new stdClass;$b=new stdClass;$a->v=$a;$b->v=$b;return $a==$b;`,
	} {
		_, e := php.New().Eval(ctx, source)
		var pe *php.Error
		if !errors.As(e, &pe) || pe.Kind == "InternalError" {
			t.Fatalf("source %s, got %v", source, e)
		}
	}
}
func TestPersistentSnapshots(t *testing.T) {
	vm := php.New()
	before, e := vm.Eval(ctx, `$a=['x'=>[1]];return $a;`)
	must(t, e)
	_, e = vm.Eval(ctx, `$a['x'][0]=2;`)
	must(t, e)
	x, _ := before.Lookup(php.String("x"))
	v, _ := x.Lookup(php.Int(0))
	if v != php.Int(1) {
		t.Fatal("host snapshot mutated")
	}
	if _, e = php.New().Eval(ctx, `$a=[PHP_INT_MAX=>3];unset($a[PHP_INT_MAX]);$a[]=4;return $a;`); e != nil {
		t.Fatal(e)
	}
	if php.Float(math.Inf(-1)).String() != "-INF" {
		t.Fatal("negative infinity")
	}
}
func TestComparatorException(t *testing.T) {
	vm := php.New()
	v, e := vm.Eval(ctx, `$a=[3,1,2];try{usort($a,function(){throw new Exception("stop");});}catch(Exception $ex){}return $a===[3,1,2];`)
	want(t, v, e, php.Bool(true))
}

func TestGoPropertiesAndReset(t *testing.T) {
	vm := php.New()
	must(t, vm.Bind("id", func(x int) int { return x }))
	must(t, vm.Register("bump", func(c *php.Call, vs []php.Value) (php.Value, error) {
		v, e := c.GetProperty(vs[0], "x")
		if e != nil {
			return php.Null(), e
		}
		return v, c.SetProperty(vs[0], "x", php.Int(v.Int()+1))
	}))
	p, e := php.Compile(`class Box{
  public int $x=1;private int $y=2;
  function __construct(public readonly string $id){}
 } $obj=new Box("test");bump($obj);return $obj;`)
	must(t, e)
	obj, e := vm.Run(ctx, p)
	must(t, e)
	v, e := vm.GetProperty(ctx, obj, "x")
	want(t, v, e, php.Int(2))
	must(t, vm.SetProperty(ctx, obj, "x", php.Int(12)))
	v, e = vm.GetProperty(ctx, obj, "x")
	want(t, v, e, php.Int(12))
	for _, k := range []string{"x", "y", "id"} {
		if e := vm.SetProperty(ctx, obj, k, php.String("30")); e == nil {
			t.Fatal("write allowed", k)
		}
	}
	if _, e = vm.GetProperty(ctx, obj, "y"); e == nil {
		t.Fatal("private read allowed")
	}
	must(t, vm.Reset())
	if _, ok := vm.Get("obj"); ok {
		t.Fatal("retained global")
	}
	if _, e = vm.GetProperty(ctx, obj, "x"); e == nil {
		t.Fatal("used stale handle")
	}
	v, e = vm.Call(ctx, "id", php.Int(42))
	want(t, v, e, php.Int(42))
	_, e = vm.Run(ctx, p)
	must(t, e)
}
func TestStaticsAndSnapshot(t *testing.T) {
	vm := php.New()
	v, e := vm.Eval(ctx, `function counter(){return function(){static $i=0;return ++$i;};}
 $x=counter();$y=counter();return [$x(),$x(),$y(),$x()]===[1,2,1,3];`)
	want(t, v, e, php.Bool(true))
	v, e = vm.Eval(ctx, `static $counter=2;return ++$counter;`)
	want(t, v, e, php.Int(3))
	if n, ok := vm.Get("counter"); !ok || n.Int() != 3 {
		t.Fatal(n)
	}
}
func TestDynamicHostNames(t *testing.T) {
	vm := php.New()
	must(t, vm.Bind("Company\\add", func(a, b int) int { return a + b }))
	must(t, vm.Define("Company\\K", 9))
	v, e := vm.Eval(ctx, `namespace Client; use function Company\add as plus; use const Company\K; return plus(2,K);`)
	want(t, v, e, php.Int(11))
}

func TestIntegerSort(t *testing.T) {
	for _, n := range []int{0, 1, 16, 31, 32, 33, 900, 2049} {
		input := make([]int64, n)
		for i := range input {
			input[i] = int64((i*37)%83 - 40)
		}
		if n > 10 {
			input[2] = math.MinInt64
			input[7] = math.MaxInt64
		}
		vm := php.New()
		must(t, vm.Set("input", input))
		v, e := vm.Eval(ctx, `$a=$input;sort($a);$b=$input;rsort($b);return [$a,$b,$input];`)
		must(t, e)
		asc, _ := v.Lookup(php.Int(0))
		desc, _ := v.Lookup(php.Int(1))
		original, _ := v.Lookup(php.Int(2))
		if asc.Len() != n || desc.Len() != n {
			t.Fatal("lost values")
		}
		for i, p := range asc.Pairs() {
			other, ok := desc.Lookup(php.Int(int64(n - 1 - i)))
			old, _ := original.Lookup(p.Key)
			if !ok || other != p.Value || old.Int() != input[i] || p.Key != php.Int(int64(i)) {
				t.Fatal("bad sort", n, i)
			}
			if i > 0 {
				prev, _ := asc.Lookup(php.Int(int64(i - 1)))
				if prev.Int() > p.Value.Int() {
					t.Fatal("not sorted")
				}
			}
		}
	}
}
func TestLargeStringBudget(t *testing.T) {
	vm := php.New(php.WithLimits(php.Limits{MaxSteps: 256}))
	must(t, vm.Set("long", strings.Repeat("1", 1<<18)))
	_, e := vm.Eval(ctx, "return $long + 2;")
	if !errors.Is(e, php.ErrLimit) {
		t.Fatal(e)
	}
}
