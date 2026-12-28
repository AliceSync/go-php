package php_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"strings"
	"sync"
	"testing"
	"time"

	php "github.com/AliceSync/go-php"
)

var ctx = context.Background()

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
func want(t *testing.T, v php.Value, err error, expected php.Value) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
	if v != expected {
		t.Fatalf("got %s(%q), want %s(%q)", v.Kind(), v, expected.Kind(), expected)
	}
}
func TestScript(t *testing.T) {
	for name, tc := range map[string]struct {
		src   string
		value php.Value
	}{
		"loop":       {`$s=0;for($i=0;$i<1000;$i++){$s+=$i;}return $s;`, php.Int(499500)},
		"precedence": {`return 1 . 2 + 3 * 4 ** 2;`, php.String("150")},
		"class": {`class A { public function __construct(private int $x = 3){} public function f(int $n){return $this->x+=$n;} }
   $a=new A(4);return $a->f(5);`, php.Int(9)},
		"arrow":     {`$k=3; $f=fn($x)=> $k+$x; $k=9;return $f(4);`, php.Int(7)},
		"closures":  {`$i=1; $f=function($x)use(&$i){return $i+=$x;};$f(2);return $f(3);`, php.Int(6)},
		"exception": {`try{throw new Exception("foo",123);} catch(Exception $e){$s=$e->getMessage();}finally{$s.="!";}return $s;`, php.String("foo!")},
		"array":     {`$a=[0,1,[2]];$b=$a;$b[2][0]=4;return $a[2][0]*10+$b[2][0];`, php.Int(24)},
		"sort":      {`$a=[2,10,1];usort($a,fn($a,$b)=>$b<=>$a);return $a[0];`, php.Int(10)},
		"ref":       {`function inc(&$v){++$v;} $a=['x'=>3];inc($a['x']);return $a['x'];`, php.Int(4)},
		"recursive": {`function f($n){return $n<2?$n:f($n-1)+f($n-2);}return f(12);`, php.Int(144)},
		"short":     {`$x=null;return $x?->f(no())->a ?? (true || bad() ? 2 : no());`, php.Int(2)},
		"unpack":    {`function f($x,...$rest){return $x+count($rest);} return f(...[10,2,3]);`, php.Int(12)},
		"global":    {`$i=3;function tick(){global $i;static $n=0;return $i+=++$n;} tick();return tick();`, php.Int(6)},
		"foreach":   {`$s=0; $a=['x'=>3,'y'=>5];foreach($a as $k=>&$v){$v*=2;}unset($v);foreach($a as $v){$s+=$v;}return $s;`, php.Int(16)},
		"match":     {`return match(3){'3'=>false,1,2,3=>true,default=>null};`, php.Bool(true)},
		"str":       {`$a=["x"=>3];return "答：{$a['x']} \u{1F604}";`, php.String("答：3 😄")},
	} {
		t.Run(name, func(t *testing.T) { v, e := php.New().Eval(ctx, tc.src); want(t, v, e, tc.value) })
	}
}
func TestHost(t *testing.T) {
	var output bytes.Buffer
	vm := php.New(php.WithOutput(&output))
	must(t, vm.Set("user", map[string]any{"id": 12, "name": "李"}))
	must(t, vm.Define("LIMIT", 4))
	must(t, vm.Bind("plus", func(a, b int64) int64 { return a + b }))
	must(t, vm.Bind("apply", func(c *php.Call, f php.Value, x int64) (php.Value, error) { return c.Invoke(f, php.Int(x)) }))
	must(t, vm.Register("bump", func(c *php.Call, a []php.Value) (php.Value, error) {
		return php.Bool(true), c.SetArg(0, php.Int(a[0].Int()+1))
	}))
	must(t, vm.Bind("sum", func(ctx context.Context, x ...int64) int64 {
		if ctx == nil {
			t.Fatal("missing Go context")
		}
		var sum int64
		for _, n := range x {
			sum += n
		}
		return sum
	}))
	_, e := vm.Eval(ctx, `<?php
 function price(int $x): int {return PLUS($x,LIMIT);}
 class Cart{public function __construct(private $n){}function total(){return price($this->n);}}
 $n=$user['id'];bump($n);echo $user["name"], "=", apply(fn($x)=>price($x),$n);
 $x=sum(1,2,3);$fn=fn($x)=>$x**2;
 ?>`)
	must(t, e)
	if output.String() != "李=17" {
		t.Fatal(output.String())
	}
	v, ok := vm.Get("x")
	if !ok || v != php.Int(6) {
		t.Fatal(v, ok)
	}
	obj, e := vm.NewObject(ctx, "Cart", php.Int(5))
	must(t, e)
	v, e = vm.CallMethod(ctx, obj, "TOTAL")
	want(t, v, e, php.Int(9))
	fn, _ := vm.Get("fn")
	v, e = vm.Invoke(ctx, fn, php.Int(8))
	want(t, v, e, php.Int(64))
	v, e = vm.Call(ctx, "PRICE", php.Int(10))
	want(t, v, e, php.Int(14))
	if php.New().Set("foreign", php.List(obj)) == nil {
		t.Fatal("foreign object accepted")
	}
	if vm.Register("plus", nil) == nil || vm.Bind("PLUS", func() {}) == nil {
		t.Fatal("bad registration accepted")
	}
}
func TestValues(t *testing.T) {
	a, e := php.Array(php.Pair{Key: php.String("8"), Value: php.Int(1)}, php.Pair{Key: php.Int(8), Value: php.Null()}, php.Pair{Key: php.String("08"), Value: php.Int(3)})
	must(t, e)
	if a.Len() != 2 {
		t.Fatal(a.Len())
	}
	if v, ok := a.Lookup(php.Int(8)); !ok || !v.IsNull() {
		t.Fatal("lost null")
	}
	p := a.Pairs()
	p[0].Value = php.Int(10)
	if v, _ := a.Lookup(php.String("8")); !v.IsNull() {
		t.Fatal("data escaped")
	}
	for _, x := range []any{uint64(math.MaxUint64), make(chan int), map[int]string{}} {
		if _, e := php.FromGo(x); e == nil {
			t.Fatalf("accepted %T", x)
		}
	}
	cyclic := map[string]any{}
	cyclic["cycle"] = cyclic
	if _, e = php.FromGo(cyclic); e == nil {
		t.Fatal("cyclic value accepted")
	}
}
func TestTemplate(t *testing.T) {
	p, e := php.CompileTemplate("template.php", `Hi <?= $name ?>! <?php if($x): ?>y<?php else: ?>n<?php endif ?>`)
	must(t, e)
	var b bytes.Buffer
	vm := php.New(php.WithOutput(&b))
	must(t, vm.Set("name", "李"))
	_, e = vm.Run(ctx, p)
	must(t, e)
	if b.String() != "Hi 李! n" {
		t.Fatal(b.String())
	}
}
func TestLimits(t *testing.T) {
	for _, tc := range []struct {
		src string
		l   php.Limits
	}{
		{`try{while(true){}}catch(Throwable $e){return 1;}`, php.Limits{MaxSteps: 120}},
		{`function f(){f();}f();`, php.Limits{MaxDepth: 8}},
		{`echo "12345";`, php.Limits{MaxOutput: 4}},
		{`$s="x";while(true)$s.=$s;`, php.Limits{MaxMemory: 2048}},
		{`$a=[];for($i=0;$i<10;$i++)$a[]=$i;`, php.Limits{MaxArray: 3}},
		{`$s="a"; $s[999999999]="x";`, php.Limits{MaxMemory: 2000}},
	} {
		vm := php.New(php.WithLimits(tc.l))
		_, e := vm.Eval(ctx, tc.src)
		if !errors.Is(e, php.ErrLimit) {
			t.Fatalf("%s: %v", tc.src, e)
		}
		v, e := vm.Eval(ctx, "return 42;")
		want(t, v, e, php.Int(42))
	}
	c, cancel := context.WithTimeout(ctx, 5*time.Millisecond)
	defer cancel()
	_, e := php.New(php.WithLimits(php.Limits{MaxSteps: 1 << 50})).Eval(c, "while(true);")
	if !errors.Is(e, context.DeadlineExceeded) {
		t.Fatalf("timeout: %v", e)
	}
}

type shortWriter struct{}

func (shortWriter) Write([]byte) (int, error) { return 0, nil }
func TestErrors(t *testing.T) {
	vm := php.New(php.WithOutput(shortWriter{}))
	for _, src := range []string{"echo ;", "function bad( {", "include 'abc';", "eval('1');", "$x = ", "\x60whoami\x60;", "class X { abstract function x(); }", "break;", "1=3;", strings.Repeat("(", 1024)} {
		_, e := php.Compile(src)
		var pe *php.Error
		if !errors.As(e, &pe) || pe.Kind != "ParseError" {
			t.Fatalf("%q: %v", src, e)
		}
	}
	_, e := vm.Eval(ctx, "echo 'hello';")
	if !errors.Is(e, io.ErrShortWrite) {
		t.Fatalf("writer: %v", e)
	}
	must(t, vm.Bind("panic_here", func() { panic("bad") }))
	_, e = vm.Eval(ctx, "\n panic_here();")
	var pe *php.Error
	if !errors.As(e, &pe) || pe.Kind != "HostError" || pe.Line != 2 {
		t.Fatal(e)
	}
	for _, src := range []string{"system('x');", "file_get_contents('secret');", "shell_exec('no');", "1/0;", "sort([2,1]);", "$a=[];$a[[]]=2;", "(new stdClass())->bad();"} {
		_, e := vm.Eval(ctx, src)
		if !errors.As(e, &pe) || pe.Kind == "InternalError" {
			t.Fatalf("%q: %v", src, e)
		}
	}
}
func TestConcurrentPrograms(t *testing.T) {
	p, e := php.Compile(`class A {public static int $v=1; } $a=$in;$a[0]+=$n;return $a[0]+A::$v++;`)
	must(t, e)
	a := php.List(php.Int(42))
	var wg sync.WaitGroup
	for i := 0; i < 128; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			vm := php.New()
			if err := vm.Set("in", a); err != nil {
				t.Error(err)
			}
			if err := vm.Set("n", i); err != nil {
				t.Error(err)
			}
			v, e := vm.Run(ctx, p)
			if e != nil || v != php.Int(int64(43+i)) {
				t.Error(fmt.Sprintf("VM %d: %v %v", i, v, e))
			}
		}(i)
	}
	wg.Wait()
}
