package php_test

import (
	"strings"
	"testing"

	php "github.com/AliceSync/go-php"
)

func TestDirectMethodBudgets(t *testing.T) {
	const src = `interface Rule {public function price(int $n):int;}
 class Policy implements Rule {
    private int $fee=5;
    public int $rate=2;
    public function price(int $n):int { return $n*$this->rate+$this->fee; }
    public function row(array $r):int { return $r['units']*$this->rate+$this->fee; }
    public function cap(int $n):int { if($n<0)return 0; return $n+2; }
    public function pair(int $n,int $rate):int { return $n*$rate+1; }
    private function scaled(int $n):int { return $n*3; }
    public function inner(int $n) { return $this->scaled($n); }
    public function __call($k,$args){return $args[0]-20;}
 }
 class Child extends Policy {
    private int $fee=199;
    public function scaled(int $n):int {return $n*7;}
 }
 $o=new Child;
 $r=["units"=>2];
 $s=$o->price(2)+$o->row($r)+$o->pair(3,4)+$o->cap(8);
 `
	for _, tc := range []struct{ name, body string }{
		{"receiver", `$o->rate=4; $b=new Policy();$b->rate=7;
      return [$s,$o->price(4),$b->PRICE(4),$o->row($r),$b->row($r),$o->cap(-1),$o->pair(5,6)];`},
		{"private", `$b=new Policy;return [$o->inner(3),$o->inner(6),$o->scaled(3),$b->scaled(3)];`},
		{"named", `return [$o->price(n:5),$o->pair(rate:7,n:3),$o->row(r:$r),$o->cap(n:1)];`},
		{"indirect", `$f=[$o,"price"];$g=$o->row(...);$method="Pair";return [$f(4),$g($r),$o->$method(3,2)];`},
		{"overflow", `try{$o->price(PHP_INT_MAX);}catch(TypeError $e){echo "overflow";}return $o->price(1);`},
		{"mixed", `$x="5"; $r["units"]=&$x;return [$o->price("5"),$o->row($r),$o->cap("8"),$o->pair(2,3.0)];`},
		{"missing", `unset($o->rate);try{return $o->row($r);}catch(Error $e){return $e->getMessage();}`},
		{"alias", `class C{public $rate=7;function p($n){return $n*$this->rate;}}
            $b=new C; $s=$b->p(3);$ref=&$b->rate;$ref=2;return [$s,$b->p(3)];`},
		{"magic", `class C {
            public $rate=7;
            function p($n){return $n*$this->rate;}
            function __get($name){echo "fallback";return 8;}
        } $b=new C;$s=$b->p(3);unset($b->rate);return [$s,$b->p(3)];`},
		{"typed", `function wrap(RuLe $r, int $n): int {return $r->price($n);}
       function either(Child|int $o):Rule {return $o;}
       return [wrap(either($o),3),wrap($o,5)];`},
		{"repeat", `for($i=0;$i<10;++$i){$s+=$o->price($i);$s+=$o->row($r);$s+=$o->cap($i);$s+=$o->pair(3,$i);} return $s;`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := checkedPlan(t, src+tc.body, "row.return", true)
			got := checkPlanBudget(t, p, nil, true)
			if got.diagnostic != "" {
				t.Fatal(got)
			}
		})
	}
}

func TestDispatchArgumentTypes(t *testing.T) {
	for _, tc := range []struct {
		name, src string
		reject    bool
	}{
		{"self", `class A {public function me():self{return $this;}} class B extends A {} $b=new B;return $b->me() === $b;`, false},
		{"parent", `class A{} class B extends A {public function me():parent{return $this;}} $b=new B;return $b->me() === $b;`, false},
		{"callable", `class A{function __invoke(){return 7;}} function apply(callable $f){return $f();}return apply(new A);`, false},
		{"iterable", `function gen(){yield 1;}function consume(iterable $g){return $g->current();}return consume(gen());`, false},
		{"mismatch", `class A{} class B{} function take(A $o){return 3;} return take(new B);`, true},
		{"object", `class A{} function take(object $o):object{return $o;} $o=new A;return take($o)===$o;`, false},
		{"scalar", `class A{} function take(false $v){return 3;} return take(new A);`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p, e := php.Compile(tc.src)
			must(t, e)
			ref := checkPlanBudget(t, p, nil, true)
			if (ref.diagnostic != "") != tc.reject || tc.reject && !strings.Contains(ref.diagnostic, "TypeError") {
				t.Fatal(ref)
			}
		})
	}
}
