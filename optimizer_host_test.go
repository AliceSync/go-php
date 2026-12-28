package php_test

import (
	"context"
	"fmt"
	php "github.com/AliceSync/go-php"
	"math"
	"reflect"
	"strings"
	"testing"
)

type boundObservation struct {
	calls               []int64
	result, diag, state string
	stats               php.Stats
}

func observeBinding(t *testing.T, p *php.Program, fast bool, limits php.Limits, action string) boundObservation {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var o boundObservation
	vm := php.New(php.WithOptimizations(fast), php.WithLimits(limits))
	input := make([]php.Value, 96)
	for i := range input {
		input[i] = php.Int(int64(i + 1))
	}
	if action == "type" {
		input[44] = php.String("bad")
	}
	must(t, vm.Set("items", php.List(input...)))
	must(t, vm.Bind("price", func(x int64) int64 {
		o.calls = append(o.calls, x)
		if x == 18 {
			switch action {
			case "cancel":
				cancel()
			case "panic":
				panic("stopped")
			case "overflow":
				return math.MaxInt64
			}
		}
		return x * 3
	}))
	got, e := vm.Run(ctx, p)
	if e != nil {
		o.diag = e.Error()
	}
	var b strings.Builder
	encode(got, &b)
	o.result = b.String()
	b.Reset()
	for _, n := range []string{"x", "a", "key", "s"} {
		if v, ok := vm.Get(n); ok {
			encode(v, &b)
		}
	}
	o.state = b.String()
	o.stats, e = vm.LastStats()
	must(t, e)
	return o
}

func TestBoundLoopEffects(t *testing.T) {
	for i, src := range []string{
		`$a=[];foreach($items as $x){$a[]=price($x);}return $a;`,
		`$s=2;foreach($items as $key=>$x){$s+=price($x);}return $s;`,
		`namespace Local; $a=[];foreach($items as $key=>$x){$a[]=price($x);}return $a;`,
	} {
		p, err := php.Compile(src)
		must(t, err)
		b, err := p.MarshalBinary()
		must(t, err)
		p, err = php.LoadProgram(b)
		must(t, err)
		for _, effect := range []string{"ok", "panic", "cancel", "overflow", "type"} {
			t.Run(fmt.Sprint(i, "/", effect), func(t *testing.T) {
				check := func(l php.Limits) boundObservation {
					want := observeBinding(t, p, false, l, effect)
					got := observeBinding(t, p, true, l, effect)
					if !reflect.DeepEqual(want, got) {
						t.Fatalf("limits %+v expected %+v got %+v", l, want, got)
					}
					return want
				}
				ref := check(php.Limits{})
				if effect == "ok" && (ref.diag != "" || len(ref.calls) != 96) {
					t.Fatal(ref)
				}
				if (effect == "panic" || effect == "cancel") && (ref.diag == "" || len(ref.calls) != 18) {
					t.Fatal(ref)
				}
				check(php.Limits{MaxDepth: 1})
				for k := int64(1); k < ref.stats.Steps; k += 3 {
					check(php.Limits{MaxSteps: k})
				}
				for k := int64(1); k < ref.stats.MemoryCharged; k += 61 {
					check(php.Limits{MaxMemory: k})
				}
			})
		}
	}
}
func TestBoundLoopReentry(t *testing.T) {
	vm := php.New()
	var outer *php.Call
	count := 0
	must(t, vm.Bind("twice", func(x int64) int64 {
		count++
		if outer.Context() != nil {
			t.Fatal("outer callback was observable")
		}
		return x * 2
	}))
	must(t, vm.Register("callRule", func(c *php.Call, _ []php.Value) (php.Value, error) {
		outer = c
		v, e := c.Call("rule")
		if c.Context() == nil {
			t.Fatal("outer callback was not restored")
		}
		return v, e
	}))
	got, e := vm.Eval(ctx, `function rule(){$s=0;foreach([1,2,3,4,5,6,7,8,9] as $x)$s+=twice($x);return $s;}return callRule();`)
	want(t, got, e, php.Int(90))
	if count != 9 {
		t.Fatal(count)
	}
}

func TestWarmedLeafLifetime(t *testing.T) {
	vm := php.New()
	for _, factor := range []int64{3, 9, -4} {
		src := fmt.Sprintf("function scale(int $x):int{return $x*%d;}function f(int $x):int{return $x+1;}", factor)
		_, err := vm.Eval(ctx, src)
		must(t, err)
		for j := 0; j < 20; j++ {
			x := int64(j)
			y, e := vm.Call(ctx, "scale", php.Int(x))
			want(t, y, e, php.Int(factor*x))
			if j%6 == 2 {
				y, e = vm.Call(ctx, "f", php.Int(x))
				want(t, y, e, php.Int(x+1))
			}
			if j%5 == 3 {
				y, e = vm.Call(ctx, "\\SCALE", php.Int(x))
				want(t, y, e, php.Int(factor*x))
			}
		}
		c, cancel := context.WithCancel(ctx)
		cancel()
		if _, e := vm.Call(c, "scale", php.Int(1)); e == nil {
			t.Fatal("canceled call succeeded")
		}
		if _, e := vm.Call(ctx, "scale", php.Int(math.MaxInt64)); e == nil {
			t.Fatal("overflow must pass through normal type checking")
		}
		must(t, vm.Reset())
		if _, e := vm.Call(ctx, "scale", php.Int(2)); e == nil {
			t.Fatal("stale cached function")
		}
	}
}

func TestIntegerPairCallbacks(t *testing.T) {
	for i, expr := range []string{
		"charge($row['x'],$row['y'])", "charge(1+2,14/2)", "charge(3,7)", "charge('3',7)",
		"charge(...[3,7])", "charge(unit:3,qty:7)", "charge(3,null)", "charge(charge(1,2),charge(3,4))",
	} {
		p, e := php.Compile("$row=['x'=>3,'y'=>7];return " + expr + ";")
		must(t, e)
		observe := func(fast bool, action string, l php.Limits) boundObservation {
			inner, stop := context.WithCancel(ctx)
			defer stop()
			out := boundObservation{}
			vm := php.New(php.WithOptimizations(fast), php.WithLimits(l))
			must(t, vm.Bind("charge", func(x, y int64) int64 {
				out.calls = append(out.calls, x, y)
				switch action {
				case "cancel":
					stop()
				case "panic":
					panic("pair")
				}
				return x * y
			}))
			v, e := vm.Run(inner, p)
			out.result = fmt.Sprint(v.Kind(), "/", v)
			if e != nil {
				out.diag = e.Error()
			}
			out.stats, e = vm.LastStats()
			must(t, e)
			return out
		}
		for _, action := range []string{"", "panic", "cancel"} {
			check := func(l php.Limits) boundObservation {
				ref := observe(false, action, l)
				if fast := observe(true, action, l); !reflect.DeepEqual(ref, fast) {
					t.Fatalf("case %d action=%s limits=%+v\n%+v\n%+v", i, action, l, ref, fast)
				}
				return ref
			}
			got := check(php.Limits{})
			if i == 0 && action == "" && (got.diag != "" || len(got.calls) != 2 || got.calls[0] != 3 || got.calls[1] != 7) {
				t.Fatal(got)
			}
			for j := int64(1); j <= got.stats.Steps; j++ {
				check(php.Limits{MaxSteps: j})
			}
			check(php.Limits{MaxMemory: got.stats.MemoryCharged - 1})
			check(php.Limits{MaxDepth: 1})
		}
	}
}

func TestPackedValuesSnapshot(t *testing.T) {
	for _, script := range []string{
		"$a=[1,2,3];$b=array_values($a);$b[0]=55;return [$a,$b];",
		"$a=[1,2,3];unset($a[2]);$b=array_values($a);$b[]=5;return [$a,$b];",
		"$n=1;$a=[&$n,3];$b=array_values($a);$n=7;return [$a,$b];",
		"$a=['7'=>9,7=>2,'11'=>3,'08'=>1,null=>4,''=>2];$b=[...$a];return [$a,$b,array_values($a)];",
		"$a=[1,2,3];$b=array_values($a);foreach($a as &$v)$v+=2;unset($v);return [$a,$b];",
	} {
		p, e := php.Compile(script)
		must(t, e)
		v := checkPlanBudget(t, p, nil, true)
		if v.diagnostic != "" {
			t.Fatal(v)
		}
	}
}
