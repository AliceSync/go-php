package php_test

import (
	"errors"
	"testing"

	php "github.com/AliceSync/go-php"
)

func TestRunLimitRetainedArrays(t *testing.T) {
	narrow := limitedContext(t, nil, php.Limits{MaxArray: 2})
	for _, tc := range []struct{ name, setup, read string }{
		{"object", `class Box { public $rows; } $b=new Box; $b->rows=[1,2,3];`, `return count($b->rows);`},
		{"nestedObject", `class Box { public $rows; } $a=[new Box]; $a[0]->rows=[1,2,3];`, `return count($a[0]->rows);`},
		{"staticProperty", `class Box { public static $rows=[1,2,3]; } count(Box::$rows);`, `return count(Box::$rows);`},
		{"staticLocal", `function f(){static $a=[1,2,3]; return count($a);} f();`, `return f();`},
		{"closureStatic", `$f=function(){static $a=[1,2,3]; return count($a);}; $f();`, `return $f();`},
		{"capturedReference", `function make(){$a=[1,2,3]; return function() use (&$a){return count($a);};} $f=make();`, `return $f();`},
		{"autoload", `function setup(){$a=[1,2,3]; spl_autoload_register(function($n) use ($a){global $size; $size=count($a);});} setup();`, `class_exists('Missing'); return $size;`},
		{"generatorReturn", `function rows(){yield 1; return [1,2,3];} $g=rows(); $g->current(); $g->next();`, `return count($g->getReturn());`},
		{"enumCached", `enum E { case A; case B; case C; } E::cases();`, `return count(E::cases());`},
		{"enumDeferred", `enum E { case A; case B; case C; } E::A;`, `return count(E::cases());`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			vm := php.New()
			_, err := vm.Eval(nil, tc.setup)
			must(t, err)
			_, err = vm.Eval(narrow, tc.read)
			assertLimit(t, err, php.LimitArray, 2, false)
			last, err := vm.LastError()
			must(t, err)
			assertLimit(t, last, php.LimitArray, 2, false)
			v, err := vm.Eval(nil, tc.read)
			want(t, v, err, php.Int(3))
		})
	}
}

// Only Go retains these handles between calls. Checking globals alone cannot
// detect the array when the handle crosses back into PHP.
func TestRunLimitHostHandles(t *testing.T) {
	narrow := limitedContext(t, nil, php.Limits{MaxArray: 2})
	vm := php.New()
	box, err := vm.Eval(nil, `
		class Box {
			public $rows;
			function __construct(){ $this->rows=[1,2,3]; }
			function size(){ return count($this->rows); }
		}
		function size($b){ return $b->size(); }
		return new Box;`)
	must(t, err)
	must(t, vm.Register("load_box", func(*php.Call, []php.Value) (php.Value, error) { return box, nil }))
	for name, read := range map[string]func() (php.Value, error){
		"property": func() (php.Value, error) { return vm.GetProperty(narrow, box, "rows") },
		"method":   func() (php.Value, error) { return vm.CallMethod(narrow, box, "size") },
		"argument": func() (php.Value, error) { return vm.Call(narrow, "size", box) },
		"callback": func() (php.Value, error) { return vm.Eval(narrow, `return load_box()->size();`) },
	} {
		t.Run(name, func(t *testing.T) {
			_, err := read()
			assertLimit(t, err, php.LimitArray, 2, false)
		})
	}
	v, err := vm.CallMethod(nil, box, "size")
	want(t, v, err, php.Int(3))

	fn, err := vm.Eval(nil, `function make(){$a=[1,2,3]; return fn()=>count($a);} return make();`)
	must(t, err)
	_, err = vm.Invoke(narrow, fn)
	assertLimit(t, err, php.LimitArray, 2, false)
	v, err = vm.Invoke(nil, fn)
	want(t, v, err, php.Int(3))
}

func TestRunLimitSuspendedArrays(t *testing.T) {
	narrow := limitedContext(t, nil, php.Limits{MaxArray: 2})
	exact := limitedContext(t, nil, php.Limits{MaxArray: 3})
	mods, err := php.CompileModules(map[string]string{
		"save.php": "$hidden = [1, 2, 3];",
		"read.php": "return count($hidden);",
	})
	must(t, err)
	for name, body := range map[string]string{
		"local":             `$a=[1,2,3]; yield 1; yield count($a);`,
		"delegate":          `yield from [1,3,5];`,
		"child":             `yield from (function(){$a=[1,2,3]; yield 1; yield count($a);})();`,
		"iterator":          `foreach ([1,3,5] as $n) { yield $n; }`,
		"moduleLocal":       `require "save.php"; yield 1; $n=include "read.php"; yield $n;`,
		"exceptionPrevious": `$e=new RuntimeException("outer", 0, details()); yield 1; yield count($e->getPrevious()->rows);`,
		"delegateObject":    `yield from new RowsIterator;`,
		"captured":          `yield from (function(){ $a=[1,2,3]; return (function() use ($a){yield 1; yield count($a);})(); })();`,
	} {
		t.Run(name, func(t *testing.T) {
			vm := php.New(php.WithModules(mods))
			g, err := vm.Eval(nil, `
				class Details extends Exception {public $rows;}
				function details(){ $e=new Details("context"); $e->rows=[1,2,3]; return $e; }
				class RowsIterator implements Iterator {
					public $rows=[1,3,5]; public $i=0;
					function rewind():void { $this->i=0; }
					function valid():bool { return $this->i<3; }
					function current():mixed { return $this->rows[$this->i]; }
					function key():mixed { return $this->i; }
					function next():void { $this->i++; }
				}
				function rows(){`+body+`} return rows();`)
			must(t, err)
			_, v, ok, err := vm.Next(nil, g)
			want(t, v, err, php.Int(1))
			if !ok {
				t.Fatal("missing first yield")
			}
			_, _, _, err = vm.Next(narrow, g)
			assertLimit(t, err, php.LimitArray, 2, false)
			// Rejection must leave the suspended cursor at the same yield.
			_, v, ok, err = vm.Next(exact, g)
			want(t, v, err, php.Int(3))
			if !ok {
				t.Fatal("missing second yield")
			}
		})
	}
}

func TestRunLimitSharedCycle(t *testing.T) {
	vm := php.New()
	_, err := vm.Eval(nil, `class Node {public $next; public $rows;}
		$n=new Node; $n->next=$n; $n->rows=[1,2]; $nodes=[$n,$n];`)
	must(t, err)
	narrow := limitedContext(t, nil, php.Limits{MaxArray: 2})
	const read = `return count($nodes[1]->next->rows);`
	v, err := vm.Eval(narrow, read)
	want(t, v, err, php.Int(2))
	_, err = vm.Eval(nil, `$n->rows[] = 3;`)
	must(t, err)
	_, err = vm.Eval(narrow, read)
	assertLimit(t, err, php.LimitArray, 2, false)
	v, err = vm.Eval(nil, read)
	want(t, v, err, php.Int(3))
}

func TestRunLimitArrayScanBudget(t *testing.T) {
	vm := php.New()
	_, err := vm.Eval(nil, `class Node {public $next; public $rows;}
		$root=new Node; $tail=$root;
		for ($i=0;$i<600;$i++) { $tail->next=new Node; $tail=$tail->next; }
		$tail->rows=[1,2]; $tail->next=$root; unset($tail);`)
	must(t, err)
	for _, tc := range []struct {
		kind php.LimitKind
		l    php.Limits
	}{
		{php.LimitSteps, php.Limits{MaxArray: 2, MaxSteps: 64}},
		{php.LimitMemory, php.Limits{MaxArray: 2, MaxMemory: 64}},
	} {
		_, err = vm.Eval(limitedContext(t, nil, tc.l), `$started=1;`)
		assertLimit(t, err, tc.kind, 64, false)
		if _, ok := vm.Get("started"); ok {
			t.Fatal("script ran after a rejected scan")
		}
	}
	v, err := vm.Eval(limitedContext(t, nil, php.Limits{MaxArray: 2}), `return 1;`)
	want(t, v, err, php.Int(1))
}

// A suspended finally can hold a pending exception or a return value.
// Rejected operations must not deliver another error or start cleanup.
func TestRunLimitPendingFinally(t *testing.T) {
	narrow := limitedContext(t, nil, php.Limits{MaxArray: 2})
	exact := limitedContext(t, nil, php.Limits{MaxArray: 3})
	for name, action := range map[string]string{
		"throw":  `throw details();`,
		"return": `return [1,2,3];`,
	} {
		t.Run(name, func(t *testing.T) {
			vm := php.New()
			g, err := vm.Eval(nil, `
				class Details extends Exception {public $rows;}
				function details(){ $e=new Details("original"); $e->rows=[1,2,3]; return $e; }
				function rows(){
					try { `+action+` }
					finally { yield 1; global $finished; $finished=1; }
				}
				return rows();`)
			must(t, err)
			_, v, ok, err := vm.Next(nil, g)
			want(t, v, err, php.Int(1))
			if !ok {
				t.Fatal("missing yield")
			}
			_, _, _, err = vm.Next(narrow, g)
			assertLimit(t, err, php.LimitArray, 2, false)
			_, _, _, err = vm.ThrowInto(narrow, g, errors.New("replacement"))
			assertLimit(t, err, php.LimitArray, 2, false)
			assertLimit(t, vm.CloseGenerator(narrow, g), php.LimitArray, 2, false)
			if _, ok := vm.Get("finished"); ok {
				t.Fatal("rejected operation resumed finally")
			}
			_, _, ok, err = vm.Next(exact, g)
			if ok {
				t.Fatal("unexpected extra yield")
			}
			if name == "throw" {
				var e *php.Error
				if !errors.Is(err, php.ErrorKind("Details")) || !errors.As(err, &e) || e.Message != "original" {
					t.Fatal("pending exception changed", err)
				}
			} else {
				must(t, err)
				v, err = vm.CallMethod(exact, g, "getReturn")
				must(t, err)
				if v.Len() != 3 {
					t.Fatal("pending return value changed", v)
				}
			}
			if v, ok := vm.Get("finished"); !ok || v != php.Int(1) {
				t.Fatal("finally did not finish")
			}
		})
	}
}

// A narrowed run must account for nested constants even if the next
// script never reads them. The failed scan counts as a request attempt.
func TestRunLimitConstantAfterRejection(t *testing.T) {
	vm := php.New(php.WithLimits(php.Limits{MaxArray: 9}))
	must(t, vm.Define("ROWS", [][]int{{1, 2, 3}}))
	req := newRequest(t, php.RequestLimits{MaxExecutions: 2, MaxSteps: 500})
	narrow := limitedContext(t, req.Context(), php.Limits{MaxArray: 2})
	exact := limitedContext(t, req.Context(), php.Limits{MaxArray: 3})
	_, err := vm.Eval(narrow, "$started=1;")
	assertLimit(t, err, php.LimitArray, 2, false)
	if _, ok := vm.Get("started"); ok {
		t.Fatal("failed scan ran script")
	}
	if s := req.Stats(); s.Executions != 1 || s.Steps == 0 || s.MemoryCharged == 0 {
		t.Fatal(s)
	}
	v, err := vm.Eval(exact, "return count(ROWS[0]);")
	want(t, v, err, php.Int(3))
	_, err = vm.Eval(exact, "return 1;")
	assertLimit(t, err, php.LimitExecutions, 2, true)
	if limits, err := vm.Limits(); err != nil || limits.MaxArray != 9 {
		t.Fatal(limits, err)
	}
	must(t, vm.ResetForReuse())
	v, err = vm.Eval(limitedContext(t, nil, php.Limits{MaxArray: 2}), "return 42;")
	want(t, v, err, php.Int(42))
}
