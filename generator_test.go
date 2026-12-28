package php_test

import (
	"bytes"
	"context"
	"errors"
	"testing"
	"time"

	php "github.com/AliceSync/go-php"
)

func TestGeneratorHostStream(t *testing.T) {
	var buf bytes.Buffer
	vm := php.New(php.WithOutput(&buf))
	g, err := vm.Eval(ctx, `function stream(int $n): Generator {
  echo 'start';
  try{for($i=0;$i<$n;$i++){yield $i+10=>$i*2;}return $n;}
  finally{echo 'done';}
 }return stream(1000000000);`)
	must(t, err)
	if g.ClassName() != "Generator" || buf.Len() != 0 {
		t.Fatal("body started before iteration")
	}
	for i := int64(0); i < 10000; i++ {
		k, v, ok, e := vm.Next(ctx, g)
		must(t, e)
		if !ok || k != php.Int(10+i) || v != php.Int(i*2) {
			t.Fatalf("at %d %v %v %v", i, k, v, ok)
		}
	}
	if buf.String() != "start" {
		t.Fatal(buf.String())
	}
	must(t, vm.CloseGenerator(ctx, g))
	must(t, vm.CloseGenerator(ctx, g))
	if buf.String() != "startdone" {
		t.Fatal(buf.String())
	}
	if _, _, ok, e := vm.Next(ctx, g); ok || e != nil {
		t.Fatal(ok, e)
	}
	if _, e := vm.CallMethod(ctx, g, "getReturn"); e == nil {
		t.Fatal("closed generator had a return value")
	}
	g, err = vm.Call(ctx, "stream", php.Int(0))
	must(t, err)
	if _, _, ok, e := vm.Next(ctx, g); ok || e != nil {
		t.Fatal(ok, e)
	}
	v, err := vm.CallMethod(ctx, g, "getReturn")
	want(t, v, err, php.Int(0))
	g, err = vm.Call(ctx, "stream", php.Int(1))
	must(t, err)
	must(t, vm.CloseGenerator(ctx, g))
	if buf.String() != "startdonestartdone" {
		t.Fatal(buf.String())
	}
	if _, _, _, e := vm.Next(ctx, php.Int(1)); e == nil {
		t.Fatal("accepted non-generator")
	}
}
func TestGeneratorDelegationAndClose(t *testing.T) {
	vm := php.New()
	g, e := vm.Eval(ctx, `$log='';function child(){global $log;try{yield 1;}finally{$log.='c';}}
 function parentStream(){global $log;try{try{yield from child();}finally{$log.='i';}}finally{$log.='o';}}return parentStream();`)
	must(t, e)
	_, v, ok, e := vm.Next(ctx, g)
	want(t, v, e, php.Int(1))
	if !ok {
		t.Fatal("no first yield")
	}
	must(t, vm.CloseGenerator(ctx, g))
	log, _ := vm.Get("log")
	if log.String() != "cio" {
		t.Fatal(log)
	}
	g, e = vm.Eval(ctx, `function errStream(){try{yield 1;}finally{throw new Exception("cleanup");}}return errStream();`)
	must(t, e)
	_, _, _, e = vm.Next(ctx, g)
	must(t, e)
	if e := vm.CloseGenerator(ctx, g); e == nil {
		t.Fatal("silent cleanup failure")
	}
}
func TestGeneratorLimits(t *testing.T) {
	vm := php.New(php.WithLimits(php.Limits{MaxDepth: 8, MaxSteps: 1000}))
	for _, src := range []string{
		`function rec(){yield from rec();}return rec();`,
		`function spin(){try{for(;;){}}catch(Throwable){yield 1;}}return spin();`,
	} {
		g, e := vm.Eval(ctx, src)
		must(t, e)
		if _, _, _, e = vm.Next(ctx, g); !errors.Is(e, php.ErrLimit) {
			t.Fatalf("limit escaped: %v", e)
		}
		s, e := vm.LastStats()
		must(t, e)
		if s.PeakDepth != 8 && s.Steps != 1000 {
			t.Fatal(s)
		}
		if _, _, ok, e := vm.Next(ctx, g); e != nil || ok {
			t.Fatalf("failed generator remained live %v, %v", ok, e)
		}
	}
	_, e := vm.Eval(ctx, `function forever(){while(true)yield 1;}foreach(forever() as $v){}`)
	if !errors.Is(e, php.ErrLimit) {
		t.Fatal(e)
	}
	v, e := vm.Eval(ctx, "return 3;")
	want(t, v, e, php.Int(3))
	vm = php.New(php.WithLimits(php.Limits{Timeout: 30 * time.Millisecond, MaxSteps: 1 << 60}))
	g, e := vm.Eval(ctx, `function timeout(){yield 7;while(true){}}return timeout();`)
	must(t, e)
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, _, _, e = vm.Next(canceled, g); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
	_, v, _, e = vm.Next(ctx, g)
	want(t, v, e, php.Int(7))
	if _, _, _, e = vm.Next(ctx, g); !errors.Is(e, context.DeadlineExceeded) {
		t.Fatal(e)
	}
}
func TestGeneratorContextAndFiles(t *testing.T) {
	type label struct{}
	vm := php.New()
	m, e := php.CompileModules(map[string]string{
		"dir/types.php": `function task($n){$x=1;require "./lib.php";yield $x;yield contextID();return $n;}`,
		"dir/lib.php":   `$x+=$n;`,
	})
	must(t, e)
	vm = php.New(php.WithModules(m))
	must(t, vm.Bind("contextID", func(c context.Context) int { return c.Value(label{}).(int) }))
	_, e = vm.RunFile(ctx, "dir/types.php")
	must(t, e)
	g, e := vm.Call(context.WithValue(ctx, label{}, 1), "task", php.Int(4))
	must(t, e)
	_, v, _, e := vm.Next(ctx, g)
	want(t, v, e, php.Int(5))
	_, v, _, e = vm.Next(context.WithValue(ctx, label{}, 6), g)
	want(t, v, e, php.Int(6))
	if _, _, ok, e := vm.Next(ctx, g); ok || e != nil {
		t.Fatal(ok, e)
	}
	v, e = vm.CallMethod(ctx, g, "getReturn")
	want(t, v, e, php.Int(4))
}
func TestInvalidEnumAndGenerator(t *testing.T) {
	for _, src := range []string{
		`yield 1;`, `function f():int{yield 3;}`, `function f($x=yield 1){}`,
		`enum X:bool{case A=true;}`, `enum X:string{case A;}`, `enum X{case A=1;}`,
		`enum X{public $p;}`, `enum X{case A;case A;}`, `enum X{function cases(){}}`,
		`enum X{function __construct(){}}`, `enum X:int{case A='str';}return X::A;`, `enum X{case A;}class Y extends X{}`,
		`class X implements UnitEnum{}`, `enum X{case A;}$a=X::A;$a->name='B';`,
		`enum X{case A;}$a=X::A;$p=&$a->name;`,
	} {
		_, e := php.New().Eval(ctx, src)
		var pe *php.Error
		if !errors.As(e, &pe) || pe.Kind == "InternalError" {
			t.Errorf("%s: %v", src, e)
		}
	}
}
func TestEnumHost(t *testing.T) {
	vm := php.New()
	a, e := vm.Eval(ctx, `enum Status:string{case Active='a';case Inactive='i';}return Status::Active;`)
	must(t, e)
	b, e := vm.Eval(ctx, `return Status::from('a');`)
	want(t, b, e, a)
	v, e := vm.GetProperty(ctx, a, "value")
	want(t, v, e, php.String("a"))
	if e := vm.SetProperty(ctx, a, "value", php.String("i")); e == nil {
		t.Fatal("changed enum backing value")
	}
	if _, e = vm.NewObject(ctx, "Status"); e == nil {
		t.Fatal("instantiated enum")
	}
}

func TestCloseUnwindsAfterDelegatedException(t *testing.T) {
	vm := php.New()
	g, e := vm.Eval(ctx, `
  $log='';
  function inner(){global $log;try{yield 1;}finally{$log.='a';throw new Exception("stop");}}
  function outer(){global $log;try{yield from inner();}catch(Throwable $e){$log.='unexpected';}
   finally{$log.='b';try{throw new Exception('caught');}catch(Exception $e){$log.='c';}}}
  return outer();`)
	must(t, e)
	_, v, _, e := vm.Next(ctx, g)
	want(t, v, e, php.Int(1))
	var pe *php.Error
	if e = vm.CloseGenerator(ctx, g); !errors.As(e, &pe) || pe.Kind != "Exception" || pe.Message != "stop" {
		t.Fatal(e)
	}
	x, _ := vm.Get("log")
	if x.String() != "abc" {
		t.Fatal(x)
	}
	must(t, vm.CloseGenerator(ctx, g))
}
func TestCloseDuringFinally(t *testing.T) {
	vm := php.New()
	g, e := vm.Eval(ctx, `$log='';function closing(){global $log;try{yield 1;}finally{yield 2;$log='tail';}$log='unreachable';}return closing();`)
	must(t, e)
	for _, x := range []int64{1, 2} {
		_, v, _, e := vm.Next(ctx, g)
		want(t, v, e, php.Int(x))
	}
	must(t, vm.CloseGenerator(ctx, g))
	x, _ := vm.Get("log")
	if x.String() != "tail" {
		t.Fatal(x)
	}
}
func TestCloseNoNewYields(t *testing.T) {
	for _, s := range []string{
		`function g(){try{yield 1;}finally{yield 2;}}return g();`,
		`function g(){try{yield 1;}finally{yield from [2,3];}}return g();`,
	} {
		vm := php.New()
		g, e := vm.Eval(ctx, s)
		must(t, e)
		_, v, _, e := vm.Next(ctx, g)
		want(t, v, e, php.Int(1))
		var pe *php.Error
		if e = vm.CloseGenerator(ctx, g); !errors.As(e, &pe) || pe.Kind != "Error" {
			t.Fatal(e)
		}
	}
}
func TestCloseFatalBudget(t *testing.T) {
	vm := php.New(php.WithLimits(php.Limits{MaxSteps: 100}))
	g, e := vm.Eval(ctx, `function child(){try{yield 1;}finally{while(true){}}}
 function parentGen(){try{yield from child();}catch(Throwable $e){return 9;}}
 return parentGen();`)
	must(t, e)
	_, _, _, e = vm.Next(ctx, g)
	must(t, e)
	if e = vm.CloseGenerator(ctx, g); !errors.Is(e, php.ErrLimit) {
		t.Fatal(e)
	}
	v, e := vm.Eval(ctx, "return 1;")
	want(t, v, e, php.Int(1))
}
