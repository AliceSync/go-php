package php_test

import (
	"context"
	"errors"
	php "github.com/AliceSync/go-php"
	"strings"
	"testing"
	"testing/fstest"
	"time"
)

func TestModules(t *testing.T) {
	files := map[string]string{
		"app/main.php": `<?php
  $n=2;
  $first=require __DIR__.'/inc.php';
  $skip=require_once '././inc.php';
  $skip2=require_one(__DIR__.'/inc.php');
  $again=require 'app/inc.php';
  $default=require_once '../empty.php';
  require_once '../cycle.php';
  return [$n,$first,$skip,$skip2,$again,$default,$seen,$path] ===
         [8,5,true,true,8,1,1,'app/inc.php'];`,
		"app/inc.php": `$n+=3; $path=__FILE__; return $n;`,
		"empty.php":   `$unused=1;`,
		"cycle.php":   `$seen=($seen??0)+1; require_once __FILE__;`,
	}
	m, e := php.CompileModules(files)
	must(t, e)
	files["app/inc.php"] = "throw new Error();"
	vm := php.New(php.WithModules(m))
	for i := 0; i < 2; i++ {
		v, e := vm.RunFile(ctx, "app/main.php")
		want(t, v, e, php.Bool(true))
		stats, e := vm.LastStats()
		must(t, e)
		if stats.ModulesLoaded != 5 || stats.PeakDepth != 2 || stats.Steps == 0 || stats.MemoryCharged == 0 {
			t.Fatal(stats)
		}
		must(t, vm.Reset())
	}
}
func TestRequireScope(t *testing.T) {
	m, e := php.CompileModules(map[string]string{
		"lib/load.php":   `$a+=10; $created=20; $tmp=30;require "./nested.php";unset($drop);$alias=&$a;$alias++;return $a;`,
		"lib/nested.php": `$created+=$tmp; $a+=$this->n;`,
		"lib/global.php": `function moduleFunc(int $a){return $a+7;} class Inside {const X=3;}`,
		"lib/error.php":  "<?php\nreturn 1/0;",
		"lib/null.php":   "return;",
	})
	must(t, e)
	vm := php.New(php.WithModules(m))
	v, e := vm.Eval(ctx, `
 class C{private $n=4;function f($a){$drop=true;$r=require 'lib/load.php';return [$a,$created,isset($drop),$r,$alias];}}
 $a=1; $x=(new C)->f(5);require_once "lib/global.php";
 $z=require "lib/null.php";
 return [$x,$a,isset($created),moduleFunc(Inside::X),$z] === [[20,50,false,20,20],1,false,10,null];`)
	want(t, v, e, php.Bool(true))
	_, e = vm.Eval(ctx, `require 'lib/error.php';`)
	var pe *php.Error
	if !errors.As(e, &pe) || pe.Line != 2 || pe.File != "lib/error.php" {
		t.Fatal(e)
	}
}
func TestFSBoundary(t *testing.T) {
	fsys := fstest.MapFS{"ok.php": {Data: []byte("return 17;")}, "secret.php": {Data: []byte("return 42;")}}
	m, e := php.CompileFS(fsys, "ok.php")
	must(t, e)
	delete(fsys, "ok.php")
	vm := php.New(php.WithModules(m))
	v, e := vm.Eval(ctx, `return require("ok.php");`)
	want(t, v, e, php.Int(17))
	for _, name := range []string{"secret.php", "../ok.php", "/ok.php", "file://ok.php", "https://example.test", "php://input", "ok.php\x00", "..\\ok.php", "C:\\ok.php", "."} {
		must(t, vm.Set("n", name))
		if _, e := vm.Eval(ctx, `return require $n;`); e == nil {
			t.Fatal("accepted", name)
		}
		if _, e := php.CompileModules(map[string]string{name: "return 1;"}); e == nil && name != "secret.php" {
			t.Fatal("registered", name)
		}
	}
	if _, e := php.New().Eval(ctx, `require 'ok.php';`); e == nil {
		t.Fatal("implicit filesystem")
	}
	if _, e := php.CompileFS(fsys, "secret.php", "secret.php"); e == nil {
		t.Fatal("duplicate name")
	}
	if _, e := php.CompileFS(fstest.MapFS{"huge": {Data: []byte(strings.Repeat("x", 1<<20+1))}}, "huge"); !errors.Is(e, php.ErrLimit) {
		t.Fatal(e)
	}
	if _, e := php.CompileModules(map[string]string{"bad.php": "return +;"}); e == nil {
		t.Fatal("bad program")
	}
}
func TestModuleLimits(t *testing.T) {
	m, e := php.CompileModules(map[string]string{"recursive": `require "recursive";`, "busy": `while(true){}`, "exit": `return 1;`})
	must(t, e)
	vm := php.New(php.WithModules(m), php.WithLimits(php.Limits{MaxDepth: 5, MaxSteps: 1000}))
	for _, name := range []string{"recursive", "busy"} {
		_, e = vm.RunFile(ctx, name)
		if !errors.Is(e, php.ErrLimit) {
			t.Fatal(e)
		}
		s, e := vm.LastStats()
		must(t, e)
		if name == "recursive" && s.PeakDepth != 5 || name == "busy" && s.Steps != 1000 {
			t.Fatalf("%s: %+v", name, s)
		}
		v, e := vm.RunFile(ctx, "exit")
		want(t, v, e, php.Int(1))
	}
}
func TestExecutionTimeout(t *testing.T) {
	vm := php.New(php.WithLimits(php.Limits{MaxSteps: 1 << 58, Timeout: 20 * time.Millisecond}))
	must(t, vm.Bind("waitctx", func(ctx context.Context) error { <-ctx.Done(); return ctx.Err() }))
	for _, s := range []string{`try{while(true){}}catch(Throwable $e){return 1;}`, `waitctx();`} {
		start := time.Now()
		_, e := vm.Eval(ctx, s)
		if !errors.Is(e, context.DeadlineExceeded) || time.Since(start) > 2*time.Second {
			t.Fatalf("%v, %s", e, time.Since(start))
		}
		v, e := vm.Eval(ctx, "return 42;")
		want(t, v, e, php.Int(42))
	}
	short, cancel := context.WithTimeout(ctx, time.Millisecond)
	defer cancel()
	_, e := php.New(php.WithTimeout(time.Second)).Eval(short, `for(;;){}`)
	if !errors.Is(e, context.DeadlineExceeded) {
		t.Fatal(e)
	}
}

func TestModuleExactAndRelativePaths(t *testing.T) {
	m, err := php.CompileModules(map[string]string{
		"sub/main.php":     `$a=require './example0.php';$b=require_once 'sub/example0.php';return $a===42 && $b===true;`,
		"sub/example0.php": "return 42;",
		"example0.php":     "return 99;",
	})
	must(t, err)
	vm := php.New(php.WithModules(m))
	v, err := vm.RunFile(ctx, "sub/main.php")
	want(t, v, err, php.Bool(true))
	for _, name := range []string{"bad\x00/../example0.php", "bad:/../example0.php", "bad\\/../example0.php"} {
		must(t, vm.SetValue("path", php.String(name)))
		if _, err := vm.Eval(ctx, `return require $path;`); err == nil || !strings.Contains(err.Error(), "invalid require path") {
			t.Fatalf("%q accepted or wrong error: %v", name, err)
		}
	}
}
