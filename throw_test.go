package php_test

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	php "github.com/AliceSync/go-php"
)

const throwFixture = `<?php
function bottom($e) {
    throw $e;
}
function inner($n, $e) {
    try {
        if ($n > 0) return inner($n-1, $e);
        return bottom($e);
    } finally { echo $n; }
}
class Handle {
    public static function go($e) { bottom($e); }
    public function invoke($e) { self::go($e); }
    public function __invoke($e) { $this->invoke($e); }
    public function __call($name, $args) { bottom($args[0]); }
}
function sequence($e) {
    try {
        yield "first";
        bottom($e);
    } catch (Exception $caught) {
        yield ($caught === $e) ? "same" : "bad";
        throw $caught;
    } finally { echo "closed"; }
}
function override($e) {
    try { inner(2, $e); } finally { return "ok"; }
}
function replaceError($e) {
    try { bottom($e); } finally { throw new Exception("replacement"); }
}
`

func TestThrowPropagation(t *testing.T) {
	for i, c := range []struct{ body, want string }{
		{`inner(4,$e);`, "same"},
		{`$target = new Handle; $target($e);`, "same"},
		{`Handle::go($e);`, "same"},
		{`$target = new Handle; $target->invoke($e);`, "same"},
		{`$target = new Handle; $target->unknown($e);`, "same"},
		{`$target = [new Handle, 'invoke']; $target($e);`, "same"},
		{`$target = 'Handle::go'; $target($e);`, "same"},
		{`$target = 'bottom'; $target($e);`, "same"},
		{`$target = static function () use ($e) { throw $e; }; $target();`, "same"},
		{`$target = bottom(...); $target($e);`, "same"},
		{`try { bottom($e); } catch (Exception $a) { throw $a; }`, "same"},
		{`try { return 'lost'; } finally { bottom($e); }`, "same"},
		{`return override($e);`, "ok"},
		{`replaceError($e);`, "replacement"},
		{`$g=sequence($e); foreach($g as $v){echo $v;}`, "same"},
		{`$a=[2,3,1]; usort($a, function($a,$b) use ($e) { throw $e; });`, "same"},
		{`$x=match(1){1=>throw $e,default=>0};`, "same"},
	} {
		t.Run(fmt.Sprint(i), func(t *testing.T) {
			p, err := php.CompileFile("throws.php", throwFixture+`
$e=new Exception("first");
try { `+c.body+` }
catch(Exception $caught) { return $e===$caught ? "same" : $caught->getMessage(); }
finally { echo "outer"; }
return "lost";`)
			must(t, err)
			buf, err := p.MarshalBinary()
			must(t, err)
			p, err = php.LoadProgram(buf)
			must(t, err)
			got, err := php.New().Run(ctx, p)
			must(t, err)
			if got.String() != c.want {
				t.Fatalf("got %v, want %s", got, c.want)
			}
			checkPlanBudget(t, p, nil, true)
		})
	}
}

func TestThrowLocationAndRecovery(t *testing.T) {
	p, err := php.CompileFile("throws.php", throwFixture+`
function caller() { inner(6,new Exception("unhandled")); }
function ok() { return 42; }
`)
	must(t, err)
	for _, fast := range []bool{false, true} {
		vm := php.New(php.WithOptimizations(fast))
		_, err := vm.Run(ctx, p)
		must(t, err)
		for i := 0; i < 5; i++ {
			_, err = vm.Call(ctx, "caller")
			var e *php.Error
			if !errors.As(err, &e) || e.File != "throws.php" || e.Line != 2+strings.Count(throwFixture, "\n") || e.Kind != "Exception" || e.Message != "unhandled" {
				t.Fatalf("wrong exception origin %v", err)
			}
			v, err := vm.Call(ctx, "ok")
			must(t, err)
			if v != php.Int(42) {
				t.Fatal(v)
			}
		}
	}
}
