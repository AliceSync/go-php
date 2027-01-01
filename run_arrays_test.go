package php_test

import (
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
	for name, body := range map[string]string{
		"local":    `$a=[1,2,3]; yield 1; yield count($a);`,
		"delegate": `yield from [1,3,5];`,
		"child":    `yield from (function(){$a=[1,2,3]; yield 1; yield count($a);})();`,
		"iterator": `foreach ([1,3,5] as $n) { yield $n; }`,
	} {
		t.Run(name, func(t *testing.T) {
			vm := php.New()
			g, err := vm.Eval(nil, `function rows(){`+body+`} return rows();`)
			must(t, err)
			_, v, ok, err := vm.Next(nil, g)
			want(t, v, err, php.Int(1))
			if !ok {
				t.Fatal("missing first yield")
			}
			_, _, _, err = vm.Next(narrow, g)
			assertLimit(t, err, php.LimitArray, 2, false)
			// Rejection must leave the suspended cursor at the same yield.
			_, v, ok, err = vm.Next(nil, g)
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
