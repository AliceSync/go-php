package php_test

import (
	"errors"
	"testing"

	php "github.com/AliceSync/go-php"
)

func TestGeneratorFirstClassMethod(t *testing.T) {
	const makeSeq = `function seq(){ $n = yield 5; yield $n; return 9; } $g=seq(); `
	for _, fast := range []bool{false, true} {
		vm := php.New(php.WithOptimizations(fast))
		v, e := vm.Eval(ctx, makeSeq+`
 $current=$g->CUrrEnT(...); $send=$g->SeNd(...); $result=$g->getReturn(...);
 $x=$current(); $y=$send(value:7); $g->next();
 return $x+$y+$result()+($current()===null?1:0);`)
		want(t, v, e, php.Int(22))
		for tail, kind := range map[string]string{
			`$f=$g->send(...); return $f();`:      "ArgumentCountError",
			`$f=$g->valid(...); return $f(1);`:    "ArgumentCountError",
			`$f=$g->send(...); return $f(bad:1);`: "Error",
			`$f=$g->throw(...); return $f(1);`:    "TypeError",
			`return $g->unknown(...);`:            "Error",
		} {
			_, e = php.New(php.WithOptimizations(fast)).Eval(ctx, makeSeq+tail)
			var pe *php.Error
			if !errors.As(e, &pe) || pe.Kind != kind {
				t.Fatalf("%s: expected %s, got %v", tail, kind, e)
			}
		}
	}
}

func TestEnumFirstClassMethod(t *testing.T) {
	const src = `enum Color:int {case Red=1;case Green=2;}
 $cases=Color::CaSeS(...);$lookup=Color::FrOm(...);$maybe=Color::tRyFrOm(...);
 return count($cases())+($lookup(2)===Color::Green?10:0)+($maybe(value:9)===null?20:0);`
	for _, fast := range []bool{false, true} {
		v, e := php.New(php.WithOptimizations(fast)).Eval(ctx, src)
		want(t, v, e, php.Int(32))
	}
}
