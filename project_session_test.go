package php

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"testing"
	"testing/fstest"
)

// Force collections between successful and exceptional sessions. Check
// reachable state directly instead of relying on a platform-specific RSS.
func TestProjectSessionGC(t *testing.T) {
	files := map[string]string{
		"main.php": `
 if (count(spl_autoload_functions())!==0) throw new Exception('stale queue');
 $token=new stdClass;
 spl_autoload_register(function($name) use ($token) {
  if ($name==='Plugin') require_once 'plugin.php';
 });
 $result=Plugin::value();
 if($input) throw new RuntimeException('failed',89,new Exception('cause'));
 return $result;`,
	}
	for i := 0; i < 48; i++ {
		parent := ""
		if i != 0 {
			parent = fmt.Sprintf(" extends Rule%d", i-1)
		}
		files[fmt.Sprintf("r%d.php", i)] = fmt.Sprintf("class Rule%d%s {}", i, parent)
	}
	m, e := CompileModules(files)
	if e != nil {
		t.Fatal(e)
	}
	p, e := m.Prepare(nil)
	if e != nil {
		t.Fatal(e)
	}
	mount := fstest.MapFS{"plugin.php": {Data: []byte(`class Plugin extends Rule47 {public static function value(){static $n=0;return ++$n;}}`)}}
	vm := New(WithProject(p), WithFS(mount))
	var first *Error
	for i := 0; i < 128; i++ {
		if err := vm.Set("input", i%2 == 0); err != nil {
			t.Fatal(err)
		}
		v, err := vm.RunFile(nil, "main.php")
		if i%2 == 0 {
			if !errors.Is(err, ErrorKind("RuntimeException")) {
				t.Fatal(i, err)
			}
			if i == 0 {
				if !errors.As(err, &first) || first.Previous == nil {
					t.Fatal(err)
				}
			}
		} else if err != nil || v != Int(1) {
			t.Fatal(i, v, err)
		}
		if len(vm.classes) != 49 || len(vm.included) != 50 || len(vm.fsys.files) != 1 || len(vm.loaders) != 1 {
			t.Fatal("incomplete session")
		}
		if err := vm.ResetForReuse(); err != nil {
			t.Fatal(err)
		}
		if len(vm.classes)+len(vm.included)+len(vm.statics) != 0 || vm.loaders != nil || vm.fsys.files != nil || vm.fsys.bytes != 0 || vm.state.active != nil || vm.state.current != nil || vm.state.loading != nil || vm.state.linking != nil {
			t.Fatal("retained session")
		}
		if i%32 == 31 {
			runtime.GC()
		}
	}
	if first.Code != 89 || first.Previous.Message != "cause" || !first.thrown.IsNull() || !first.Previous.thrown.IsNull() {
		t.Fatal("invalid Go exception snapshot")
	}
	for i := 0; i < 1025; i++ {
		name := fmt.Sprint(i)
		vm.included[name] = true
		vm.classes[name] = new(class)
	}
	if err := vm.ResetForReuse(); err != nil || vm.included != nil || vm.classes != nil {
		t.Fatal("unbounded reuse", err)
	}
}

func TestProjectExpiredDeadline(t *testing.T) {
	ctx := expiredDeadline{context.Background()}
	if _, e := CompileProject(ctx, fstest.MapFS{}); !errors.Is(e, context.DeadlineExceeded) {
		t.Fatal(e)
	}
	if _, e := new(Modules).Prepare(ctx); !errors.Is(e, context.DeadlineExceeded) {
		t.Fatal(e)
	}
	if _, e := (OpcodeCipher{}).OpenModules(ctx, nil, nil); !errors.Is(e, context.DeadlineExceeded) {
		t.Fatal(e)
	}
}
