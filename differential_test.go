package php_test

import (
	"context"
	"errors"
	"fmt"
	"math"
	"math/rand"
	"strings"
	"testing"

	php "github.com/AliceSync/go-php"
)

// Compare the exact result (including scalar kinds), diagnostics, visible
// state after failure, and all budget counters against the fallback path.
type observation struct {
	result, diagnostic string
	stats              php.Stats
}

func observe(t testing.TB, p *php.Program, limits php.Limits, fast bool, inputs map[string]php.Value) observation {
	t.Helper()
	var b strings.Builder
	vm := php.New(php.WithLimits(limits), php.WithOptimizations(fast), php.WithOutput(&b))
	for k, v := range inputs {
		mustSet := vm.Set(k, v)
		if mustSet != nil {
			t.Fatal(mustSet)
		}
	}
	v, err := vm.Run(ctx, p)
	stats, e := vm.LastStats()
	if e != nil {
		t.Fatal(e)
	}
	var diag string
	if err != nil {
		var pe *php.Error
		if !errors.As(err, &pe) || pe.Kind == "InternalError" {
			t.Fatal(err)
		}
		diag = err.Error()
	}
	b.WriteString("\nvalue ")
	encode(v, &b)
	for _, k := range []string{"i", "n", "s", "x", "a", "key", "g", "v", "last", "bound", "j", "m", "offset"} {
		if x, ok := vm.Get(k); ok {
			b.WriteString(k + "=")
			encode(x, &b)
		}
	}
	return observation{b.String(), diag, stats}
}
func sameExecution(t testing.TB, p *php.Program, l php.Limits, inputs map[string]php.Value) observation {
	t.Helper()
	expected := observe(t, p, l, false, inputs)
	got := observe(t, p, l, true, inputs)
	if got != expected {
		t.Fatalf("limits %+v\noptimized %+v\nbaseline %+v", l, got, expected)
	}
	return got
}

const generatorPair = `enum Stage:int{case Left=19;case Right=-7;}
 function produce($n,$m){for($i=-7;$i<=$n;++$i){yield $i%$m===1?Stage::Left:Stage::Right;}return $i;}
 $g=produce(87,5);$s=44;foreach($g as $key=>$x){$s+=$x->value;}
 return [$key,$s,$x->value,$g->valid(),$g->getReturn()];`

func TestSpecializedBudgets(t *testing.T) {
	for j, src := range []string{
		`$s=-2;for($i=-4;$i<=84;++$i){$s+=$i;}return [$s,$i];`,
		`$n=93;$s=4;for($i=5;$i<$n;++$i){$s+=($i*17-9)%7;}return $s;`,
		`$a=[6];for($i=1;$i<72;++$i)$a[]=($i*23+6)%71;rsort($a);return $a;`,
		`$s=1;foreach($items as $key=>$x){$s+=$x;}return [$key,$x,$s];`,
		`$a=[];foreach($items as $key=>$x)$a[]=($x*17+9)%312;return [$key,$x,$a];`,
		`function gen(){for($j=-11;$j<77;++$j)yield $j*5+2;return $j;}$g=gen();
  $s=0;foreach($g as $key=>$v){$s+=$v;}return [$key,$v,$s,$g->getReturn()];`,
		generatorPair,
		`$s='';for($i=-3;$i<51;++$i)$s.="x".$i."ab";return $s;`,
		`$s=0;foreach($items as $v){if($v%5==2){$s+=$v;}elseif($v>48){$s-=3;}}return $s;`,
		`final class Tax{function __construct(private int $m){} function calc(int $x):int{return $x*$this->m+3;}}
    $o=new Tax(5);$s=5;foreach($items as $v)$s+=$o->calc($v);return $s;`,
	} {
		t.Run(fmt.Sprint(j), func(t *testing.T) {
			p, err := php.Compile(src)
			must(t, err)
			vs := make([]php.Value, 72)
			for i := range vs {
				vs[i] = php.Int(int64(i*5 - 33))
			}
			inputs := map[string]php.Value{"items": php.List(vs...)}
			ref := sameExecution(t, p, php.Limits{}, inputs)
			if ref.diagnostic != "" {
				t.Fatal(ref)
			}
			for n := int64(1); n <= ref.stats.Steps+1; n += 11 {
				sameExecution(t, p, php.Limits{MaxSteps: n}, inputs)
			}
			for _, n := range []int64{1, 192, 384, 1024, 4096, 5001, ref.stats.MemoryCharged - 1, ref.stats.MemoryCharged} {
				sameExecution(t, p, php.Limits{MaxMemory: n}, inputs)
			}
			for _, n := range []int{1, 2, 3} {
				sameExecution(t, p, php.Limits{MaxDepth: n}, inputs)
			}
		})
	}
}

func TestLoopFallback(t *testing.T) {
	cases := []string{
		`$s=9223372036854775777;for($i=1;$i<101;++$i)$s+=$i;return $s;`,
		`$s=4;for($i=9223372036854775799;$i<9223372036854775807;++$i)$s+=$i;return $s;`,
		`$s=0;for($i=-37;$i<=33;++$i)$s+=$i*9223372036854775807;return $s;`,
		`$s=0;$m=3;$offset=4;for($i=-32;$i<25;++$i)$s+=($i*$m+$offset)%$m;return $s;`,
		`$s=1;for($i=0;$i<13;++$i)$s+=$i*$s;return $s;`,
		`$s=1;$n=&$s;for($i=0;$i<13;++$i)$s+=$i*$n;return $s;`,
		`$s=1;$i=&$s;for($i=0;$i<45;++$i)$s+=$i;return $s;`,
		`$n=9;$s=&$n;for($i=-20;$i<$n;++$i)$s+=$i;return $s;`,
		`$n=9;$i=&$n;$s=5;for($i=0;$i<=$n;++$i)$s+=$i;`,
		`$s=1;for($i=-4;$i<69;++$i)$s+=($i*3+7)%0;`,
		`$s=1;for($i=.5;$i<69;++$i)$s+=$i;return $s;`,
		`$a=[1,4];$b=$a;for($i=0;$i<79;$i++)$a[]=$i;return [$a,$b];`,
		`$a=[12=>7];for($i=0;$i<49;++$i)$a[]=$i;return $a;`,
		`$a=[];for($i=0;$i<71;++$i)$a[]=$i;$s=2;$x=&$s;foreach($a as $x)$s+=$x;return $s;`,
		`$a=[];for($i=0;$i<71;++$i)$a[]=$i;$s=2;$s=&$a[48];foreach($a as $x)$s+=$x;return [$s,$a];`,
		`$a=[];for($i=0;$i<71;++$i)$a[]=$i;$a[45]=1.75;$s=2;foreach($a as $x)$s+=$x;return $s;`,
		`$a=[];for($i=0;$i<71;++$i)$a[]=$i;foreach($a as $x)$a[]=$x*2+4;return $a;`,
		`function g(){for($i=1;$i<120;$i++)yield $i;yield 3;return 91;}$g=g(); $g->current(); $s=0;foreach($g as $v)$s+=$v;return [$s,$v,$g->getReturn()];`,
		`function g(){for($i=1;$i<120;$i++)yield $i;} $g=g();$s=9223372036854774750;foreach($g as $v)$s+=$v; return $s;`,
		`enum E:int{case A=4;} function g(){for($i=0;$i<40;++$i)yield $i%1===0?E::A:self::B;}$s=0;foreach(g() as $x)$s+=$x->value;return $s;`,
		`function g(){try{for($i=0;$i<123;++$i)yield $i;}finally{echo "ok";}}$s=1;foreach(g() as $v)$s+=$v;return $s;`,
	}
	for i, src := range cases {
		t.Run(fmt.Sprint(i), func(t *testing.T) {
			p, e := php.Compile(src)
			must(t, e)
			sameExecution(t, p, php.Limits{MaxSteps: 6500}, nil)
			sameExecution(t, p, php.Limits{MaxArray: 34, MaxSteps: 3000}, nil)
		})
	}
}
func TestRandomRangeBounds(t *testing.T) {
	p, e := php.Compile(`$a=[];for($i=$start;$i<$bound;++$i)$a[]=($i*$m+$offset)%$div;
 $s=$initial;foreach($a as $key=>$x)$s+=$x;return [$s,$key,$x,$i];`)
	must(t, e)
	rng := rand.New(rand.NewSource(4931))
	for j := 0; j < 420; j++ {
		start := int64(rng.Intn(300) - 150)
		m := int64(rng.Intn(801) - 400)
		initial := int64(rng.Intn(101))
		if j%9 == 0 {
			m = math.MinInt64
		}
		if j%13 == 0 {
			initial = math.MaxInt64
		}
		in := map[string]php.Value{"start": php.Int(start), "bound": php.Int(start + int64(rng.Intn(180))),
			"m": php.Int(m), "offset": php.Int(int64(rng.Intn(31) - 16)), "div": php.Int(int64(rng.Intn(23) - 11)), "initial": php.Int(initial)}
		sameExecution(t, p, php.Limits{}, in)
	}
}
func TestFastCancellation(t *testing.T) {
	for _, src := range []string{`$s=0;for($i=0;$i<10000000;++$i)$s+=$i;`, `$a=[];for($i=0;$i<125000;++$i)$a[]=$i;`} {
		p, e := php.Compile(src)
		must(t, e)
		c, cancel := context.WithCancel(ctx)
		check := &checkedContext{Context: c, cancel: cancel}
		vm := php.New()
		_, err := vm.Run(check, p)
		cancel()
		if !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
		s, _ := vm.LastStats()
		if s.Steps > 5000 {
			t.Fatal("late cancellation", s)
		}
	}
}
