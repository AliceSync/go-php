package php

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
)

// A cache hit must be invisible even to cold-frame memory accounting. In
// particular, a smaller first function cannot warm a larger sibling for free.
func TestReuseColdAccounting(t *testing.T) {
	ctx := context.Background()
	compile := func(src string) *Program {
		t.Helper()
		p, err := Compile(src)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	prime := compile("function f(){ return [" + strings.Repeat("17,", 90) + "]; } return f();")
	for _, src := range []string{
		`function small(int $n): int {return $n+1;} function bigger($x){return ($x+1)*($x+2);} return bigger(small(2));`,
		`function f(int $n): int{return $n*2;} return f(5)+f(6);`,
		`function rec($n){if($n<=1)return 1;return rec($n-1)+rec($n-2);}return rec(10);`,
		`function g(){yield 42;}foreach(g() as $v){return $v;}`,
		`class A { public function m($n){ return $n+3; } } $a=new A; return $a->m(3);`,
	} {
		p := compile(src)
		for _, fast := range []bool{false, true} {
			cold := New(WithOptimizations(fast))
			want, e := cold.Run(ctx, p)
			if e != nil {
				t.Fatal(e)
			}
			wantStats := cold.last
			for _, memory := range []int64{1, 191, 192, 193, wantStats.MemoryCharged - 1, wantStats.MemoryCharged, wantStats.MemoryCharged + 1} {
				a := New(WithOptimizations(fast))
				b := New(WithOptimizations(fast))
				if _, err := b.Run(ctx, prime); err != nil {
					t.Fatal(err)
				}
				if err := b.ResetForReuse(); err != nil {
					t.Fatal(err)
				}
				a.limits.MaxMemory = memory
				b.limits.MaxMemory = memory
				va, ea := a.Run(ctx, p)
				vb, eb := b.Run(ctx, p)
				if !reflect.DeepEqual(ea, eb) || a.last != b.last || va != vb {
					t.Fatalf("memory %d, optimized %t, %s\ncold %v %+v %v\nreuse %v %+v %v", memory, fast, src, va, a.last, ea, vb, b.last, eb)
				}
				if memory == wantStats.MemoryCharged && (eb != nil || vb != want) {
					t.Fatal("exact budget", eb)
				}
				if memory < wantStats.MemoryCharged && !errors.Is(eb, ErrLimit) {
					t.Fatal("short budget", memory, eb)
				}
			}
		}
	}
}

func TestReuseStorageAndOwner(t *testing.T) {
	ctx := context.Background()
	vm := New()
	if err := vm.Bind("ready", func(n int64) int64 { return n }); err != nil {
		t.Fatal(err)
	}
	p, err := Compile(`class Box { public $x=0; } function gen(){yield 1;}
		function f(){static $n=0;return ready(++$n);}
		$v=41; $box=new Box; $g=gen(); $g->current();
		return [$box, fn()=>$v, $g, [&$v], f()];`)
	if err != nil {
		t.Fatal(err)
	}
	v, err := vm.Run(ctx, p)
	if err != nil {
		t.Fatal(err)
	}
	first := vm.scratch[0]
	if err := vm.ResetForReuse(); err != nil {
		t.Fatal(err)
	}
	if vm.cleared == nil || vm.cleared[0] != first || len(vm.scratch) != 0 || vm.last != (Stats{}) || len(vm.funcs) != 0 {
		t.Fatal("unexpected reset state")
	}
	if _, ok := vm.Get("v"); ok {
		t.Fatal("global survived")
	}
	for _, f := range vm.cleared {
		if f == nil {
			continue
		}
		empty := frame{slots: f.slots}
		if !reflect.DeepEqual(*f, empty) {
			t.Fatal("frame retained session metadata")
		}
		for _, s := range f.slots[:cap(f.slots)] {
			if s != (Value{}) {
				t.Fatal("slot retained data")
			}
		}
	}
	for i, pair := range v.Pairs()[:4] {
		if vm.Set("stale", pair.Value) == nil {
			t.Fatalf("stale handle %d", i)
		}
	}
	got, err := vm.Run(ctx, p)
	if err != nil || got.Pairs()[4].Value != Int(1) || vm.scratch[0] != first {
		t.Fatal("second session", err)
	}
	if err = vm.Reset(); err != nil || vm.scratch != nil || vm.cleared != nil || vm.funcs != nil {
		t.Fatal("full reset", err)
	}
}

func TestReuseBounds(t *testing.T) {
	vm := New()
	_, err := vm.Eval(context.Background(), "function rec($n){if ($n<1) return 42;return rec($n-1);} $r=rec(18);return ["+strings.Repeat("$r,", 300)+"];")
	if err != nil {
		t.Fatal(err)
	}
	if len(vm.scratch) < 10 || cap(vm.scratch[0].slots) <= 256 {
		t.Fatal("expected a large frame and a deep stack")
	}
	if err = vm.ResetForReuse(); err != nil {
		t.Fatal(err)
	}
	if vm.cleared[0] != nil || cap(vm.scratch) > 8 {
		t.Fatal("unbounded reuse")
	}
	if err = vm.ResetForReuse(); err != nil || vm.cleared != nil {
		t.Fatal("empty reset", err)
	}
	vm.busy.Store(true)
	if !errors.Is(vm.ResetForReuse(), ErrBusy) {
		t.Fatal("reset active VM")
	}
}

func TestStringIntBinding(t *testing.T) {
	type fallback func(string) int64
	for _, call := range []string{`price("ABC")`, `price("")`, `price("a\0b")`, `price("中文")`, `price(4)`, `price()`, `price("a","b")`, `price("panic")`, `price("cancel")`} {
		p, err := Compile("return " + call + ";")
		if err != nil {
			t.Fatal(err)
		}
		var prev Value
		var prior error
		var stats Stats
		for _, direct := range []bool{false, true} {
			ctx, cancel := context.WithCancel(context.Background())
			f := func(s string) int64 {
				switch s {
				case "panic":
					panic("callback")
				case "cancel":
					cancel()
				}
				return int64(len(s))
			}
			var bound any = f
			if !direct {
				bound = fallback(f)
			}
			vm := New()
			err = vm.Bind("price", bound)
			if err != nil {
				cancel()
				t.Fatal(err)
			}
			got, e := vm.Run(ctx, p)
			cancel()
			if direct && (prev != got || stats != vm.last || !reflect.DeepEqual(e, prior)) {
				t.Fatalf("%s differs: %v %v vs %v %v", call, prev, prior, got, e)
			}
			prev, prior, stats = got, e, vm.last
		}
	}
}
