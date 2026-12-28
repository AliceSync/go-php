package php_test

import (
	"errors"
	"strings"
	"testing"

	php "github.com/AliceSync/go-php"
)

func TestPrivateArrayReuse(t *testing.T) {
	vm := php.New()
	p, e := php.Compile(`$a=[];for($i=0;$i<64;$i++)$a[]=64-$i;sort($a);return $a[0];`)
	must(t, e)
	for i := 0; i < 3; i++ {
		v, e := vm.Run(ctx, p)
		want(t, v, e, php.Int(1))
	}
	snapshot, ok := vm.Get("a")
	if !ok {
		t.Fatal("missing snapshot")
	}
	v, e := vm.Eval(ctx, `$b=$a;rsort($a);$c=$a;$a=[];return [$b[0],$c[0],count($a)]===[1,64,0];`)
	want(t, v, e, php.Bool(true))
	for i := 0; i < 64; i++ {
		x, ok := snapshot.Lookup(php.Int(int64(i)))
		if !ok || x.Int() != int64(i+1) {
			t.Fatalf("snapshot[%d] was overwritten", i)
		}
	}
	for _, s := range []string{
		`$a=[];for($i=0;$i<40;$i++)$a[]=$i;$o=(object)['v'=>$a];$a=[];return count($o->v)===40;`,
		`$a=[];for($i=0;$i<40;$i++)$a[]=$i;$copy=fn()=>$a;$a=[];return count($copy())===40;`,
		`$a=[];for($i=0;$i<40;$i++)$a[]=$i;foreach($a as $x){$a=[];}return $x===39;`,
		`$a=[];for($i=0;$i<40;$i++)$a[]=$i;$a[]=$a;return count($a[40])===40;`,
		`$a=[1,2];$r=&$a[0];$a=[];$a[]=3;return $r===1&&$a[0]===3;`,
		`$a=[];for($i=0;$i<40;$i++)$a['x'.$i]=40-$i;sort($a);$a[]=42;return $a[0]===1&&$a[40]===42;`,
		`$a=[];for($i=0;$i<40;$i++)$a[]=$i;$x=&$a;rsort($x);return $a[0]===39;`,
		`$a=[];for($i=0;$i<40;$i++)$a[]=$i;$alias=&$a[39];rsort($a);$alias=42;return $a[0]===42;`,
	} {
		v, e := php.New().Eval(ctx, s)
		want(t, v, e, php.Bool(true))
	}
}
func TestBoundSpecializations(t *testing.T) {
	vm := php.New()
	for name, fn := range map[string]any{
		"i":      func(x int) int { return x + 1 },
		"i2":     func(x, y int) int { return x + y },
		"l":      func(x int64) int64 { return x + 2 },
		"l2":     func(x, y int64) int64 { return x * y },
		"v":      func(x php.Value) php.Value { return x },
		"v2":     func(x, y php.Value) php.Value { return php.List(x, y) },
		"up":     strings.ToUpper,
		"ok":     func(s string) bool { return s == "yes" },
		"broken": func(x int64) int64 { panic("failed") },
	} {
		must(t, vm.Bind(name, fn))
	}
	v, e := vm.Eval(ctx, `return [i(3),i2(2,4),l(5),l2(8,2),v(3),v2(1,'x'),up('abc'),ok('yes')] === [4,6,7,16,3,[1,'x'],'ABC',true];`)
	want(t, v, e, php.Bool(true))
	for _, src := range []string{`i('a');`, `i2(1);`, `l(true);`, `l2('2',3);`, `v();`, `v2(1);`, `up(1);`, `ok(null);`, `broken(1);`} {
		_, e = vm.Eval(ctx, src)
		var pe *php.Error
		if !errors.As(e, &pe) || pe.Kind != "HostError" {
			t.Errorf("%s: %v", src, e)
		}
	}
	foreign, e := php.New().Eval(ctx, `return new stdClass;`)
	must(t, e)
	must(t, vm.Bind("foreign", func(php.Value) php.Value { return foreign }))
	if _, e = vm.Eval(ctx, `return foreign(1);`); e == nil {
		t.Fatal("foreign object escaped validation")
	}
}
func TestNativeLifetime(t *testing.T) {
	vm := php.New()
	var saved [][]php.Value
	var token *php.Call
	var copyToken php.Call
	must(t, vm.Register("inner", func(c *php.Call, a []php.Value) (php.Value, error) {
		if token.Context() != nil || copyToken.Context() != nil {
			t.Error("wrong callback state")
		}
		return a[0], nil
	}))
	must(t, vm.Register("outer", func(c *php.Call, a []php.Value) (php.Value, error) {
		token = c
		copyToken = *c
		saved = append(saved, a)
		x, e := c.Call("inner", a[0])
		if e != nil {
			return php.Null(), e
		}
		if c.Context() != ctx || copyToken.Context() != nil {
			t.Error("call was not restored")
		}
		if e = c.SetArg(0, php.Int(x.Int()+1)); e != nil {
			return php.Null(), e
		}
		return x, nil
	}))
	v, e := vm.Eval(ctx, `$x=7;outer($x);outer($x);return $x;`)
	want(t, v, e, php.Int(9))
	if saved[0][0] != php.Int(7) || saved[1][0] != php.Int(8) || token.Context() != nil || copyToken.Context() != nil {
		t.Fatal("argument or token lifetime")
	}
	saved[1][0] = php.Int(17)
	v, _ = vm.Get("x")
	if v.Int() != 9 {
		t.Fatal("host overwrote VM register")
	}
}
