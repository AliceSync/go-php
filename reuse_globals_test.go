package php

import (
	"context"
	"errors"
	"testing"
)

// Keep real PHP aliases across ResetForReuse. The stored arrays remain
// readable as Go snapshots even though the VM rejects them as new input.
func TestReuseGlobalAliases(t *testing.T) {
	ctx := context.Background()
	modules, err := CompileModules(map[string]string{
		"capture.php": `$c=$input+2; return [&$c];`,
		"inner.php":   `$d=$input+3; return function()use(&$d){return $d;};`,
	})
	if err != nil {
		t.Fatal(err)
	}
	src := `
	function take(&$n) {return [&$n];}
	function outside(){global $g; ++$g;return [&$g];}
	function paused(&$arg){yield $arg;return $arg;}
	$a=$input;
	$b=$input+1;
	$fromFile=require 'capture.php';
	$cl=require 'inner.php';
	$e=$input+4;
	$f=$input+5;
	$g=$input+5;
	$h=$input+7;
	$gen=paused($h);
	$gen->rewind();
	$refs=[&$a];$copy=$refs;unset($a);$a=-1;
	$byref=function()use(&$e){return $e;};
	$x=&$f;
	$items=[&$x];
	array_map(static function(&$item){++$item;},$items);
	return [$copy,take($b),$fromFile,$cl,$byref,$items,outside(),$gen];
	`
	p, err := Compile(src)
	if err != nil {
		t.Fatal(err)
	}
	image, err := p.MarshalBinary()
	if err != nil {
		t.Fatal(err)
	}
	p, err = LoadProgram(image)
	if err != nil {
		t.Fatal(err)
	}
	for _, fast := range []bool{false, true} {
		vm := New(WithModules(modules), WithOptimizations(fast))
		var snapshots []Value
		for i := int64(0); i < 72; i++ {
			if err := vm.SetValue("input", Int(100*i)); err != nil {
				t.Fatal(err)
			}
			got, err := vm.Run(ctx, p)
			if err != nil {
				t.Fatal(err)
			}
			snapshots = append(snapshots, got)
			if vm.ResetForReuse() != nil || vm.cleared == nil {
				t.Fatal("missing reusable buffers")
			}
			if vm.cleared.active != 0 {
				t.Fatal("global cells remained active")
			}
			for _, cell := range vm.cleared.globals {
				if cell != nil && *cell != (bindingCell{}) {
					t.Fatal("retained session data")
				}
			}
			if err := vm.SetValue("old", got); err == nil {
				t.Fatal("accepted an earlier session's references")
			}
		}
		for i, snapshot := range snapshots {
			for j, pair := range snapshot.Pairs() {
				var actual Value
				switch j {
				case 3, 4:
					actual = pair.Value.data.(*closure).captured[0].read()
				case 7:
					g := pair.Value.obj().gen
					if g == nil || g.genFrame == nil {
						t.Fatal("lost suspended generator")
					}
					actual = g.slots[g.fn.vars["arg"]].read()
				default:
					actual, _ = pair.Value.Lookup(Int(0))
				}
				delta := []int{0, 1, 2, 3, 4, 6, 6, 7}[j]
				if want := Int(int64(100*i + delta)); actual != want {
					t.Fatalf("fast=%v session %d key %d has %v, want %v", fast, i, j, actual, want)
				}
			}
		}
	}
}

func TestReuseGlobalBounds(t *testing.T) {
	vm := New()
	if _, err := vm.Eval(nil, `return 1;`); err != nil {
		t.Fatal(err)
	}
	if err := vm.ResetForReuse(); err != nil {
		t.Fatal(err)
	}
	for i := range 40 {
		if err := vm.SetValue("entry"+string(rune('A'+i%26))+string(rune('A'+i/26)), String("private")); err != nil {
			t.Fatal(err)
		}
	}
	if vm.cleared.active != 16 {
		t.Fatalf("unexpected count %d", vm.cleared.active)
	}
	first := vm.cleared.globals[0]
	if _, err := vm.Eval(nil, `throw new RuntimeException("failure");`); !errors.Is(err, ErrorKind("RuntimeException")) {
		t.Fatal(err)
	}
	if err := vm.ResetForReuse(); err != nil {
		t.Fatal(err)
	}
	if first == nil || *first != (bindingCell{}) {
		t.Fatal("reusable cell still holds data")
	}
	if err := vm.Set("x", 123); err != nil {
		t.Fatal(err)
	}
	if first != vm.cleared.globals[0] || first.value != Int(123) {
		t.Fatal("did not reuse the cleared cell")
	}
	if _, ok := vm.Get("entryAA"); ok {
		t.Fatal("old name still visible")
	}
	if err := vm.Reset(); err != nil || vm.cleared != nil {
		t.Fatal("full reset retained buffers", err)
	}
}
