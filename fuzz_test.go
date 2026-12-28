package php_test

import (
	"context"
	"errors"
	"testing"

	php "github.com/AliceSync/go-php"
)

// Only the pure Go interpreter runs fuzz input. No PHP CLI or host functions.
func FuzzEval(f *testing.F) {
	for _, s := range []string{
		"function gen(){yield from [1,2];yield 7;} foreach(gen() as $k=>$v)echo $v;",
		"function g(){try{yield 1;}finally{yield 2;}} $g=g();$g->next();",
		"enum State:int{case A=1;case B=2;}return State::from(1)->name;",
		"require_once 'test.php';", "require_one '__no.php';",
		"$a=[];for($i=0;$i<32;$i++)$a[]=$i;rsort($a);return $a;",
		"", "1+2;", "return match(1){1=>'a'};", "$a=[]; $a[]=$a; return $a;",
		"function f(&$v){++$v;} f($a);", "class X{ public $x; } $x = new X; $x->x=$x;",
		"$x=0; while($x<5) { $x++; }", "try { throw new Error('foo'); } catch (Throwable $t) { echo $t->getMessage(); }",
		"foreach([1,2] as $x)echo $x;", "usort($x,fn($x,$y)=>$x<=>$y);",
		"<?php echo \"{$s['key']}\"; ?>", "return 1e30;", "return <<<TXT\nfoo\nTXT;",
		"return [1=>2, ...[3]];", "return $x?->f() ?? 1;", "return \"\\x20\";",
	} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, src string) {
		if len(src) > 4096 {
			return
		}
		vm := php.New(php.WithLimits(php.Limits{MaxSteps: 10000, MaxDepth: 16, MaxOutput: 1024, MaxMemory: 1 << 18, MaxArray: 256}))
		_, err := vm.Eval(context.Background(), src)
		var e *php.Error
		if errors.As(err, &e) && e.Kind == "InternalError" {
			t.Fatalf("internal failure: %v", err)
		}
	})
}

// FuzzGeneratorTransitions compares the PHP generator, its active delegate
// and its cleanup with a small independent Go state machine.
func FuzzGeneratorTransitions(f *testing.F) {
	p, e := php.Compile(`$closed=0;
 function source(){
  global $closed;
  $n=0;
  try {
   while($n<64) {
    try { $delta=yield $n=>$n*3; }
    catch(Exception $e){ $delta=2; }
    $n+=($delta??1);
   }
   return $n;
  } finally { $closed++; }
 }
 function wrap(){return yield from source();}
 return wrap();`)
	if e != nil {
		f.Fatal(e)
	}
	f.Add([]byte{})
	f.Add([]byte{0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10})
	f.Add([]byte{79, 79, 79, 79, 79, 79, 79, 79, 79, 79})
	f.Add(make([]byte, 70))
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	f.Fuzz(func(t *testing.T, steps []byte) {
		if len(steps) > 128 {
			return
		}
		vm := php.New(php.WithLimits(php.Limits{MaxSteps: 10000, MaxDepth: 10, MaxMemory: 1 << 20}))
		g, e := vm.Run(ctx, p)
		must(t, e)
		ex, e := vm.NewObject(ctx, "Exception")
		must(t, e)
		k, v, ok, e := vm.Next(ctx, g)
		must(t, e)
		if !ok || k != php.Int(0) || v != php.Int(0) {
			t.Fatal(k, v, ok)
		}
		n := int64(0)
		for _, b := range steps {
			switch b % 6 {
			case 0:
				n++
				k, v, ok, e = vm.Next(ctx, g)
				must(t, e)
				if ok != (n < 64) || ok && k != php.Int(n) {
					t.Fatal("next", k, n, ok)
				}
			case 1:
				inc := int64(1 + b/6%8)
				n += inc
				v, e = vm.CallMethod(ctx, g, "send", php.Int(inc))
				must(t, e)
			case 2:
				n += 2
				v, e = vm.CallMethod(ctx, g, "throw", ex)
				must(t, e)
			case 3:
				v, e = vm.CallMethod(ctx, g, "current")
				must(t, e)
			case 4:
				_, e = vm.CallMethod(ctx, g, "rewind")
				if (e == nil) != (n == 0) {
					t.Fatal("rewind", n, e)
				}
				v, e = vm.CallMethod(ctx, g, "current")
				must(t, e)
			case 5:
				if _, _, _, e = vm.Next(canceled, g); !errors.Is(e, context.Canceled) {
					t.Fatal(e)
				}
				v, e = vm.CallMethod(ctx, g, "current")
				must(t, e)
			}
			if n >= 64 {
				if !v.IsNull() {
					t.Fatal("closed value", v)
				}
				result, e := vm.CallMethod(ctx, g, "getReturn")
				want(t, result, e, php.Int(n))
				break
			}
			if v != php.Int(n*3) {
				t.Fatal("value", v, n)
			}
			k, e = vm.CallMethod(ctx, g, "key")
			want(t, k, e, php.Int(n))
			valid, e := vm.CallMethod(ctx, g, "valid")
			want(t, valid, e, php.Bool(true))
		}
		must(t, vm.CloseGenerator(ctx, g))
		must(t, vm.CloseGenerator(ctx, g))
		if x, ok := vm.Get("closed"); !ok || x != php.Int(1) {
			t.Fatal("finally", x, ok)
		}
	})
}
