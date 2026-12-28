package php_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	php "github.com/AliceSync/go-php"
)

// A callback can change the argument, globals, destination and its backing
// storage, retain its argument slice or invoke PHP in turn. None of these
// effects can be hoisted out of the loop or repeated on a fallback.
type nativeTrace struct {
	actions, diagnostic, result string
	stats                       php.Stats
}

func runNativeTrace(t *testing.T, p *php.Program, input php.Value, limits php.Limits, fast bool, action string) nativeTrace {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	vm := php.New(php.WithOptimizations(fast), php.WithLimits(limits))
	var trace nativeTrace
	var events, out strings.Builder
	var saved [][]php.Value
	var snapshot php.Value
	var outer *php.Call
	must(t, vm.Set("items", input))
	must(t, vm.Register("inner", func(c *php.Call, a []php.Value) (php.Value, error) {
		if outer == nil || outer.Context() != nil || outer.SetArg(0, php.Int(9)) == nil {
			t.Fatal("outer callback not suspended")
		}
		if err := c.SetArg(0, php.Int(97)); err != nil {
			return php.Null(), err
		}
		return php.Int(3), nil
	}))
	must(t, vm.Register("op", func(c *php.Call, a []php.Value) (php.Value, error) {
		if len(a) != 1 || c.Context() == nil {
			t.Fatal("bad call")
		}
		if outer != nil && outer.Context() != nil {
			t.Fatal("call reactivated")
		}
		outer = c
		saved = append(saved, a)
		v := a[0]
		encode(v, &events)
		if x, ok := c.Get("x"); ok {
			encode(x, &events)
		}
		if key, ok := c.Get("key"); ok {
			encode(key, &events)
		}
		if len(saved) == 6 {
			switch action {
			case "reenter":
				if _, e := c.Call("mutate"); e != nil {
					return php.Null(), e
				}
				if c.Context() == nil {
					t.Fatal("call not restored")
				}
				if e := c.SetArg(0, php.Int(701)); e != nil {
					return php.Null(), e
				}
			case "replace":
				if e := c.Set("a", php.List(php.Int(-1))); e != nil {
					return php.Null(), e
				}
				if e := c.Set("s", php.Int(800)); e != nil {
					return php.Null(), e
				}
			case "invalid":
				if e := c.Set("a", php.Int(5)); e != nil {
					return php.Null(), e
				}
				if e := c.Set("s", php.List()); e != nil {
					return php.Null(), e
				}
			case "error":
				return php.Null(), errors.New("stopped")
			case "cancel":
				cancel()
			case "panic":
				panic("stopped")
			case "returnArray":
				return php.List(php.Int(11)), nil
			case "returnFloat":
				return php.Float(0.25), nil
			case "snapshot":
				snapshot, _ = c.Get("a")
			case "maxKey":
				x, e := php.Array(php.Pair{Key: php.Int(1<<63 - 1), Value: php.Int(8)})
				if e != nil {
					return php.Null(), e
				}
				if e = c.Set("a", x); e != nil {
					return php.Null(), e
				}
			case "fill":
				if e := c.Set("a", input); e != nil {
					return php.Null(), e
				}
			case "changeInput":
				if e := c.Set("items", php.List(php.Int(-8))); e != nil {
					return php.Null(), e
				}
			}
		}
		if action == "write" || action == "reenter" {
			if e := c.SetArg(0, php.Int(1000+int64(len(saved)))); e != nil {
				return php.Null(), e
			}
		}
		// Neither a retained value nor a write into the exposed slice may
		// change any register. Each invocation has a unique token and slice.
		if action == "overwrite" {
			a[0] = php.Int(-int64(len(saved)))
		}
		return php.Int(v.Int() + 7), nil
	}))
	result, err := vm.Run(ctx, p)
	if err != nil {
		var pe *php.Error
		if !errors.As(err, &pe) || pe.Kind == "InternalError" {
			t.Fatal(err)
		}
		trace.diagnostic = err.Error()
	}
	if outer != nil && (outer.Context() != nil || outer.SetArg(0, php.Int(0)) == nil) {
		t.Fatal("retained callback")
	}
	trace.stats, err = vm.LastStats()
	must(t, err)
	encode(result, &out)
	encode(snapshot, &out)
	for _, name := range []string{"s", "x", "a", "key", "alias", "items"} {
		if v, ok := vm.Get(name); ok {
			out.WriteString(name)
			encode(v, &out)
		}
	}
	for _, a := range saved {
		encode(a[0], &events)
	}
	trace.actions, trace.result = events.String(), out.String()
	return trace
}

func TestNativeLoopWriteback(t *testing.T) {
	const setup = `function mutate() {
        global $x,$a,$s;
        $v=2; $s=inner($v)+$v; $x=-42; $a=[$s];
    }
    $s=1; $a=[];
    `
	items := make([]php.Value, 19)
	for i := range items {
		items[i] = php.Int(int64(i * 3))
	}
	items[7], items[11], items[13] = php.String("16"), php.Null(), php.Float(3.1)
	input := php.List(items...)
	for j, body := range []string{
		`foreach($items as $key=>$x) $a[]=op($x);`,
		`foreach($items as $x) $s+=op($x);`,
		`$alias=&$x;foreach($items as $key=>$x) $a[]=op($x);`,
		`$alias=&$a;foreach($items as $x) $a[]=op($x);`,
		`$s=&$x;foreach($items as $key=>$x) $s+=op($x);`,
		`$key=&$x;foreach($items as $key=>$x) $s+=op($x);`,
		`$x=7;$items[2]=&$x;foreach($items as $key=>$x) $a[]=op($x);`,
		`$s=0;try{foreach($items as $key=>$x) $a[]=op($x);}finally{$s=90;}`,
	} {
		p, e := php.Compile(setup + body + `return [$x,$key,$a,$s];`)
		must(t, e)
		wire, e := p.MarshalBinary()
		must(t, e)
		p, e = php.LoadProgram(wire)
		must(t, e)
		for _, action := range []string{"ok", "write", "reenter", "replace", "invalid", "error", "cancel", "panic", "returnArray", "returnFloat", "changeInput", "overwrite", "snapshot", "maxKey", "fill"} {
			t.Run(fmt.Sprintf("%d/%s", j, action), func(t *testing.T) {
				check := func(l php.Limits) nativeTrace {
					t.Helper()
					want := runNativeTrace(t, p, input, l, false, action)
					got := runNativeTrace(t, p, input, l, true, action)
					if want != got {
						t.Fatalf("limits %+v\nwant %+v\ngot  %+v", l, want, got)
					}
					return want
				}
				ref := check(php.Limits{})
				if (action == "ok" || action == "write" || action == "reenter" || action == "replace" || action == "changeInput" || action == "overwrite") && ref.diagnostic != "" {
					t.Fatal(ref.diagnostic)
				}
				check(php.Limits{MaxDepth: 1})
				check(php.Limits{MaxArray: len(items)})
				if action == "reenter" && j < 2 {
					for n := int64(1); n <= ref.stats.Steps+1; n++ {
						check(php.Limits{MaxSteps: n})
					}
					for m := int64(1); m <= ref.stats.MemoryCharged+1; m += 31 {
						check(php.Limits{MaxMemory: m})
					}
				} else {
					check(php.Limits{MaxSteps: ref.stats.Steps - 1})
					check(php.Limits{MaxMemory: ref.stats.MemoryCharged - 1})
				}
			})
		}
	}
}
