package php_test

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"

	php "github.com/AliceSync/go-php"
)

// Defaults, trait statics and inherited properties share descriptors, but
// neither values nor in-progress initialization may cross VM boundaries.
func TestClassStateIsolation(t *testing.T) {
	p := classExample(t, `
        trait Counts { public static int $count=SEED; }
        class Base {
            use Counts;
            const START=SEED;
            public static $tag;
            public static int $uninitialized;
            public array $data=['n'=>self::START];
        }
        class Child extends Base {}
        class Other {use Counts;}
        $one=new Child();
        $two=new Base();
        $one->data['n']+=1;
        if($two->data['n']!==SEED || $one->data['n']!==SEED+1) return -1;
        if(isset(Base::$uninitialized) || isset(Child::$tag))return -2;
        $alias=&Child::$tag;
        $alias=SEED+5;
        Base::$uninitialized=Base::$tag;
        Child::$count++;
        if(Base::$count!==SEED+1 || Other::$count!==SEED) return -3;
        return Child::$uninitialized+Child::START;`, true)
	var wg sync.WaitGroup
	for worker := range 12 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			vm := php.New(php.WithOptimizations(worker%4 != 0))
			for i := range 80 {
				n := int64(worker*100 + i)
				if e := vm.Define("SEED", n); e != nil {
					t.Error(e)
					return
				}
				got, e := vm.Run(ctx, p)
				if e != nil || got != php.Int(2*n+5) {
					t.Errorf("worker=%d seed=%d got=%v err=%v", worker, n, got, e)
					return
				}
				if i%3 == 0 {
					e = vm.Reset()
				} else {
					e = vm.ResetForReuse()
				}
				if e != nil {
					t.Error(e)
					return
				}
			}
		}()
	}
	wg.Wait()
}

func TestClassStateInitialization(t *testing.T) {
	for _, fast := range []bool{true, false} {
		vm := php.New(php.WithOptimizations(fast))
		p := classExample(t, `class Lazy {const A=SESSION_CODE; public static int $price=self::A; public int $fee=self::A;}return (new Lazy)->fee;`, true)
		if _, e := vm.Run(ctx, p); !errors.Is(e, php.ErrorKind("Error")) {
			t.Fatal(e)
		}
		must(t, vm.Define("SESSION_CODE", 41))
		v, e := vm.Eval(ctx, `$x=new Lazy(); Lazy::$price=7; return $x->fee+Lazy::$price;`)
		want(t, v, e, php.Int(48))
		for _, src := range []string{
			`class Loop {const A=self::B;const B=self::A;}return Loop::A;`,
			`class Loop {public static $x=self::BAD; const BAD=self::BAD;}return Loop::$x;`,
		} {
			must(t, vm.ResetForReuse())
			p = classExample(t, src, true)
			if _, e := vm.Run(ctx, p); e == nil || !strings.Contains(e.Error(), "circular initializer") {
				t.Fatal(e)
			}
		}
	}
}

func TestClassStateGrowth(t *testing.T) {
	// A PHP reference to the first cell must survive growth of the table.
	var fields, use strings.Builder
	for i := range 48 {
		fmt.Fprintf(&fields, "public static $f%d=%d;", i, i)
		fmt.Fprintf(&use, "$n+=Bag::$f%d;", i)
	}
	p := classExample(t, "class Bag{"+fields.String()+"}$first=&Bag::$f0;$n=0;"+use.String()+"$first=7;return $n+Bag::$f0;", true)
	v, e := php.New().Run(ctx, p)
	want(t, v, e, php.Int(1135))
	if obs := checkPlanBudget(t, p, nil, true); obs.diagnostic != "" {
		t.Fatal(obs)
	}
}
