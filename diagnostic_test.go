package php_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	php "github.com/AliceSync/go-php"
)

func diagnosticStats(t *testing.T, vm *php.VM) php.DiagnosticStats {
	t.Helper()
	s, err := vm.LastDiagnostics()
	must(t, err)
	return s
}

func TestDiagnosticsSourceAndImage(t *testing.T) {
	p, err := php.CompileFile("secret-code.php", `<?php
class Row { public $n=null; }
function show(){return $secret;}
$x=show();
$v=$absent;
$a=['provided'=>null];
$z=$a['secret-key'];
$v=$a['provided'];
$z='s'[3];
$z=null[0];
$o=new Row;
$z=$o->secretName;
$z=$o->n;
$o->secretName=1;
$o->secretName=2;
$z=(string)$a;
$z=include_once 'secret-file.php';
return $o->secretName;`)
	must(t, err)
	b, err := p.MarshalBinary()
	must(t, err)
	loaded, err := php.LoadProgram(b)
	must(t, err)
	out, err := loaded.MarshalBinary()
	must(t, err)
	if !bytes.Equal(out, b) {
		t.Fatal("changed opcode encoding")
	}
	expected := []php.DiagnosticCategory{
		php.DiagnosticUndefinedVariable, php.DiagnosticUndefinedVariable, php.DiagnosticUndefinedKey, php.DiagnosticInvalidOffset,
		php.DiagnosticInvalidOffset, php.DiagnosticUndefinedProperty, php.DiagnosticDynamicProperty, php.DiagnosticArrayToString, php.DiagnosticMissingInclude,
	}
	for _, prog := range []*php.Program{p, loaded} {
		var got []php.DiagnosticCategory
		var line []int
		vm := php.New(php.WithDiagnostics(php.DiagnosticConfig{Observe: func(_ context.Context, d php.Diagnostic) {
			got = append(got, d.Category)
			line = append(line, d.Line)
			if d.File != "" || strings.Contains(d.Error(), "secret") {
				t.Error("unredacted diagnostic")
			}
			if (d.Level == php.DiagnosticNotice) != (d.Category == php.DiagnosticDynamicProperty) {
				t.Error("wrong level")
			}
		}}), php.WithOptimizations(true))
		v, e := vm.Run(ctx, prog)
		want(t, v, e, php.Int(2))
		if !slices.Equal(got, expected) || !slices.Equal(line, []int{3, 5, 7, 9, 10, 12, 14, 16, 17}) {
			t.Fatalf("events %v lines %v", got, line)
		}
		if s := diagnosticStats(t, vm); s != (php.DiagnosticStats{Warnings: 8, Notices: 1}) {
			t.Fatal(s)
		}
		if x, err := vm.LastError(); err != nil || x != nil {
			t.Fatal(x, err)
		}
		vm = php.New()
		v, e = vm.Run(ctx, prog)
		want(t, v, e, php.Int(2))
		if s := diagnosticStats(t, vm); s != (php.DiagnosticStats{}) {
			t.Fatal(s)
		}
	}
}

func TestDiagnosticsQuietReads(t *testing.T) {
	for _, src := range []string{
		`return !isset($x) && empty($z) && ($a??5)===5 && ($b??=4)===4;`,
		`return !isset($x,$y) && empty($x[1]->z) && ($x[0][1]??9)===9 && ($a['foo']??=4)===4;`,
		`$a=[];return !isset($a[1]) && empty($a['k']) && !isset($a['absent']->q) && ($a[2]??1)===1;`,
		`function keyname(){return 'secret';} return empty($v[keyname()]) && ($a[keyname()]??2)===2 && !isset($z->{keyname()});`,
		`$v=(object)[]; return !isset($v->missing) && empty($v->other) && ($v->other??true);`,
		`function test(){return !isset($xx) && empty($xx) && ($xx??true);} return test();`,
		`function test(){ $a=null; $b=$a; unset($a); return empty($a) && !isset($a->foo) && !isset($b); } return test();`,
		`class M{function __get($x){return 1;}} $m=new M; return $m->missing===1;`,
		`$v = new stdClass; $v->x='a'; return $v->x==='a';`,
		`$x=[null]; $y=$x[0]; return !isset($y) && empty($x[0]);`,
		`$x=null; return ($x?->missing??true) && empty($x?->missing);`,
		`return (0 ?? $missing) === 0;`,
		`return !isset($a[0],$b[$nonexistent]);`,
		`$a=[1]; return !isset($a[4]) && !isset($a['missing']['other']);`,
	} {
		p, e := php.Compile(src)
		must(t, e)
		b, e := p.MarshalBinary()
		must(t, e)
		loaded, e := php.LoadProgram(b)
		must(t, e)
		for _, pr := range []*php.Program{p, loaded} {
			vm := php.New(php.WithDiagnostics(php.DiagnosticConfig{Promote: php.DiagnosticWarning | php.DiagnosticNotice}))
			v, err := vm.Run(ctx, pr)
			if err != nil || v != php.Bool(true) || diagnosticStats(t, vm) != (php.DiagnosticStats{}) {
				t.Fatalf("%s got %v %v %+v", src, v, err, diagnosticStats(t, vm))
			}
		}
	}
	for _, src := range []string{
		`return !$absent;`,
		`return empty($absent) && !$absent;`,
		`return empty($a) && !$a && empty($y);`,
		`$x=$absent;return empty($x);`,
		`$a=[];return empty($a[$absent]);`,
		`$a=1; unset($a); return $a;`,
		`function f(){return !$x;}return f();`,
		`$x=$y; $v=$x??5; return $v;`,
	} {
		vm := php.New(php.WithDiagnostics(php.DiagnosticConfig{}))
		_, err := vm.Eval(ctx, src)
		must(t, err)
		if s := diagnosticStats(t, vm); s.Warnings != 1 {
			t.Errorf("%s: %v", src, s)
		}
	}
}

func TestDiagnosticsFiltersAndLimits(t *testing.T) {
	var events []php.Diagnostic
	cfg := php.DiagnosticConfig{
		Levels: php.DiagnosticWarning, Categories: php.DiagnosticUndefinedKey | php.DiagnosticDynamicProperty,
		Promote: php.DiagnosticWarning, IncludeFile: true, MaxEvents: 2,
		Observe: func(_ context.Context, d php.Diagnostic) { events = append(events, d) },
	}
	p, e := php.CompileFile("private.php", `class X{} $o=new X; $o->x=1; $x=$missing; $a=[]; $n=0;
for($i=0;$i<6;$i++){try{$v=$a['secret'];}catch(RuntimeException $e){$n++;}finally{$n+=2;}}
return $n;`)
	must(t, e)
	vm := php.New(php.WithDiagnostics(cfg))
	v, e := vm.Run(ctx, p)
	want(t, v, e, php.Int(18))
	s := diagnosticStats(t, vm)
	if len(events) != 2 || events[0].File != "private.php" || events[0].Level != php.DiagnosticWarning || s != (php.DiagnosticStats{Warnings: 6, Dropped: 4, Promoted: 6}) {
		t.Fatal(events, s)
	}
	b, e := json.Marshal(events)
	must(t, e)
	if bytes.Contains(b, []byte("private")) {
		t.Fatal(string(b))
	}
	var event php.Diagnostic
	last, e := vm.LastError()
	must(t, e)
	if last == nil || last.Code != int64(php.DiagnosticUndefinedKey) || !errors.As(last, &event) || event != events[0] || strings.Contains(last.Error(), "secret") {
		t.Fatal(last, event)
	}
	v, e = vm.Eval(ctx, `return 1;`)
	want(t, v, e, php.Int(1))
	if s = diagnosticStats(t, vm); s != (php.DiagnosticStats{}) {
		t.Fatal(s)
	}
	_, e = vm.Eval(ctx, `$a=[]; return $a['secret'];`)
	if !errors.As(e, &event) || event.Category != php.DiagnosticUndefinedKey || !errors.Is(e, php.ErrorKind("RuntimeException")) {
		t.Fatal(e)
	}
	must(t, vm.ResetForReuse())
	if s = diagnosticStats(t, vm); s != (php.DiagnosticStats{}) {
		t.Fatal(s)
	}
	_, e = vm.Eval(ctx, `return [1][7];`)
	if !errors.As(e, &event) {
		t.Fatal(e)
	}
	must(t, vm.Reset())
	if s = diagnosticStats(t, vm); s != (php.DiagnosticStats{}) {
		t.Fatal(s)
	}
}

func TestDiagnosticsObserverBoundary(t *testing.T) {
	type id struct{}
	secret := errors.New("private")
	var vm *php.VM
	vm = php.New(php.WithDiagnostics(php.DiagnosticConfig{Observe: func(c context.Context, d php.Diagnostic) {
		if c.Value(id{}) != 42 {
			t.Error("missing context")
		}
		if _, e := vm.LastDiagnostics(); !errors.Is(e, php.ErrBusy) {
			t.Error(e)
		}
		panic(secret)
	}}))
	_, e := vm.Eval(context.WithValue(ctx, id{}, 42), `$side=0;try{ $x=$missing; }catch(Throwable $e){ $side=1; } finally {$side=2;}`)
	if !errors.Is(e, php.ErrAborted) || !errors.Is(e, secret) || strings.Contains(e.Error(), "private") {
		t.Fatal(e)
	}
	if side, _ := vm.Get("side"); side != php.Int(0) {
		t.Fatal(side)
	}
	v, e := vm.Eval(ctx, `return 7;`)
	want(t, v, e, php.Int(7))
	c, cancel := context.WithCancel(ctx)
	defer cancel()
	vm = php.New(php.WithDiagnostics(php.DiagnosticConfig{Observe: func(context.Context, php.Diagnostic) { cancel() }}))
	_, e = vm.Eval(c, `try{return $missing;} catch(Throwable $e){return 2;}`)
	if !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
}

func TestDiagnosticsSharedOption(t *testing.T) {
	p, e := php.Compile(`for($i=0;$i<75;$i++){ $a=$b; }`)
	must(t, e)
	var notify atomic.Int64
	opt := php.WithDiagnostics(php.DiagnosticConfig{Observe: func(context.Context, php.Diagnostic) { notify.Add(1) }})
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			vm := php.New(opt)
			if _, e := vm.Run(ctx, p); e != nil {
				t.Error(e)
			}
			if s, e := vm.LastDiagnostics(); e != nil || s != (php.DiagnosticStats{Warnings: 75, Dropped: 11}) {
				t.Error(s, e)
			}
		}()
	}
	wg.Wait()
	if notify.Load() != 8*64 {
		t.Fatal(notify.Load())
	}
}

func TestDiagnosticsGeneratorAndNotice(t *testing.T) {
	var events []php.Diagnostic
	vm := php.New(php.WithDiagnostics(php.DiagnosticConfig{
		Levels: php.DiagnosticNotice, Promote: php.DiagnosticNotice,
		Observe: func(_ context.Context, d php.Diagnostic) { events = append(events, d) },
	}))
	g, e := vm.Eval(ctx, `class EmptyRow{}
function lazy(){
  $a=$missing;
  $obj=new EmptyRow;
  try{$obj->extra=2;}catch(RuntimeException $e){yield $e->getCode();}
  yield isset($obj->extra);
}
return lazy();`)
	must(t, e)
	if s := diagnosticStats(t, vm); s != (php.DiagnosticStats{}) {
		t.Fatal(s)
	}
	_, v, ok, e := vm.Next(ctx, g)
	must(t, e)
	if !ok || v != php.Int(int64(php.DiagnosticDynamicProperty)) || len(events) != 1 || events[0].Line != 5 || events[0].Level != php.DiagnosticNotice {
		t.Fatal(ok, v, events)
	}
	if s := diagnosticStats(t, vm); s != (php.DiagnosticStats{Notices: 1, Promoted: 1}) {
		t.Fatal(s)
	}
	_, v, ok, e = vm.Next(ctx, g)
	must(t, e)
	if !ok || v != php.Bool(false) {
		t.Fatal(ok, v)
	}
	if s := diagnosticStats(t, vm); s != (php.DiagnosticStats{}) {
		t.Fatal(s)
	}
	must(t, vm.CloseGenerator(ctx, g))
}

func TestDiagnosticsModuleLimitAndError(t *testing.T) {
	m, e := php.CompileModules(map[string]string{
		"entry.php": `include 'one.php'; try{require 'missing.php';}catch(Error $e){} return include 'one.php';`,
		"one.php":   `$unused=$missing; return include 'missing.php';`,
	})
	must(t, e)
	b, e := m.MarshalBinary()
	must(t, e)
	m, e = php.LoadModules(b)
	must(t, e)
	var events []php.Diagnostic
	vm := php.New(php.WithModules(m), php.WithDiagnostics(php.DiagnosticConfig{MaxEvents: 1, IncludeFile: true,
		Observe: func(_ context.Context, d php.Diagnostic) { events = append(events, d) },
	}))
	v, e := vm.RunFile(ctx, "entry.php")
	want(t, v, e, php.Bool(false))
	if s := diagnosticStats(t, vm); s != (php.DiagnosticStats{Warnings: 4, Dropped: 3}) || len(events) != 1 || events[0].File != "one.php" {
		t.Fatal(s, events)
	}
	vm = php.New(php.WithDiagnostics(php.DiagnosticConfig{Promote: php.DiagnosticWarning}), php.WithLimits(php.Limits{MaxMemory: 4096}))
	_, e = vm.Eval(ctx, `for($i=0;$i<100;$i++){try{$x=$missing;}catch(Throwable){}}`)
	if !errors.Is(e, php.ErrLimit) {
		t.Fatal(e)
	}
}

func ExampleWithDiagnostics() {
	vm := php.New(php.WithDiagnostics(php.DiagnosticConfig{
		Categories: php.DiagnosticMissingInclude,
		Observe:    func(_ context.Context, d php.Diagnostic) { fmt.Println(d.Level, d.Category, d.Line) },
	}))
	v, err := vm.Eval(context.Background(), `return include 'absent.php';`)
	fmt.Println(v.Bool(), err)
	stats, err := vm.LastDiagnostics()
	fmt.Println(stats.Warnings, err)
	// Output:
	// Warning Included file not found 1
	// false <nil>
	// 1 <nil>
}
