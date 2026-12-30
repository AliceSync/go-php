package php

import (
	"context"
	"errors"
	"testing"
)

func TestArgumentsDuringAutoload(t *testing.T) {
	mods, err := CompileModules(map[string]string{"loaded.php": `class Loaded {
        function __construct(public $first,public $second,public $third){}
        function read(){return $this->first.":".$this->second.":".$this->third;}
    }`})
	if err != nil {
		t.Fatal(err)
	}
	for _, fast := range []bool{false, true} {
		vm := New(WithModules(mods), WithOptimizations(fast))
		err = vm.Register("load", func(c *Call, args []Value) (Value, error) {
			got, e := c.Call("combine", String("nested"), Int(1), Int(2))
			if e != nil || got != String("nested:1:2") {
				t.Fatal(got, e)
			}
			if _, e = c.Call("bad", Int(4), Int(5), Int(6)); !errors.Is(e, ErrorKind("Exception")) {
				t.Fatal(e)
			}
			if len(args) != 1 || args[0] != String("Loaded") {
				t.Fatal(args)
			}
			return c.RequireOnce("loaded.php")
		})
		if err != nil {
			t.Fatal(err)
		}
		ctx := context.Background()
		_, err = vm.Eval(ctx, `function combine($a,$b,$c){return $a.":".$b.":".$c;}
            function bad($a,$b,$c){throw new Exception;}
            spl_autoload_register("load");`)
		if err != nil {
			t.Fatal(err)
		}
		obj, e := vm.NewObject(ctx, "Loaded", String("outer"), Int(7), Int(8))
		if e != nil {
			t.Fatal(e)
		}
		got, e := vm.CallMethod(ctx, obj, "read")
		if e != nil || got != String("outer:7:8") {
			t.Fatal(got, e)
		}
	}
}

func TestGatheredCallIsolation(t *testing.T) {
	const src = `function update(&$x,$v,$i){$x=$v+$i;}
        function recurse($x,$y,$n){if(!$n)return $x+$y;return recurse($x+1,$y+2,$n-1);}
        function make(){yield recurse(1,2+1,3); yield recurse(1,3+1,2);}
        function work($x){
            update($v,$x+1,$x*2);
            host($v+1,$v+2,$v+3);
            $a=recurse(n:$v-3,y:$v+1,x:1);
            foreach(make() as $i){$a+=$i;}
            return $a;
        }
        $v=work(2);
        return $v;`
	p, err := Compile(src)
	if err != nil {
		t.Fatal(err)
	}
	data, err := p.MarshalBinary()
	if err != nil {
		t.Fatal(err)
	}
	image, err := LoadProgram(data)
	if err != nil {
		t.Fatal(err)
	}
	var baseline Stats
	for _, prog := range []*Program{p, image} {
		for _, fast := range []bool{false, true} {
			vm := New(WithOptimizations(fast))
			var saved []Value
			if err = vm.Register("host", func(c *Call, v []Value) (Value, error) {
				saved = v
				return c.Call("recurse", Int(4), Int(7), Int(2))
			}); err != nil {
				t.Fatal(err)
			}
			v, e := vm.Run(context.Background(), prog)
			if e != nil || v != Int(45) {
				t.Fatal(v, e)
			}
			st, _ := vm.LastStats()
			if baseline == (Stats{}) {
				baseline = st
			}
			if st != baseline {
				t.Fatalf("accounting changed: %+v vs %+v", st, baseline)
			}
			if e = vm.ResetForReuse(); e != nil {
				t.Fatal(e)
			}
			for _, f := range vm.cleared.frames {
				if f == nil {
					continue
				}
				for _, slot := range f.slots[:cap(f.slots)] {
					if slot != Null() {
						t.Fatal("argument retained after reset")
					}
				}
			}
			if len(saved) != 3 || saved[0] != Int(8) || saved[1] != Int(9) || saved[2] != Int(10) {
				t.Fatal(saved)
			}
		}
	}
}
