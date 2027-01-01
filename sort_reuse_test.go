package php

import (
	"context"
	"testing"
)

func TestSortScratchOwnership(t *testing.T) {
	ctx := context.Background()
	for _, fn := range []string{"sort", "rsort"} {
		p, e := Compile("$a=$input;" + fn + "($a);return $a[0];")
		if e != nil {
			t.Fatal(e)
		}
		raw, e := p.MarshalBinary()
		if e != nil {
			t.Fatal(e)
		}
		q, e := LoadProgram(raw)
		if e != nil {
			t.Fatal(e)
		}
		for _, p := range []*Program{p, q} {
			vm := New()
			run := func(seed int) *array {
				t.Helper()
				a := make([]int, 128)
				for i := range a {
					a[i] = seed + (i*113)%len(a)
				}
				if e := vm.Set("input", a); e != nil {
					t.Fatal(e)
				}
				val, err := vm.Run(ctx, p)
				want := seed
				if fn == "rsort" {
					want += len(a) - 1
				}
				if err != nil || val != Int(int64(want)) {
					t.Fatal(fn, val, err)
				}
				return vm.globals.lookup("a").read().arr()
			}
			first := run(50)
			if run(500) != first {
				t.Errorf("%s: missed private reuse", fn)
			}
			saved, ok := vm.Get("a")
			if !ok {
				t.Fatal("missing result")
			}
			next := run(1000)
			if next == saved.arr() {
				t.Fatal("recycled an exported result")
			}
			_, e := vm.Eval(ctx, "$snapshot=$a;")
			if e != nil {
				t.Fatal(e)
			}
			if run(2000) == next {
				t.Fatal("recycled a PHP copy")
			}
			snap, ok := vm.Get("snapshot")
			if !ok {
				t.Fatal("missing snapshot")
			}
			for j, v := range []Value{saved, snap} {
				for i, entry := range v.Pairs() {
					index := i
					if fn == "rsort" {
						index = 127 - i
					}
					if entry.Key != Int(int64(i)) || entry.Value != Int(int64((j+1)*500+index)) {
						t.Fatal(j, i, entry)
					}
				}
			}
		}
	}
}

func TestReassignPackedResults(t *testing.T) {
	ctx := context.Background()
	const update = `$a=$input;for($i=0;$i<64;$i++){$a[$i]=$a[$i]+1;}return $a[0];`
	for _, op := range []string{update, `$a=$input;sort($a);return $a[0];`, `$a=$input;usort($a, fn($x,$y)=>$x<=>$y);return $a[0];`} {
		prog, err := Compile(op)
		if err != nil {
			t.Fatal(err)
		}
		encoded, err := prog.MarshalBinary()
		if err != nil {
			t.Fatal(err)
		}
		loaded, err := LoadProgram(encoded)
		if err != nil {
			t.Fatal(err)
		}
		for _, p := range []*Program{prog, loaded} {
			const live = `function rows(&$x){foreach($x as &$v)yield $v;}$g=rows($a);$g->current();`
			for _, test := range []struct{ save, read string }{
				{"", ""},
				{`$snapshot=$a;`, `return $snapshot[1];`},
				{`$alias=&$a[1];`, `return $alias;`},
				{`$copy=fn()=>$a[1];`, `return $copy();`},
				{`$box=[$a];`, `return $box[0][1];`},
				{`function rows($x){foreach($x as $v)yield $v;}$g=rows($a);$g->current();`, `$g->next();return $g->current();`},
				{live, `$g->next();return $g->current();`},
			} {
				vm := New()
				run := func(seed int64) *array {
					data := make([]int64, 64)
					for i := range data {
						data[i] = seed + int64(i)
					}
					if e := vm.Set("input", data); e != nil {
						t.Fatal(e)
					}
					out, e := vm.Run(ctx, p)
					if op == update {
						seed++
					}
					if e != nil || out != Int(seed) {
						t.Fatal(op, out, e)
					}
					return vm.globals.lookup("a").read().arr()
				}
				first := run(100)
				if first != run(200) {
					t.Fatalf("private result was not reused for %s", op)
				}
				if test.save == "" {
					saved, ok := vm.Get("a")
					if !ok || first == run(500) {
						t.Fatal("reused exported array")
					}
					if v, _ := saved.Lookup(Int(1)); v != first.items[1].Value {
						t.Fatal(v)
					}
				} else {
					if _, err := vm.Eval(ctx, test.save); err != nil {
						t.Fatalf("%s: %v", test.save, err)
					}
					if first == run(500) {
						t.Fatalf("reused observed array %s %s", op, test.save)
					}
					val, err := vm.Eval(ctx, test.read)
					want := int64(201)
					// A reference generator follows the source cell. Replacing
					// the table restarts it at the first element of the new one.
					if test.save == live {
						want = 500
					}
					if op == update {
						want++
					}
					if err != nil || val != Int(want) {
						t.Fatalf("%s %s got %v (%v), want %d", op, test.read, val, err, want)
					}
				}
			}
		}
	}
}

// Shrinking a private integer list may leave integer payloads outside
// len. Changing the length, element type or owner must never publish a
// stale pair. Non-integer values must not be retained in spare capacity.
func TestPrivatePackedReset(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	vm := New()
	p, err := Compile(`$a=[];for($i=0;$i<$n;$i++)$a[]=($i*23+$off)%97;return count($a);`)
	if err != nil {
		t.Fatal(err)
	}
	fill := func(size, off int) *array {
		t.Helper()
		if err := vm.Set("n", size); err != nil {
			t.Fatal(err)
		}
		if err := vm.Set("off", off); err != nil {
			t.Fatal(err)
		}
		count, e := vm.Run(ctx, p)
		if e != nil || count != Int(int64(size)) {
			t.Fatal(size, count, e)
		}
		a := vm.globals.lookup("a").read().arr()
		if !a.packed() || len(a.items) != size || a.next != int64(size) || a.hasInt != (size != 0) {
			t.Fatalf("bad layout at %d", size)
		}
		for i, v := range a.items {
			want := Pair{Int(int64(i)), Int(int64((i*23 + off) % 97))}
			if v != want {
				t.Fatalf("index %d at %d, got %v, want %v", i, size, v, want)
			}
		}
		return a
	}
	a := fill(1024, 811)
	for i, n := range []int{31, 17, 64, 192, 32, 0, 3, 512, 33, 255, 257, 1000} {
		if fill(n, -732+i) != a {
			t.Fatal("missed private reuse", n)
		}
	}
	if _, e := vm.Eval(ctx, `$a[]="temporary string";$a[]=[7,8,9];$a=[];`); e != nil {
		t.Fatal(e)
	}
	if vm.globals.lookup("a").read().arr() != a || len(a.items) != 0 {
		t.Fatal("mixed reset")
	}
	for i, v := range a.items[:cap(a.items)] {
		if v.Key.data != nil || v.Value.data != nil {
			t.Fatal("retained pointer", i)
		}
	}
	fill(200, 271)
	saved, ok := vm.Get("a")
	if !ok || fill(300, 17) == saved.arr() {
		t.Fatal("exported list reused")
	}
	for i, v := range saved.arr().items {
		if v.Value != Int(int64((i*23+271)%97)) {
			t.Fatal("exported list changed", i)
		}
	}
	if _, e := vm.Eval(ctx, `$v=&$a[32];$a=[];`); e != nil {
		t.Fatal(e)
	}
	fill(64, -98)
	if x, ok := vm.Get("v"); !ok || x != Int((32*23+17)%97) {
		t.Fatal("lost reference", x)
	}
}
