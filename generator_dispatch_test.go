package php_test

import (
	"testing"

	php "github.com/AliceSync/go-php"
)

func TestGeneratorFinishedIdentity(t *testing.T) {
	vm := php.New()
	_, err := vm.Eval(ctx, `
    function sequence($n){$x=yield 'start'=>$n; if($x<0)throw new Exception("bad");return [$x];}
    `)
	must(t, err)
	start := func(n int64) php.Value {
		t.Helper()
		g, e := vm.Call(ctx, "sequence", php.Int(n))
		must(t, e)
		v, e := vm.CallMethod(ctx, g, "current")
		want(t, v, e, php.Int(n))
		return g
	}
	finished := start(1)
	v, err := vm.CallMethod(ctx, finished, "send", php.Int(17))
	want(t, v, err, php.Null())
	closed := start(2)
	must(t, vm.CloseGenerator(ctx, closed))
	failed := start(3)
	if _, e := vm.CallMethod(ctx, failed, "send", php.Int(-1)); e == nil {
		t.Fatal("expected exception")
	}
	live := start(4)
	for _, g := range []php.Value{finished, closed, failed} {
		if g == live {
			t.Fatal("recycled generator identity")
		}
		for _, method := range []string{"current", "key", "next"} {
			val, e := vm.CallMethod(ctx, g, method)
			want(t, val, e, php.Null())
		}
		val, e := vm.CallMethod(ctx, g, "valid")
		want(t, val, e, php.Bool(false))
		val, e = vm.CallMethod(ctx, g, "send", php.Int(22))
		want(t, val, e, php.Null())
		if _, e = vm.CallMethod(ctx, g, "rewind"); e == nil {
			t.Fatal("rewound a closed generator")
		}
		val, e = vm.CallMethod(ctx, g, "getReturn")
		if g == finished {
			must(t, e)
			if n, ok := val.Lookup(php.Int(0)); !ok || n != php.Int(17) {
				t.Fatal("lost return", val)
			}
		} else if e == nil {
			t.Fatal("closed or failed generator has a result")
		}
	}
	v, err = vm.CallMethod(ctx, live, "current")
	want(t, v, err, php.Int(4))
	must(t, vm.CloseGenerator(ctx, live))
}

func TestGeneratorDispatch(t *testing.T) {
	const src = `
    class Other{function valid(){return 10;} function send($x){return $x+1;}}
    function child(){ $n=yield 3=>4; yield 5=>$n; return 9; }
    function outer(){ return yield from child(); }
    function consume($v){ return $v?->valid() ? $v->sEnD(8) : 0; }
    $g=outer(); $g->rewind();
    $s=$g->key()+$g->CURRENT()+consume($g)+consume(new Other())+consume(null);
    $g->next();
    return $s+$g->getReturn()+($g->valid()?100:0)+($g->key()===null?1:0)+($g->current()===null?1:0);
    `
	p, e := php.Compile(src)
	must(t, e)
	image, e := p.MarshalBinary()
	must(t, e)
	loaded, e := php.LoadProgram(image)
	must(t, e)
	for _, program := range []*php.Program{p, loaded} {
		v, e := php.New().Run(ctx, program)
		want(t, v, e, php.Int(35))
		ref := sameExecution(t, program, php.Limits{}, nil)
		for n := int64(1); n <= ref.stats.Steps+1; n++ {
			sameExecution(t, program, php.Limits{MaxSteps: n}, nil)
		}
		for n := 1; n <= ref.stats.PeakDepth; n++ {
			sameExecution(t, program, php.Limits{MaxDepth: n}, nil)
		}
		for n := int64(1); n <= ref.stats.MemoryCharged; n += 31 {
			sameExecution(t, program, php.Limits{MaxMemory: n}, nil)
		}
	}
}

func TestGeneratorCallFallback(t *testing.T) {
	const setup = `function sequence(){$n=yield 3;yield $n;} $g=sequence();`
	for tail, ok := range map[string]bool{
		`return $g->send(...[7]);`:    true,
		`return $g->send(value:7);`:   true,
		`$m="sEnD";return $g->$m(7);`: true,
		`return $g->send();`:          false,
		`return $g->send(x:7);`:       false,
		`return $g->valid(1);`:        false,
		`return $g->throw(1);`:        false,
	} {
		p, e := php.Compile(setup + tail)
		must(t, e)
		got := sameExecution(t, p, php.Limits{}, nil)
		if ok {
			v, e := php.New().Run(ctx, p)
			want(t, v, e, php.Int(7))
		} else if got.diagnostic == "" {
			t.Fatal("expected error for", tail)
		}
	}
}
