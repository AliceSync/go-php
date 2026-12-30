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
	if vm.cleared == nil || vm.cleared.frames[0] != first || len(vm.scratch) != 0 || vm.last != (Stats{}) || len(vm.funcs) != 0 {
		t.Fatal("unexpected reset state")
	}
	if _, ok := vm.Get("v"); ok {
		t.Fatal("global survived")
	}
	for _, f := range vm.cleared.frames {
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
	if vm.cleared.frames[0] != nil || cap(vm.scratch) > 8 {
		t.Fatal("unbounded reuse")
	}
	if err = vm.ResetForReuse(); err != nil || vm.cleared != nil {
		t.Fatal("empty reset", err)
	}
	if !vm.acquire() {
		t.Fatal("unexpected busy VM")
	}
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

func TestReuseTablesAndSlotBounds(t *testing.T) {
	m, err := CompileModules(map[string]string{"a.php": `<?php
		const FRESH = 4;
		function tick() {static $x = 0; return ++$x;}
		$a = 1; $b = 2;
		return tick();`})
	if err != nil {
		t.Fatal(err)
	}
	vm := New(WithModules(m))
	p, err := Compile(`return require_once "a.php";`)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 4; i++ {
		if v, err := vm.Run(nil, p); err != nil || v != Int(1) {
			t.Fatal(i, v, err)
		}
		if v, err := vm.Run(nil, p); err != nil || v != Bool(true) {
			t.Fatal(i, v, err)
		}
		if err := vm.ResetForReuse(); err != nil {
			t.Fatal(err)
		}
		if vm.globals.more == nil || vm.consts == nil || vm.statics == nil || vm.included == nil || vm.funcs == nil ||
			len(vm.globals.more)+len(vm.consts)+len(vm.statics)+len(vm.included)+len(vm.funcs) != 0 {
			t.Fatal("expected small empty tables")
		}
	}
	for i := 0; i < 17; i++ {
		k := string(rune('a' + i))
		vm.globals.more[k] = Int(3)
		vm.consts[k] = Int(3)
		vm.statics[staticKey{slot: i}] = new(Value)
		vm.included[k] = true
		vm.funcs[k] = new(function)
	}
	vm.scratch = make([]*frame, 8)
	for i := range vm.scratch {
		vm.scratch[i] = &frame{slots: make([]Value, 0, 220), charged: 220}
	}
	if err := vm.ResetForReuse(); err != nil {
		t.Fatal(err)
	}
	if vm.globals.more != nil || vm.consts != nil || vm.statics != nil || vm.included != nil || vm.funcs != nil {
		t.Fatal("retained a large session table")
	}
	total := 0
	for _, f := range vm.cleared.frames {
		if f != nil {
			total += cap(f.slots)
			if f.charged != 0 || cap(f.slots) > 256 {
				t.Fatal(f)
			}
		}
	}
	if total > 1024 {
		t.Fatal(total)
	}
}

func TestGeneratorFrameReuse(t *testing.T) {
	vm := New()
	_, err := vm.Eval(nil, `function seq($tag){$a=["data"=>$tag];yield $a;yield $tag;return $a;}
	function bad(){yield 1;throw new Exception("bad");}`)
	if err != nil {
		t.Fatal(err)
	}
	start := func(tag string) Value {
		g, e := vm.Call(nil, "seq", String(tag))
		if e != nil {
			t.Fatal(e)
		}
		_, v, ok, e := vm.Next(nil, g)
		data, found := v.Lookup(String("data"))
		if e != nil || !ok || !found || data != String(tag) {
			t.Fatal(tag, v, ok, e)
		}
		return g
	}
	a, b := start("A"), start("B")
	af, bf := a.obj().gen.genFrame, b.obj().gen.genFrame
	if af == bf || vm.finished != ([2]*genFrame{}) {
		t.Fatal("reused suspended frame")
	}
	for _, g := range []Value{a, b} {
		if _, _, ok, e := vm.Next(nil, g); e != nil || !ok {
			t.Fatal(e)
		}
		if _, _, ok, e := vm.Next(nil, g); e != nil || ok {
			t.Fatal(e)
		}
		if g.obj().gen.genFrame != nil {
			t.Fatal("closed generator retained its frame")
		}
	}
	check := func() {
		t.Helper()
		if vm.finished != ([2]*genFrame{af, bf}) {
			t.Fatal("expected two finished frames")
		}
		for _, f := range vm.finished {
			if !reflect.DeepEqual(*f, genFrame{frame: frame{slots: f.slots}}) || len(f.slots) != 0 || cap(f.slots) > 32 {
				t.Fatal("uncleared frame")
			}
			for _, v := range f.slots[:cap(f.slots)] {
				if v != Null() {
					t.Fatal("retained local", v)
				}
			}
		}
	}
	check()
	c := start("C")
	if c.obj().gen.genFrame != af {
		t.Fatal("frame not reused")
	}
	for i, g := range []Value{a, b} {
		x, e := vm.CallMethod(nil, g, "getReturn")
		v, ok := x.Lookup(String("data"))
		if e != nil || !ok || v != String([]string{"A", "B"}[i]) {
			t.Fatal("stale return value", v, e)
		}
	}
	if e := vm.CloseGenerator(nil, c); e != nil {
		t.Fatal(e)
	}
	check()
	g, e := vm.Call(nil, "bad")
	if e != nil {
		t.Fatal(e)
	}
	if _, _, ok, e := vm.Next(nil, g); !ok || e != nil {
		t.Fatal(e)
	}
	if _, _, _, e := vm.Next(nil, g); e == nil || vm.finished[0] != nil {
		t.Fatal("retained failed generation", e)
	}
	if e := vm.ResetForReuse(); e != nil {
		t.Fatal(e)
	}
	if _, _, _, e := vm.Next(nil, c); e == nil {
		t.Fatal("stale generator")
	}
	if e := vm.Reset(); e != nil || vm.finished != ([2]*genFrame{}) {
		t.Fatal("reset storage", e)
	}
	vm.recycleGenerator(&genFrame{frame: frame{slots: make([]Value, 33)}})
	if vm.finished != ([2]*genFrame{}) {
		t.Fatal("oversized frame")
	}
}

func TestNestedGeneratorStorage(t *testing.T) {
	vm := New()
	small := &genFrame{frame: frame{slots: make([]Value, 0, 8)}}
	large := &genFrame{frame: frame{slots: make([]Value, 0, 24)}}
	vm.finished = [2]*genFrame{large, small}
	r := &run{vm: vm}
	a := suspendFrame(&frame{r: r, slots: make([]Value, 7)})
	b := suspendFrame(&frame{r: r, slots: make([]Value, 19)})
	if a != small || b != large || a.r != nil || b.r != nil {
		t.Fatal("wrong generator frame")
	}
	vm.recycleGenerator(b)
	vm.recycleGenerator(a)
	bigger := &genFrame{frame: frame{slots: make([]Value, 26)}}
	bigger.slots[25] = String("discard")
	vm.recycleGenerator(bigger)
	if vm.finished != ([2]*genFrame{large, bigger}) || bigger.slots[:26][25] != Null() {
		t.Fatal("unexpected frame retention")
	}

	g, err := vm.Eval(nil, `function seq(){yield from [7,8];$sent=yield 9;yield from [$sent,11];return 12;}return seq();`)
	if err != nil {
		t.Fatal(err)
	}
	h := g.obj().gen
	next := func(want int64) {
		t.Helper()
		_, v, ok, e := vm.Next(nil, g)
		if e != nil || !ok || v != Int(want) {
			t.Fatal(v, e)
		}
	}
	next(7)
	cur := &h.delegate
	next(8)
	next(9)
	if h.delegating() || *cur != (delegation{}) {
		t.Fatal("retained delegate")
	}
	v, err := vm.CallMethod(nil, g, "send", Int(10))
	if err != nil || v != Int(10) || &h.delegate != cur || !h.delegating() {
		t.Fatal(v, err)
	}
	next(11)
	if _, _, ok, e := vm.Next(nil, g); ok || e != nil || h.genFrame != nil {
		t.Fatal("unfinished generator", e)
	}
	v, err = vm.CallMethod(nil, g, "getReturn")
	if err != nil || v != Int(12) {
		t.Fatal(v, err)
	}
}

func TestReuseAlternatingDepth(t *testing.T) {
	vm := New(WithOptimizations(false))
	for _, fail := range []bool{false, true} {
		end := "return 42;"
		if fail {
			end = "throw new Exception('test');"
		}
		_, err := vm.Eval(nil, "function rec($n){$a=['payload',$n]; if($n>0)return rec($n-1);"+end+"}return rec(4);")
		if (err != nil) != fail || len(vm.scratch) != 6 {
			t.Fatal(len(vm.scratch), err)
		}
		deep := vm.scratch[5]
		for _, shallow := range []bool{false, true} {
			if shallow {
				if _, err := vm.Eval(nil, "return 3;"); err != nil {
					t.Fatal(err)
				}
			}
			if err := vm.ResetForReuse(); err != nil {
				t.Fatal(err)
			}
			if vm.cleared.frames[5] != deep || !reflect.DeepEqual(*deep, frame{slots: deep.slots}) {
				t.Fatal("lost or dirty frame")
			}
			for _, v := range deep.slots[:cap(deep.slots)] {
				if v != Null() {
					t.Fatal("dirty slot", v)
				}
			}
		}
	}
	vm.scratch = []*frame{{slots: make([]Value, 0, 256)}}
	for i := 1; i < 8; i++ {
		vm.cleared.frames[i] = &frame{slots: make([]Value, 0, 256)}
	}
	if err := vm.ResetForReuse(); err != nil {
		t.Fatal(err)
	}
	for i, f := range vm.cleared.frames {
		if (i < 4) != (f != nil) {
			t.Fatal("combined buffer bound", i)
		}
	}
}

func TestReuseFailedTypes(t *testing.T) {
	vm := New()
	for _, src := range []string{
		`enum Bad:int{case A=1;case B=1;}return Bad::A;`,
		`class Invalid extends NoSuchBase{}`,
	} {
		if _, err := vm.Eval(nil, src); err == nil || !vm.typeRollback {
			t.Fatal(err)
		}
		if err := vm.ResetForReuse(); err != nil || vm.classes != nil || vm.enums != nil || vm.typeRollback {
			t.Fatal("rollback", err)
		}
	}
}

func TestSetValueChecks(t *testing.T) {
	vm := New(WithLimits(Limits{MaxArray: 1}))
	for _, name := range []string{"", "$this", "no-dashes", "$$x"} {
		if vm.SetValue(name, Int(1)) == nil {
			t.Fatal(name)
		}
	}
	if !vm.acquire() {
		t.Fatal("unexpected busy VM")
	}
	if err := vm.SetValue("x", Int(2)); !errors.Is(err, ErrBusy) {
		t.Fatal(err)
	}
	vm.release()
	input := List(Int(7))
	if err := vm.SetValue("$x", input); err != nil {
		t.Fatal(err)
	}
	if err := vm.SetValue("x", List(List(Int(1), Int(2)))); err == nil {
		t.Fatal("nested size")
	}
	out, err := vm.Eval(nil, `$x[0]++;return $x[0];`)
	if err != nil || out != Int(8) || input.Pairs()[0].Value != Int(7) {
		t.Fatal(out, err)
	}
}

func TestSuspendedArrayOwnership(t *testing.T) {
	for _, fast := range []bool{true, false} {
		vm := New(WithOptimizations(fast))
		g, err := vm.Eval(nil, `function gen(){$a=[1,2,3];foreach($a as $k=>&$v){
			if($k===0){unset($a[0]);yield $a;}
			else{$v=new stdClass;yield 99;}
		}}return gen();`)
		if err != nil {
			t.Fatal(err)
		}
		_, a, ok, err := vm.Next(nil, g)
		if err != nil || !ok || a.Len() != 2 || !a.arr().byRef {
			t.Fatal(ok, a, err)
		}
		if err = vm.SetValue("mine", a); err != nil {
			t.Fatal(err)
		}
		other := New()
		if other.Set("foreign", a) == nil || other.SetValue("nested", List(a)) == nil {
			t.Fatal("adopted active traversal")
		}
		if _, v, ok, err := vm.Next(nil, g); err != nil || !ok || v != Int(99) {
			t.Fatal(ok, v, err)
		}
		if err := vm.ResetForReuse(); err != nil || vm.SetValue("old", a) == nil {
			t.Fatal("traversal survived reset", err)
		}
	}
}

func TestReuseClearsFieldCells(t *testing.T) {
	program, e := Compile(`class Box {const N=3; public static $obj; public array $a=[1];}
        Box::$obj=new Box();return Box::$obj->a[0]+Box::N;`)
	if e != nil {
		t.Fatal(e)
	}
	vm := New()
	for i := range 4 {
		v, e := vm.Run(nil, program)
		if e != nil || v != Int(4) || len(vm.fieldValues) != 3 {
			t.Fatal(i, e, v, len(vm.fieldValues))
		}
		if e = vm.ResetForReuse(); e != nil {
			t.Fatal(e)
		}
		if vm.cleared == nil {
			t.Fatal("no cleared storage")
		}
		if len(vm.cleared.fields) != 3 || len(vm.fieldValues) != 0 {
			t.Fatal(vm.cleared.fields, vm.fieldValues)
		}
		for _, s := range vm.cleared.fields {
			if s == nil || *s != (fieldState{}) {
				t.Fatal("field cell kept PHP state")
			}
		}
	}
	if e := vm.Reset(); e != nil || vm.fieldValues != nil || vm.cleared != nil {
		t.Fatal("reset retained session buffers", e)
	}
	// Keep a frame eligible for reuse so that the oversized-field
	// guard is exercised independently of the empty-session path.
	if _, err := vm.Eval(nil, "return 1;"); err != nil {
		t.Fatal(err)
	}
	vm.fieldValues = make(map[*field]*fieldState)
	for i := range 17 {
		vm.fieldValues[&field{caseIndex: uint32(i)}] = new(fieldState)
	}
	if e := vm.ResetForReuse(); e != nil || vm.fieldValues != nil || vm.cleared == nil || vm.cleared.fields != nil {
		t.Fatal("unexpected reuse with oversized field table", e)
	}
	if e := vm.ResetForReuse(); e != nil || vm.cleared != nil {
		t.Fatal("empty session retained buffers", e)
	}
}

func TestAdaptiveResetStorage(t *testing.T) {
	vm := New()
	_, err := vm.Eval(nil, `class A{public $x=1;}class B{public $x=2;}
        function readRow($o){return $o->x;}
        $a=new A;$b=new B;
        for($i=0;$i<40;$i++){readRow($a);readRow($b);}`)
	if err != nil || vm.adaptive == nil {
		t.Fatal(err)
	}
	if err = vm.ResetForReuse(); err != nil {
		t.Fatal(err)
	}
	a := vm.adaptive
	if a == nil || a.entries != ([16]adaptiveEntry{}) || a.stats != (AdaptiveStats{}) || vm.heat != ([16]uint8{}) {
		t.Fatal("retained primary site")
	}
	hasExtra := false
	for _, set := range a.extra {
		if set != nil {
			hasExtra = true
			if *set != (adaptiveGroup{}) {
				t.Fatal("retained alternate site")
			}
		}
	}
	if !hasExtra {
		t.Fatal("fixture missed polymorphic cache")
	}
	if err = vm.Reset(); err != nil || vm.adaptive != nil {
		t.Fatal("full reset retained cache")
	}
}

func TestPrivateGeneratorBreak(t *testing.T) {
	p, err := Compile(`function makeStream($v){yield ["v"=>$v];yield ["v"=>-1];}
	function headOf($v){foreach(makeStream($v) as $row)break;return $row["v"];}`)
	if err != nil {
		t.Fatal(err)
	}
	data, err := p.MarshalBinary()
	if err != nil {
		t.Fatal(err)
	}
	q, err := LoadProgram(data)
	if err != nil {
		t.Fatal(err)
	}
	for _, code := range []*Program{p, q} {
		vm := New()
		if _, err := vm.Run(nil, code); err != nil {
			t.Fatal(err)
		}
		var first *genFrame
		for i := int64(0); i < 120; i++ {
			v, err := vm.Call(nil, "headOf", Int(i))
			if err != nil || v != Int(i) {
				t.Fatal(i, v, err)
			}
			f := vm.finished[0]
			if f == nil || first != nil && f != first || vm.finished[1] != nil || len(f.slots) != 0 ||
				!reflect.DeepEqual(*f, genFrame{frame: frame{slots: f.slots}}) {
				t.Fatal("expected cleared temporary generator frame", i)
			}
			for _, slot := range f.slots[:cap(f.slots)] {
				if slot != Null() {
					t.Fatal("retained generator slot", slot)
				}
			}
			first = f
		}
	}
}

func TestVisibleGeneratorBreak(t *testing.T) {
	const prefix = `function items(){yield 7; yield 9; return 17;}
	$saved=items(); function fromPHP(){global $saved;return $saved;}`
	for _, expr := range []string{`$saved`, `fromPHP()`, `fromGo()`, `$flag ? items() : $saved`, `$g=items()`} {
		vm := New()
		var saved Value
		if err := vm.Bind("fromGo", func() Value { return saved }); err != nil {
			t.Fatal(err)
		}
		if _, err := vm.Eval(nil, prefix); err != nil {
			t.Fatal(err)
		}
		saved, _ = vm.Get("saved")
		v, err := vm.Eval(nil, `$flag=false;foreach(`+expr+` as $v)break;return $v;`)
		if err != nil || v != Int(7) {
			t.Fatal(expr, v, err)
		}
		if expr == `$g=items()` {
			saved, _ = vm.Get("g")
		}
		if _, v, ok, err := vm.Next(nil, saved); err != nil || !ok || v != Int(9) {
			t.Fatal(expr, v, ok, err)
		}
	}
}

// At CALL, Factory\rows does not exist and resolution falls back to rows.
// While running, rows installs Factory\rows and publishes one of its
// generators. Looking up the candidate after CALL could reclaim it.
func TestGeneratorFallbackLoadsSameName(t *testing.T) {
	m, err := CompileModules(map[string]string{
		"main.php":    `function rows(){global $saved;require "factory.php";$saved=\Factory\rows();return $saved;}return require "run.php";`,
		"factory.php": `namespace Factory;function rows(){yield 7;yield 9;}`,
		"run.php":     `namespace Factory;foreach(rows() as $v)break;global $saved;$saved->next();return $v*10+$saved->current();`,
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, fast := range []bool{false, true} {
		v, err := New(WithModules(m), WithOptimizations(fast)).RunFile(nil, "main.php")
		if err != nil || v != Int(79) {
			t.Fatal(fast, v, err)
		}
	}
}
