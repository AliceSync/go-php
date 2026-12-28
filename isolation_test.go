package php_test

import (
	"bytes"
	"errors"
	"fmt"
	"runtime"
	"sync"
	"testing"

	php "github.com/AliceSync/go-php"
)

// Every worker uses the same code, module registry and immutable input, but
// intentionally uses the same names for all of its mutable private state.
func TestVMIsolationStress(t *testing.T) {
	modules, e := php.CompileModules(map[string]string{
		"types.php": `
   enum Flag:int{case Ready=9;case Closed=0;}
   class Store{private static int $n=0;static function tick(){return ++self::$n;}}
   function stream($id){for($i=1;;$i++)yield $id+$i;}
   function turn($id,$k){
     global $base,$stream,$next,$visits,$flag;
     static $count=0;
     $stream->next();
     $prev=$base[0]++;
     return [$visits,++$count,Store::tick(),$next(),hostID(),TENANT,
      $flag===Flag::from(9),$stream->current(),$prev]
      ===[1,$k,$k,$k,$id,$id,true,$id+$k+1,$id+$k-1];
   }
   $visits=($visits??0)+1;echo hostID();
   `,
	})
	must(t, e)
	p, e := php.Compile(`
  require_once 'types.php';require_one './types.php';
  $base=$input;$base[0]=hostID();
  $stream=stream(TENANT);$flag=Flag::Ready;
  $next=function(){static $n=0;return ++$n;};
  return $visits===1 && $stream->current()===TENANT+1;
 `)
	must(t, e)
	shared := php.List(php.Int(-1), php.Int(10))
	workers, rounds := 128, 128
	if testing.Short() {
		workers, rounds = 16, 16
	}
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := 1; i <= workers; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			var output bytes.Buffer
			vm := php.New(php.WithModules(modules), php.WithOutput(&output))
			if e := vm.Bind("hostID", func() int { return id }); e != nil {
				t.Error(e)
				return
			}
			<-start
			for epoch := 0; epoch < 2; epoch++ {
				if e := vm.Define("TENANT", id); e != nil {
					t.Error(e)
					return
				}
				if e := vm.Set("input", shared); e != nil {
					t.Error(e)
					return
				}
				if v, e := vm.Run(ctx, p); e != nil || !v.Bool() {
					t.Errorf("vm=%d startup: %v %v", id, v, e)
					return
				}
				s, e := vm.LastStats()
				if e != nil || s.ModulesLoaded != 1 || s.OutputBytes != int64(output.Len()) || output.String() != fmt.Sprint(id) {
					t.Errorf("vm=%d output=%q stats=%+v: %v", id, output.String(), s, e)
					return
				}
				for k := 1; k <= rounds; k++ {
					v, e := vm.Call(ctx, "turn", php.Int(int64(id)), php.Int(int64(k)))
					if e != nil || v != php.Bool(true) {
						t.Errorf("vm=%d epoch=%d k=%d: %v %v", id, epoch, k, v, e)
						return
					}
				}
				if e := vm.Reset(); e != nil {
					t.Error(e)
					return
				}
				if _, ok := vm.Get("base"); ok {
					t.Errorf("vm=%d state survived reset", id)
					return
				}
				output.Reset()
			}
		}(i)
	}
	close(start)
	wg.Wait()
	if x, ok := shared.Lookup(php.Int(0)); !ok || x.Int() != -1 {
		t.Fatal("shared array changed")
	}
	t.Logf("%d VMs, two epochs, %d stateful calls, GOMAXPROCS=%d", workers, 2*workers*rounds, runtime.GOMAXPROCS(0))
}

func TestVMHandleIsolation(t *testing.T) {
	a, b := php.New(), php.New()
	set, e := a.Eval(ctx, `enum State{case On;} function g(){yield 1;}
 $n=4; $refs=[&$n];$cycle=[];$cycle[]=&$cycle;
 return [new stdClass,fn()=>4,g(),State::On,$refs,$cycle];`)
	must(t, e)
	for _, vm := range []*php.VM{b, a} {
		if vm == a {
			must(t, vm.Reset())
		}
		for i, p := range set.Pairs() {
			for _, x := range []php.Value{p.Value, php.List(php.List(p.Value))} {
				if e := vm.Set("foreign", x); e == nil {
					t.Fatalf("foreign %d imported through Set", i)
				}
				if e := vm.Define("K", x); e == nil {
					t.Fatalf("foreign %d imported through Define", i)
				}
				if _, e := vm.Call(ctx, "gettype", x); e == nil {
					t.Fatalf("foreign %d imported as argument", i)
				}
			}
		}
		g, _ := set.Lookup(php.Int(2))
		if _, _, _, e := vm.Next(ctx, g); e == nil {
			t.Fatal("foreign generator resumed")
		}
		if e := vm.CloseGenerator(ctx, g); e == nil {
			t.Fatal("foreign generator closed")
		}
		if e := vm.Register("bad", func(*php.Call, []php.Value) (php.Value, error) { return set, nil }); e != nil {
			t.Fatal(e)
		}
		if _, e := vm.Call(ctx, "bad"); e == nil {
			t.Fatal("foreign return accepted")
		}
	}
}
func TestBusyVMIsolation(t *testing.T) {
	a, b := php.New(), php.New()
	entered, leave := make(chan struct{}), make(chan struct{})
	done := make(chan error, 1)
	must(t, a.Bind("hold", func() { close(entered); <-leave }))
	go func() { _, err := a.Eval(ctx, "hold();"); done <- err }()
	<-entered
	defer func() { close(leave); must(t, <-done) }()
	for i := 0; i < 100; i++ {
		_, evalErr := a.Eval(ctx, "return 0;")
		_, statsErr := a.LastStats()
		_, _, _, nextErr := a.Next(ctx, php.Null())
		for _, e := range []error{evalErr, statsErr, nextErr, a.Reset(), a.Set("x", 1), a.Register("f", nil)} {
			if !errors.Is(e, php.ErrBusy) {
				t.Fatal("concurrent entry", e)
			}
		}
		v, e := b.Eval(ctx, "return 42;")
		want(t, v, e, php.Int(42))
	}
}
func TestVMBudgetIsolation(t *testing.T) {
	p, e := php.Compile(`$s=0;for($i=1;$i<=100;$i++)$s+=$i;return $s;`)
	must(t, e)
	var wg sync.WaitGroup
	for id := 0; id < 64; id++ {
		wg.Add(1)
		go func(small bool) {
			defer wg.Done()
			steps := int64(2000)
			if small {
				steps = 20
			}
			vm := php.New(php.WithLimits(php.Limits{MaxSteps: steps}))
			for i := 0; i < 50; i++ {
				v, e := vm.Run(ctx, p)
				if small && !errors.Is(e, php.ErrLimit) || !small && (e != nil || v != php.Int(5050)) {
					t.Errorf("small=%v: %v %v", small, v, e)
					return
				}
			}
		}(id%2 == 0)
	}
	wg.Wait()
}
