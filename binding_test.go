package php_test

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	php "github.com/AliceSync/go-php"
)

func TestCheckedBindingSignatures(t *testing.T) {
	type ctxKey struct{}
	parent := context.WithValue(ctx, ctxKey{}, int64(4))
	fromContext := func(c context.Context) int64 { return c.Value(ctxKey{}).(int64) }
	for i, tc := range []struct {
		fn     any
		arg    string
		result php.Value
	}{
		{func() error { return nil }, "", php.Null()},
		{func(c context.Context) error { return c.Err() }, "", php.Null()},
		{func(c context.Context) int64 { return fromContext(c) }, "", php.Int(4)},
		{func(c context.Context) (int64, error) { return fromContext(c), c.Err() }, "", php.Int(4)},
		{func(c context.Context) (php.Value, error) { return php.Int(fromContext(c)), c.Err() }, "", php.Int(4)},
		{func(int64) error { return nil }, "7", php.Null()},
		{func(n int64) (int64, error) { return n, nil }, "PHP_INT_MAX", php.Int(1<<63 - 1)},
		{func(s string) (int64, error) { return int64(len(s)), nil }, "'abc'", php.Int(3)},
		{func(s string) (php.Value, error) { return php.String(s), nil }, "'abc'", php.String("abc")},
		{func(v php.Value) (php.Value, error) { return v, nil }, "false", php.Bool(false)},
		{func(c context.Context, n int64) int64 { return n + fromContext(c) }, "-7", php.Int(-3)},
		{func(c context.Context, n int64) (int64, error) { return n + fromContext(c), c.Err() }, "7", php.Int(11)},
		{func(c context.Context, s string) int64 { return int64(len(s)) + fromContext(c) }, "'ab'", php.Int(6)},
		{func(c context.Context, s string) (int64, error) { return int64(len(s)) + fromContext(c), c.Err() }, "'ab'", php.Int(6)},
		{func(c context.Context, s string) (php.Value, error) {
			return php.Int(int64(len(s)) + fromContext(c)), c.Err()
		}, "'ab'", php.Int(6)},
		{func(c context.Context, v php.Value) (php.Value, error) { return v, c.Err() }, "null", php.Null()},
	} {
		t.Run(fmt.Sprintf("%d_%T", i, tc.fn), func(t *testing.T) {
			p, e := php.Compile("return check(" + tc.arg + ");")
			must(t, e)
			var stats php.Stats
			for _, fast := range []bool{false, true} {
				vm := php.New(php.WithOptimizations(fast))
				must(t, vm.Bind("check", tc.fn))
				v, e := vm.Run(parent, p)
				want(t, v, e, tc.result)
				now, e := vm.LastStats()
				must(t, e)
				if fast && now != stats {
					t.Fatalf("charge: %+v vs %+v", now, stats)
				}
				stats = now
				if _, e = vm.Eval(parent, "check(1,2);"); !errors.Is(e, php.ErrorKind("HostError")) {
					t.Fatal(e)
				}
			}
		})
	}
}

func TestCheckedBindingParity(t *testing.T) {
	private := errors.New("invoice secret")
	foreign, e := php.New().Eval(ctx, "class ForeignObject{} return new ForeignObject;")
	must(t, e)
	type observation struct {
		result                              php.Value
		calls                               int
		message, diagnostic                 string
		stats                               php.Stats
		secret, aborted, cancelled, limited bool
	}
	for _, action := range []string{"type", "throw", "private", "panic", "cancel", "abort", "foreign", "budget", "ok"} {
		t.Run(action, func(t *testing.T) {
			check := func(fast bool) observation {
				c, cancel := context.WithCancel(ctx)
				defer cancel()
				var o observation
				vm := php.New(php.WithOptimizations(fast), php.WithTimeout(time.Minute), php.WithLimits(php.Limits{MaxMemory: 3072}))
				must(t, vm.Bind("check", func(ctx context.Context, s string) (php.Value, error) {
					o.calls++
					if _, ok := ctx.Deadline(); !ok {
						t.Fatal("deadline lost")
					}
					switch action {
					case "throw":
						return php.Null(), php.Throw("LogicException", "short", 41, private)
					case "private":
						return php.Null(), private
					case "panic":
						panic(private)
					case "cancel":
						cancel()
					case "abort":
						return php.Null(), php.Abort(private)
					case "foreign":
						return foreign, nil
					case "budget":
						return php.Null(), php.Throw("RuntimeException", strings.Repeat("x", 4096), 1, nil)
					}
					return php.String(s), nil
				}))
				arg := "'value'"
				if action == "type" {
					arg = "4"
				}
				v, err := vm.Eval(c, `try{return check(`+arg+`);}catch(Throwable $e){return $e->getMessage().':'.$e->getCode();}`)
				o.result = v
				if err != nil {
					o.message = err.Error()
				}
				last, e := vm.LastError()
				must(t, e)
				if last != nil {
					o.diagnostic = last.Error()
					o.secret = errors.Is(last, private)
				}
				o.cancelled = errors.Is(err, context.Canceled)
				o.aborted = errors.Is(err, php.ErrAborted)
				o.limited = errors.Is(err, php.ErrLimit)
				o.stats, e = vm.LastStats()
				must(t, e)
				return o
			}
			slow, fast := check(false), check(true)
			if !reflect.DeepEqual(fast, slow) || strings.Contains(fast.diagnostic, private.Error()) {
				t.Fatalf("slow=%+v fast=%+v", slow, fast)
			}
			if fast.calls > 1 || fast.calls == 0 && action != "type" || fast.limited != (action == "budget") || fast.cancelled != (action == "cancel") || fast.aborted != (action == "panic" || action == "abort") {
				t.Fatal(fast)
			}
		})
	}
}

func TestCheckedBindingArraySnapshot(t *testing.T) {
	for _, fast := range []bool{true, false} {
		vm := php.New(php.WithOptimizations(fast))
		var saved php.Value
		must(t, vm.Bind("keep", func(v php.Value) (php.Value, error) { saved = v; return v, nil }))
		got, e := vm.Eval(ctx, `$a=['x'=>4]; $b=keep($a); $a['x']=9; $b['x']=13;return $a['x']+$b['x'];`)
		want(t, got, e, php.Int(22))
		if v, ok := saved.Lookup(php.String("x")); !ok || v != php.Int(4) {
			t.Fatal(v, ok)
		}
	}
}
