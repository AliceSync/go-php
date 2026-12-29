package php_test

import (
	"context"
	"errors"
	"fmt"
	php "github.com/AliceSync/go-php"
	"io/fs"
	"strings"
	"testing"
	"testing/fstest"
)

func TestThrowFromGo(t *testing.T) {
	secret := errors.New("private connection detail")
	for _, fast := range []bool{true, false} {
		vm := php.New(php.WithOptimizations(fast))
		must(t, vm.Bind("quantity", func(n int64) error {
			if n < 1 {
				return fmt.Errorf("Go wrapper: %w", php.Throw("InvalidArgumentException", "quantity too small", 1001, secret))
			}
			return nil
		}))
		v, e := vm.Eval(ctx, `function items(){
 try {yield 1;quantity(0);}catch(InvalidArgumentException $e){
 yield $e->getCode();yield $e->getMessage();
 }finally{global $finished;$finished=true;}}
 $results=[];foreach(items() as $value)$results[]=$value;
 return $results===[1,1001,'quantity too small']&&$finished;`)
		want(t, v, e, php.Bool(true))
		_, e = vm.Eval(ctx, `try{quantity(-1);}catch(LogicException $e){throw new RuntimeException('invalid',5,$e);}`)
		var pe *php.Error
		if !errors.As(e, &pe) || pe.Code != 5 || pe.Previous == nil || pe.Previous.Code != 1001 ||
			!errors.Is(e, secret) || !errors.Is(e, php.ErrorKind("InvalidArgumentException")) || !pe.Catchable() || strings.Contains(e.Error(), "private") {
			t.Fatal(e)
		}
	}
}

func TestThrowInvalidAndHardStops(t *testing.T) {
	for _, c := range []struct {
		kind, msg string
		cause     error
	}{
		{"NotReal", "secret", nil}, {"typeerror", "secret", nil}, {"TypeError", strings.Repeat("a", 4097), nil},
		{"RuntimeException", "secret", php.ErrLimit}, {"RuntimeException", "secret", context.DeadlineExceeded}, {"RuntimeException", "secret", php.Abort(nil)},
	} {
		vm := php.New()
		must(t, vm.Register("bad", func(_ *php.Call, _ []php.Value) (php.Value, error) {
			return php.Null(), php.Throw(c.kind, c.msg, 1, c.cause)
		}))
		v, e := vm.Eval(ctx, `try {bad();}catch(Throwable $e){return $e instanceof HostError && $e->getMessage()==='Go callback failed';}`)
		if c.cause == nil {
			want(t, v, e, php.Bool(true))
			continue
		}
		var pe *php.Error
		if !errors.As(e, &pe) || pe.Catchable() || !errors.Is(e, c.cause) || strings.Contains(e.Error(), "secret") {
			t.Fatal(e)
		}
	}
}

func TestDeferredProjectDeclarations(t *testing.T) {
	m, e := php.CompileModules(map[string]string{
		"app.php": `
 spl_autoload_register(function($class) {require_once $class.'.php';});
 class Child extends Base implements Flag {use Actions;}
 return (new Child)->get();`,
		"Base.php":    `class Base{function id(){return 18;}}`,
		"Flag.php":    `interface Flag {function get();}`,
		"Actions.php": `trait Actions{function get(){return $this->id()+1;}}`,
		"other.php":   `require_once "Base.php";class Other extends Base{}return (new Other)->id();`,
	})
	must(t, e)
	raw, e := m.MarshalBinary()
	must(t, e)
	round, e := php.LoadModules(raw)
	must(t, e)
	for _, set := range []*php.Modules{m, round} {
		v, e := php.New(php.WithModules(set)).RunFile(ctx, "app.php")
		want(t, v, e, php.Int(19))
		v, e = php.New(php.WithModules(set)).RunFile(ctx, "other.php")
		want(t, v, e, php.Int(18))
		p, e := set.Prepare(ctx)
		must(t, e)
		if path, ok := p.ClassFile("child"); !ok || path != "app.php" {
			t.Fatal(path)
		}
		v, e = php.New(php.WithProject(p)).Eval(ctx, `return (new Child)->get();`)
		want(t, v, e, php.Int(19))
	}
}

func TestAutoloadFailureBoundaries(t *testing.T) {
	p := indexed(t, map[string]string{"bad.php": `class A extends Missing{}class B extends Extra{}`, "later.php": `class Extra{} $touched=true;`, "conflict.php": `class D extends Extra{}`, "obj.php": `class Loaded{}$touched=true;`})
	vm := php.New(php.WithProject(p))
	v, e := vm.Eval(ctx, `class D{}
 try{require 'bad.php';}catch(Error $e){}
 try{require 'conflict.php';}catch(Error $e){}
 return !isset($touched) && !class_exists('Extra',false);`)
	want(t, v, e, php.Bool(true))
	foreign, e := php.New().NewObject(ctx, "stdClass")
	must(t, e)
	if _, e = vm.NewObject(ctx, "Loaded", foreign); e == nil {
		t.Fatal("foreign argument")
	}
	if _, ok := vm.Get("touched"); ok {
		t.Fatal("loaded before validating host arguments")
	}
	v, e = vm.Eval(ctx, `abstract class L{abstract public static function load($name);}
 class Hidden {private function __invoke($name){}}
 $caught=0;
 try {spl_autoload_register('L::load');}catch(TypeError){$caught++;}
 try {spl_autoload_register(new Hidden);}catch(TypeError){$caught++;}
 try {class_exists(...['class'=>'L',false]);}catch(Error){$caught++;}
 return $caught;`)
	want(t, v, e, php.Int(3))
}

type panickingProjectFS struct{}

func (panickingProjectFS) Open(string) (fs.File, error) { panic("private directory") }
func TestProjectFSFailure(t *testing.T) {
	if _, e := php.CompileProject(ctx, panickingProjectFS{}); !errors.Is(e, php.ErrAborted) || strings.Contains(e.Error(), "private") {
		t.Fatal(e)
	}
}

func TestAutoloadRethrowAndHardStop(t *testing.T) {
	for _, abort := range []bool{false, true} {
		vm := php.New(php.WithFS(fstest.MapFS{"wrong.php": {Data: []byte("return +;")}}))
		must(t, vm.Register("lookup", func(c *php.Call, a []php.Value) (php.Value, error) {
			if abort {
				return php.Null(), php.Abort(fs.ErrPermission)
			}
			return c.RequireOnce("wrong.php")
		}))
		v, e := vm.Eval(ctx, `spl_autoload_register('lookup');
 try{new Unknown;}catch(ParseError $e){return $e->getFile();}finally{$ran=true;}`)
		if abort {
			if !errors.Is(e, php.ErrAborted) || !errors.Is(e, fs.ErrPermission) {
				t.Fatal(e)
			}
			if _, ok := vm.Get("ran"); ok {
				t.Fatal("hard stop ran finally")
			}
		} else {
			want(t, v, e, php.String("wrong.php"))
		}
	}
}

func TestProjectRejectFailedReads(t *testing.T) {
	files := fstest.MapFS{"a.php": {Data: []byte("return 8;")}}
	broken := moduleOpen(func(name string) (fs.File, error) {
		f, e := files.Open(name)
		if e != nil {
			return nil, e
		}
		return &sourceFile{f, f.Read, func() error { _ = f.Close(); return fs.ErrPermission }}, nil
	})
	if _, e := php.CompileFS(broken, "a.php"); !errors.Is(e, fs.ErrPermission) {
		t.Fatal(e)
	}
	if _, e := php.CompileFS(panickingProjectFS{}, "a.php"); !errors.Is(e, php.ErrAborted) {
		t.Fatal(e)
	}
	vm := php.New(php.WithFS(broken))
	v, e := vm.Eval(ctx, `try{return include 'a.php';}catch(HostError $e){return 9;}`)
	want(t, v, e, php.Int(9))
	partial := moduleOpen(func(name string) (fs.File, error) {
		f, err := files.Open(name)
		if err != nil {
			return nil, err
		}
		return &sourceFile{f, func(b []byte) (int, error) { return len(b), fs.ErrPermission }, f.Close}, nil
	})
	vm = php.New(php.WithFS(partial), php.WithLimits(php.Limits{MaxSteps: 80}))
	if _, e := vm.Eval(ctx, `try{return include 'a.php';}catch(HostError){return 1;}`); !errors.Is(e, php.ErrLimit) {
		t.Fatal(e)
	}
}

func TestCallbackSnapshotsArePrivate(t *testing.T) {
	vm := php.New()
	must(t, vm.Register("relay", func(c *php.Call, _ []php.Value) (php.Value, error) {
		v, e := c.Call("undefined_name")
		var pe *php.Error
		if errors.As(e, &pe) {
			pe.Kind = "Exception"
			pe.Message = "rewritten"
		}
		return v, e
	}))
	v, e := vm.Eval(ctx, `try {relay();}catch(Error $e){return $e->getMessage()!=='rewritten';}`)
	want(t, v, e, php.Bool(true))
}
