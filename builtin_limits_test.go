package php_test

import (
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"testing"

	php "github.com/AliceSync/go-php"
)

func TestBuiltinOptimizerBudget(t *testing.T) {
	var ints [267]php.Value
	for i := range ints {
		ints[i] = php.Int(int64(i - 40))
	}
	for i, src := range []string{
		`return array_sum($items);`,
		`return array_sum(array_map(static fn($x)=>$x*3+1,$items));`,
		`return array_reduce($items,static fn($p,$x)=>$p+$x,0);`,
		`return array_sum(array_filter($items,static fn($x)=>$x%2));`,
		`$a=array_slice($items,-9,6);return array_reverse(array:$a);`,
		`$n=0;$x=str_replace(count:$n,search:'a',subject:'a,baa',replace:'x');return [$x,$n];`,
		`return array_sum(array_map('intval',array_slice(array:$items,offset:3,preserve_keys:true)));`,
		`$i=0;$g=function()use(&$i){while($i<15)yield $i++;};return iterator_to_array($g(),false);`,
	} {
		t.Run(fmt.Sprint(i), func(t *testing.T) {
			p, e := php.Compile(src)
			must(t, e)
			b, e := p.MarshalBinary()
			must(t, e)
			p, e = php.LoadProgram(b)
			must(t, e)
			in := map[string]php.Value{"items": php.List(ints[:]...)}
			ref := sameExecution(t, p, php.Limits{}, in)
			if ref.diagnostic != "" {
				t.Fatal(ref)
			}
			for _, n := range []int64{1, 3, 7, 24, 63, 254, 255, 256, 257, 258, 511, 512, 513, 719, ref.stats.Steps - 1, ref.stats.Steps} {
				sameExecution(t, p, php.Limits{MaxSteps: n}, in)
			}
			for _, n := range []int64{192, 512, 16384, 35000, ref.stats.MemoryCharged - 1, ref.stats.MemoryCharged} {
				sameExecution(t, p, php.Limits{MaxMemory: n}, in)
			}
			for _, n := range []int{1, 2, 3} {
				sameExecution(t, p, php.Limits{MaxDepth: n}, in)
			}
			for _, v := range []php.Value{php.Int(math.MaxInt64), php.Int(math.MinInt64), php.Float(4.5), php.String("1"), php.Null()} {
				changed := ints
				changed[99] = v
				in["items"] = php.List(changed[:]...)
				sameExecution(t, p, php.Limits{}, in)
			}
		})
	}
}

func TestBuiltinNestedCallbackLimits(t *testing.T) {
	for _, fast := range []bool{false, true} {
		vm := php.New(php.WithOptimizations(fast), php.WithLimits(php.Limits{MaxDepth: 2}))
		ctx := context.Background()
		got, err := vm.Eval(ctx, `return array_map("array_map", ["strlen"], [["xy"]]) === [[2]];`)
		if err != nil || got != php.Bool(true) {
			t.Fatal(got, err)
		}
		stats, err := vm.LastStats()
		if err != nil || stats.PeakDepth != 2 {
			t.Fatal(stats, err)
		}
		_, err = vm.Eval(ctx, `try {return array_map('array_map',['array_map'],[['strlen']],[[['ok']]]);} catch(Throwable $t) { return 0; }`)
		if !errors.Is(err, php.ErrLimit) {
			t.Fatalf("nested builtin call: %v", err)
		}
		got, err = vm.Eval(ctx, `return array_reduce([3],fn($a,$v)=>$a+$v,1);`)
		if err != nil || got != php.Int(4) {
			t.Fatal(got, err)
		}
	}
}

func TestBuiltinDiagnostics(t *testing.T) {
	for _, tc := range []struct {
		src      string
		level    php.DiagnosticLevel
		category php.DiagnosticCategory
	}{
		{`$a=[];$a[]=&$a;count($a, COUNT_RECURSIVE);`, php.DiagnosticWarning, php.DiagnosticCountRecursion},
		{`array_sum(['2kg']);`, php.DiagnosticWarning, php.DiagnosticNonNumeric},
		{`trim('abc','z..a');`, php.DiagnosticWarning, php.DiagnosticTrimRange},
		{`array_flip([false]);`, php.DiagnosticWarning, php.DiagnosticInvalidArrayValue},
		{`array_map(function(&$n){return $n;},[1]);`, php.DiagnosticWarning, php.DiagnosticByReference},
		{`$g=static function(){yield 1;};$f=static function(&$x){$x++;};$f(...$g());`, php.DiagnosticWarning, php.DiagnosticByReference},
		{`$g=static function(){yield 'array'=>[2,1];};sort(...$g());`, php.DiagnosticWarning, php.DiagnosticByReference},
		{`intdiv(2.9,1);`, php.DiagnosticNotice, php.DiagnosticLossyConversion},
		{`strlen(null);`, php.DiagnosticNotice, php.DiagnosticDeprecatedNull},
		{`sprintf('%.80f',1.2);`, php.DiagnosticNotice, php.DiagnosticFormatPrecision},
		{`sprintf('%u',1e22);`, php.DiagnosticWarning, php.DiagnosticNumericCast},
		{`sprintf('%f',new stdClass());`, php.DiagnosticWarning, php.DiagnosticNumericCast},
		{`class Box implements ArrayAccess {function offsetExists($k):bool{return true;}function offsetGet($k):mixed{return [1];}function offsetSet($k,$v):void{}function offsetUnset($k):void{}}$b=new Box();$b[0][0]=2;`, php.DiagnosticNotice, php.DiagnosticIndirectModification},
	} {
		t.Run(tc.category.String(), func(t *testing.T) {
			for _, promote := range []bool{false, true} {
				var seen []php.Diagnostic
				cfg := php.DiagnosticConfig{Observe: func(_ context.Context, d php.Diagnostic) { seen = append(seen, d) }}
				if promote {
					cfg.Promote = tc.level
				}
				vm := php.New(php.WithDiagnostics(cfg))
				v, e := vm.Eval(context.Background(), `try{`+tc.src+`return false;}catch(RuntimeException $e){return true;}`)
				want := []php.Diagnostic{{Level: tc.level, Category: tc.category, Line: 1}}
				if e != nil || v != php.Bool(promote) || !slices.Equal(seen, want) {
					t.Fatal(v, e, seen)
				}
				last, e := vm.LastError()
				if e != nil || (last != nil) != promote || promote && !errors.Is(last, php.ErrorKind("RuntimeException")) {
					t.Fatal(last, e)
				}
			}
		})
	}
}

func TestBuiltinCancellation(t *testing.T) {
	const n = 1 << 20
	full := php.String(strings.Repeat("a", n))
	s := php.String
	for _, tc := range []struct {
		name string
		args []php.Value
	}{
		{"trim", []php.Value{full, s("a")}},
		{"intval", []php.Value{s(strings.Repeat(" ", n) + "7"), php.Int(16)}},
		{"intval", []php.Value{s(strings.Repeat("0", n) + "9"), php.Int(16)}},
		{"sprintf", []php.Value{s("%" + strings.Repeat("0", n) + "d"), php.Int(1)}},
		{"str_replace", []php.Value{s("x"), full, s("x")}},
		{"number_format", []php.Value{php.Int(1), php.Int(1), full}},
		{"mb_strpos", []php.Value{full, s("xyz")}},
		{"mb_strpos", []php.Value{full, s("a"), php.Int(n - 1)}},
		{"mb_strpos", []php.Value{full, s("a"), php.Int(-n)}},
		{"mb_strpos", []php.Value{full, s("a"), php.Int(-1)}},
		{"mb_strtolower", []php.Value{s("AΣ" + strings.Repeat("\u0300", n/2))}},
		{"explode", []php.Value{s("z"), full}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			base, cancel := context.WithCancel(context.Background())
			defer cancel()
			ctx := &checkedContext{Context: base, cancel: cancel}
			vm := php.New()
			if _, err := vm.Call(ctx, tc.name, tc.args...); !errors.Is(err, context.Canceled) {
				t.Fatalf("polls=%d error=%v", ctx.checks.Load(), err)
			}
			if v, e := vm.Call(context.Background(), "strlen", s("ok")); e != nil || v != php.Int(2) {
				t.Fatal(v, e)
			}
		})
	}
}

func TestBuiltinAmplification(t *testing.T) {
	for _, src := range []string{
		`return sprintf('%2147483647s','x');`,
		`return sprintf('%*s',2147483647,'x');`,
		`return number_format(1,2147483647);`,
		`return str_replace(['a','a','a','a','a'], 'aaaaaaaaaa', 'aaaaa');`,
		`return array_map(null,[1],[2],[3],[4]);`,
		`function g(){while(true)yield 5;} return iterator_count(g());`,
		`function g(){while(true)yield 5;} return iterator_to_array(g());`,
		`class C implements Countable {function count():int {return count($this);}}return count(new C);`,
		`class I implements IteratorAggregate {function getIterator():Traversable{return new I;}} return iterator_count(new I);`,
	} {
		p, e := php.Compile("try {" + src + "} catch (Throwable $e) {return 0;}")
		must(t, e)
		l := php.Limits{MaxSteps: 4096, MaxArray: 3, MaxDepth: 12, MaxMemory: 65536}
		if strings.Contains(src, "str_replace") {
			l.MaxArray = 16
		}
		for _, fast := range []bool{true, false} {
			vm := php.New(php.WithLimits(l), php.WithOptimizations(fast))
			if _, e = vm.Run(context.Background(), p); !errors.Is(e, php.ErrLimit) {
				t.Errorf("%s fast=%t: %v", src, fast, e)
			}
		}
	}
}

func TestBuiltinThrowablePrivacy(t *testing.T) {
	ctx := context.Background()
	secret := errors.New("private database address")
	for _, fast := range []bool{true, false} {
		vm := php.New(php.WithOptimizations(fast))
		must(t, vm.Bind("charge_card", func(token string) error {
			return fmt.Errorf("private wrapper %s: %w", token, php.Throw("InvalidArgumentException", "card rejected", 422, secret))
		}))
		p, e := php.CompileFile("checkout.php", `<?php
function submit($key) {charge_card($key);}
try {submit("private card number");}
catch (Throwable $e) {
    $outer=new RuntimeException("order failed",1,$e);
    return $outer->__toString()."|".(string)$e."|".json_encode($e->getTrace());
}`)
		must(t, e)
		result, e := vm.Run(ctx, p)
		must(t, e)
		s := result.String()
		if strings.Contains(s, "private") || !strings.Contains(s, "InvalidArgumentException: card rejected in checkout.php:2") ||
			!strings.Contains(s, "Next RuntimeException: order failed in checkout.php:5") || !strings.Contains(s, "submit()") {
			t.Fatalf("unexpected public trace: %q", s)
		}
		last, e := vm.LastError()
		must(t, e)
		if last == nil || !errors.Is(last, secret) {
			t.Fatalf("Go cause was lost: %v", last)
		}
	}
}

func TestBuiltinThrowableBudget(t *testing.T) {
	p, e := php.Compile(`$p=null;
        for ($i=0;$i<50;$i++) $p=new RuntimeException($s,0,$p);
        try {return (string)$p;}catch(Throwable $e){return 'caught';}`)
	must(t, e)
	input := map[string]php.Value{"s": php.String(strings.Repeat("x", 4096))}
	for _, fast := range []bool{true, false} {
		vm := php.New(php.WithOptimizations(fast), php.WithLimits(php.Limits{MaxMemory: 96 << 10}))
		must(t, vm.Set("s", input["s"]))
		_, e = vm.Run(context.Background(), p)
		if !errors.Is(e, php.ErrLimit) {
			t.Fatal(e)
		}
	}
	sameExecution(t, p, php.Limits{}, input)
}
