package php_test

import (
	"strings"
	"sync"
	"testing"

	php "github.com/AliceSync/go-php"
)

const linkedTypes = `
final class Child extends Base {
    public function evaluate(int $n):int { return $this->inc($n); }
}
abstract class Base implements Metric {
    use Counter;
    public function __construct(protected int $base) {}
}
interface Metric { public function evaluate(int $n):int; }
trait Counter {
    protected function inc(int $n):int {
        static $seen=0;
        $this->base+=$n;
        return $this->base + ++$seen;
    }
}
$m=new Child($input);
return $m->evaluate(2)*100 + $m->evaluate(3);`

func classExample(t *testing.T, src string, want bool) *php.Program {
	t.Helper()
	p, err := php.Compile(src)
	must(t, err)
	buf, err := p.MarshalBinary()
	must(t, err)
	q, err := php.LoadProgram(buf)
	must(t, err)
	for _, v := range []*php.Program{p, q} {
		var dis strings.Builder
		must(t, v.Disassemble(&dis))
		if strings.Contains(dis.String(), "[class.prelinked]") != want {
			t.Fatal(dis.String())
		}
	}
	return q
}

func TestClassPlanIsolation(t *testing.T) {
	p := classExample(t, linkedTypes, true)
	in := map[string]php.Value{"input": php.Int(10)}
	ref := checkPlanBudget(t, p, in, true)
	if ref.diagnostic != "" {
		t.Fatal(ref)
	}
	for lim := int64(1); lim < ref.stats.MemoryCharged; lim += 41 {
		sameExecution(t, p, php.Limits{MaxMemory: lim}, in)
	}
	for lim := int64(255); lim < 290; lim++ {
		sameExecution(t, p, php.Limits{MaxSteps: lim}, in)
	}
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func(seed int) {
			defer wg.Done()
			vm := php.New()
			for j := 0; j < 128; j++ {
				n := int64(seed*1000 + j)
				if err := vm.Set("input", n); err != nil {
					t.Error(err)
					return
				}
				got, err := vm.Run(nil, p)
				if err != nil || got != php.Int((n+3)*100+n+7) {
					t.Error(n, got, err)
					return
				}
				if err := vm.ResetForReuse(); err != nil {
					t.Error(err)
					return
				}
			}
		}(i)
	}
	wg.Wait()
}

func TestClassPlanFieldValues(t *testing.T) {
	for _, src := range []string{
		`class A {public static $value;} A::$value=1;return A::$value;`,
		`class A {public $value=1;}return (new A)->value;`,
		`class A {const C=1;} return A::C;`,
		`enum A:int {case First=1;const N=2;} return A::First->value;`,
	} {
		p := classExample(t, src, true)
		if r := checkPlanBudget(t, p, nil, true); r.diagnostic != "" {
			t.Fatal(r)
		}
	}
}

func TestClassPlanExclusions(t *testing.T) {
	for _, src := range []string{
		`class A extends Other {}`,
		`class A {use Other;}`,
		`class A implements Other {}`,
		`class A extends B {} class B extends A {}`,
		`interface V {public function f();} class B implements V {}`,
	} {
		p := classExample(t, src, false)
		sameExecution(t, p, php.Limits{}, nil)
	}
	// A dependency may appear later. Pre-linking never fixes an error in
	// the program or publishes part of a conflicting declaration group.
	vm := php.New()
	p := classExample(t, `class Sub extends Other {} return (new Sub)->get();`, false)
	_, err := vm.Eval(nil, `class Other{public function get(){return 42;}}`)
	must(t, err)
	got, err := vm.Run(nil, p)
	must(t, err)
	if got != php.Int(42) {
		t.Fatal(got)
	}
	clash := classExample(t, `class Extra {} class OTHER {}`, true)
	if _, e := vm.Run(nil, clash); e == nil {
		t.Fatal("class conflict missed")
	}
	_, err = vm.Eval(nil, "class Extra {}")
	must(t, err)
}

func TestMethodSpelling(t *testing.T) {
	longName := "Send" + strings.Repeat("VeryLongName", 8)
	src := `class Base {
		public function __call($name,$args){return $name;}
		public static function __callStatic($name,$args){return $name;}
		public function readCode(){return 'base';}
		public function Öname(){return 'upper';}
	}
	class Child extends Base {
		public function ReadCode(){return 'child';}
	}
	$o=new Child();$name='UserCase';$s='';
	foreach([new Base(),$o] as $v){$s.=$v->rEAdCode();}
	return $s.'|'.$o->NeWName().'|'.Child::OrderBy().'|'.$o->$name().'|'.$o?->MiXeD().
		'|'.$o->öname().'|'.$o->ÖNAME().'|'.$o->` + longName + `();`
	want := "basechild|NeWName|OrderBy|UserCase|MiXeD|öname|upper|" + longName
	p := classExample(t, src, true)
	for _, fast := range []bool{false, true} {
		vm := php.New(php.WithOptimizations(fast))
		v, e := vm.Run(nil, p)
		if e != nil || v.String() != want {
			t.Fatalf("%t: %s %v", fast, v.String(), e)
		}
	}
}
