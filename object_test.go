package php

import (
	"context"
	"math/rand"
	"slices"
	"testing"
)

func TestObjectLayout(t *testing.T) {
	rng := rand.New(rand.NewSource(7003))
	keys := []string{"", "a", "b", "c", "d", "e", "f", "g", "\x00A\x00id", "id", "0", "07", "名"}
	for _, initial := range []int{0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 14} {
		o := newObject(nil, nil, initial)
		first := o.order[:cap(o.order)]
		cells := map[string]*Value{}
		values := map[string]Value{}
		var order []string
		for i := 0; i < 3000; i++ {
			k := keys[rng.Intn(len(keys))]
			if i < len(keys) {
				k = keys[i]
			}
			switch {
			case i >= len(keys) && rng.Intn(3) == 0:
				o.unsetSlot(k, false)
				delete(cells, k)
				delete(values, k)
				if n := slices.Index(order, k); n >= 0 {
					order = slices.Delete(order, n, n+1)
				}
			case cells[k] == nil:
				v := Int(int64(i))
				cells[k] = o.addSlot(k, v)
				values[k] = v
				order = append(order, k)
			case rng.Intn(4) == 0:
				previous := cells[k]
				o.unsetSlot(k, true)
				if previous == o.slot(k) || *previous != values[k] {
					t.Fatal("typed unset reused an alias")
				}
				cells[k] = o.slot(k)
				values[k] = Value{kind: kindUndefined, n: 1}
			default:
				values[k] = String(k)
				*cells[k] = values[k]
			}
			if len(o.order) != len(order) || o.index != nil && len(o.index) != len(order) {
				t.Fatal(i, "size")
			}
			for j, name := range order {
				cell := o.slot(name)
				if cell == nil || cell != cells[name] || *cell != values[name] || o.order[j] != (objectSlot{name, cell}) {
					t.Fatal(initial, i, j, name, "order, address or value changed")
				}
			}
		}
		if initial <= smallObject {
			for _, p := range first {
				if p != (objectSlot{}) {
					t.Fatal("old storage retained a property")
				}
			}
		}
	}
}

func TestObjectStorageSemantics(t *testing.T) {
	for _, tc := range []struct{ src, want string }{
		{`$o=new stdClass();$o->a=1;$o->b=2;$x=&$o->a;$o->c=3;$o->d=4;$o->e=5;$o->f=6;
		unset($o->b);$o->b=9;$x=8;$s="";foreach($o as $k=>$v)$s.=$k.$v;return $s;`, "a8c3d4e5f6b9"},
		{`class C{public $x=1;public $y=2;} $o=new C();$o->z=[10,11];$s=&$o->x;
		$c=clone $o;$c->x=8;$c->y=5;$c->z[0]=9;return $o->x.":".$o->y.":".$o->z[0].":".$c->z[0];`, "8:2:10:9"},
		{`class C{public int $x=1;public $y=2;public $z=3;public $i=4;public $j=5;}
		$o=new C();unset($o->x);$o->x=6;$s="";foreach($o as $k=>$v)$s.=$k.$v;return $s;`, "x6y2z3i4j5"},
		{`class C{public $x=1;public $y=2;} $o=new C;$a=&$o->x;unset($o->x);$o->x=9;$a=17;
         return json_encode($o).":".$a;`, `{"x":9,"y":2}:17`},
		{`class A{public $v=null;}$x=new A; $y=new A;unset($x->v);
            return ($x==$y?'equal':'different').(isset($x->v)?'set':'missing');`, "differentmissing"},
		{`class H{public $u=4;public int $t;public $events="";
            function __get($n){$this->events.="g".$n;return 2;}
            function __isset($n){$this->events.="i".$n;return true;}
            function __set($n,$v){$this->events.="s".$n;}
            function __unset($n){$this->events.="u".$n;}}
            $x=new H; isset($x->t);try{$v=$x->t;}catch(Error $e){$x->events.="e";}
            unset($x->t,$x->u);isset($x->t);isset($x->u);$v=$x->u;$v=$x->t;$x->u=2;$x->t=4;unset($x->u,$x->t);
            return $x->events;`, "eitiugugtsustuuut"},
		{`class A{public $a=3;private $p=5;function id(){return $this->p;}}
		class B extends A{public $a=4;private $p=6;function tag(){return $this->p;}}
		$b=new B();$s="";foreach($b as $k=>$v)$s.=$k.$v;return $s.":".$b->id().":".$b->tag();`, "a4:5:6"},
		{`enum S:string{case Blue="b";case Red="r";}$s="";foreach((array)S::Red as $k=>$v)$s.=$k."=".$v."."; return $s;`, "name=Red.value=r."},
		{`enum E{case One;case Two;}$s="";foreach(E::One as $k=>$v)$s.=$k.$v;return $s;`, "nameOne"},
		{`$o=new stdClass();$o->a=1;$o->b=2;$o->c=3;$o->d=4;$o->e=5;$c=clone $o;
		unset($c->c);$c->c=3;return ($c==$o?"equal":"different").($c===$o?"same":"distinct");`, "equaldistinct"},
	} {
		p, err := Compile(tc.src)
		if err != nil {
			t.Fatal(tc.src, err)
		}
		for _, fast := range []bool{false, true} {
			v, err := New(WithOptimizations(fast)).Run(context.Background(), p)
			if err != nil || v != String(tc.want) {
				t.Fatalf("%s\nresult %q, want %q, error %v", tc.src, v, tc.want, err)
			}
		}
	}
}

func TestInlineReadonlyProperties(t *testing.T) {
	for _, params := range []string{
		"public readonly int $x",
		"public readonly int $x, private readonly int $y=2",
		"public readonly int $x, private readonly int $y=2, protected readonly int $z=3",
		"public readonly int $x, private readonly int $y=2, protected readonly int $z=3, public readonly array $a=[]",
	} {
		p, e := Compile(`class Data {function __construct(` + params + `){}}
            $d=new Data(17);
            $d->u=1;$d->v=2;$d->w=3;$d->p=4;$d->q=5;
            $clone=clone $d;
            $n=0;
            try{unset($d->x);}catch(Error $e){$n++;}
            try{$clone->x=9;}catch(Error $e){$n++;}
            return $n*100+$d->x+$clone->x;`)
		if e != nil {
			t.Fatal(e)
		}
		for _, fast := range []bool{true, false} {
			vm := New(WithOptimizations(fast))
			got, e := vm.Run(nil, p)
			if e != nil || got != Int(234) || !vm.classNamed("data").inlineFields {
				t.Fatal(params, got, e)
			}
		}
	}
	vm := New()
	_, e := vm.Eval(nil, `class MixedRow{function __construct(public readonly int $x,public $y){}}`)
	if e != nil || vm.classNamed("mixedrow").inlineFields {
		t.Fatal("mixed layout", e)
	}
}
