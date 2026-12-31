package php_test

import (
	"context"
	"errors"
	"math"
	"testing"

	php "github.com/AliceSync/go-php"
)

type recordAlias map[string]any
type listAlias []any

func TestHostConversionBounds(t *testing.T) {
	vm := php.New(php.WithLimits(php.Limits{MaxArray: 2, MaxMemory: 4096}))
	// The bad child must not be visited. Preserve any prior global.
	must(t, vm.Set("x", 42))
	bad := make(chan struct{})
	wide := []any{bad, 1, 2}
	for _, x := range []any{wide, listAlias(wide), [3]any{bad, nil, nil}, []int{1, 2, 3}, []int64{1, 2, 3}, []string{"a", "b", "c"}, []php.Value{{}, {}, {}}, []php.Pair{{}, {}, {}},
		map[string]any{"a": bad, "b": 2, "c": 3}, recordAlias{"a": bad, "b": 2, "c": 3}, map[string]int64{"a": 1, "b": 2, "c": 3},
		[]map[string]any{{"a": bad, "b": 2, "c": 3}}, []map[string]any{{"a": bad}, nil, nil},
		[]any{[]any{wide}}, php.List(php.List(php.Int(1), php.Int(2), php.Int(3)))} {
		assertLimit(t, vm.Set("x", x), php.LimitArray, 2, false)
		assertLimit(t, vm.Define("BIG", x), php.LimitArray, 2, false)
		v, err := vm.FromGo(x)
		assertLimit(t, err, php.LimitArray, 2, false)
		if !v.IsNull() {
			t.Fatal("partial result")
		}
	}
	if v, ok := vm.Get("x"); !ok || v != php.Int(42) {
		t.Fatal(v)
	}
	must(t, vm.Define("BIG", 1))
	var dag any = 42
	for range 10 {
		dag = []any{dag, dag}
	}
	assertLimit(t, vm.Set("x", dag), php.LimitMemory, 4096, false)
	assertLimit(t, vm.Set("x", make([]byte, 4097)), php.LimitMemory, 4096, false)
	_, err := php.FromGo(make([]int, php.DefaultLimits().MaxArray+1))
	assertLimit(t, err, php.LimitArray, int64(php.DefaultLimits().MaxArray), false)
}

func TestHostConversionExactCharge(t *testing.T) {
	for _, input := range []any{
		[]map[string]any{{"sku": "a", "n": 1}, {"sku": "b", "n": 2}},
		[]recordAlias{{"sku": "a", "n": 1}, {"sku": "b", "n": 2}},
	} {
		const cost = 3 * (64 + 2*128)
		vm := php.New(php.WithLimits(php.Limits{MaxMemory: cost - 1}))
		_, err := vm.FromGo(input)
		d := assertLimit(t, err, php.LimitMemory, cost-1, false)
		if d.Used != 2*cost/3 || d.Requested != cost/3 {
			t.Fatal(d)
		}
		vm = php.New(php.WithLimits(php.Limits{MaxMemory: cost}))
		v, err := vm.FromGo(input)
		must(t, err)
		if v.Len() != 2 {
			t.Fatal(v)
		}
		must(t, vm.Set("a", input))
	}
}

func TestNativeConversionBudget(t *testing.T) {
	for _, test := range []struct {
		fn   any
		args []php.Value
		kind php.LimitKind
		cap  int64
	}{
		{func() []byte { return make([]byte, 512) }, nil, php.LimitMemory, 256},
		{func() []int { return []int{1, 2, 3} }, nil, php.LimitArray, 2},
		{func() any { return map[string]int64{"a": 1, "b": 2} }, nil, php.LimitMemory, 256},
		{func() php.Value { return php.List(php.Int(1), php.Int(2), php.Int(3)) }, nil, php.LimitArray, 2},
		{func(p []byte) { t.Fatal("called with oversized copy") }, []php.Value{php.String(string(make([]byte, 512)))}, php.LimitMemory, 256},
	} {
		vm := php.New(php.WithLimits(php.Limits{MaxMemory: 256, MaxArray: 2}))
		must(t, vm.Bind("foreign", test.fn))
		_, err := vm.Call(nil, "foreign", test.args...)
		assertLimit(t, err, test.kind, test.cap, false)
		if errors.Is(err, php.ErrHostPanic) {
			t.Error("misclassified budget exhaustion")
		}
	}
	for _, fn := range []any{func([]php.Pair) { t.Fatal("pair copy") }, func([]php.Value) { t.Fatal("value copy") }} {
		vm := php.New(php.WithLimits(php.Limits{MaxMemory: 63}))
		must(t, vm.Bind("foreign", fn))
		_, err := vm.Call(nil, "foreign", php.List(php.Int(1), php.Int(2)))
		assertLimit(t, err, php.LimitMemory, 63, false)
	}
}

func TestCallChargeAndStickyLimits(t *testing.T) {
	for _, kind := range []php.LimitKind{php.LimitArray, php.LimitSteps, php.LimitMemory} {
		vm := php.New(php.WithLimits(php.Limits{MaxMemory: 4096, MaxArray: 2, MaxSteps: 100}))
		var stale *php.Call
		must(t, vm.Bind("work", func(c *php.Call) {
			stale = c
			if !errors.Is(c.Charge(-1, 0), php.ErrInvalidLimits) || !errors.Is(c.Charge(0, -1), php.ErrInvalidLimits) {
				t.Fatal("negative charge allowed")
			}
			before, e := c.Stats()
			must(t, e)
			must(t, c.Charge(3, 10))
			after, e := c.Stats()
			must(t, e)
			if after.MemoryCharged-before.MemoryCharged != 10 || after.Steps-before.Steps != 3 {
				t.Fatal(before, after)
			}
			switch kind {
			case php.LimitArray:
				e = c.Set("x", []int{1, 2, 3})
			case php.LimitSteps:
				e = c.Charge(math.MaxInt64, 0)
			case php.LimitMemory:
				e = c.Charge(0, math.MaxInt64)
			}
			if !errors.Is(e, kind) || !errors.Is(c.Charge(0, 0), kind) {
				t.Fatal(e)
			}
			// Ignore and mutate the error returned to Go. The hard stop
			// must remain internal and win when this callback returns.
			var detail *php.LimitError
			if !errors.As(e, &detail) {
				t.Fatal(e)
			}
			detail.Kind = "modified"
		}))
		_, e := vm.Eval(nil, "try { work(); } catch(Throwable $e) { $side=1; } finally { $side=2; }")
		if !errors.Is(e, kind) || errors.Is(e, php.ErrHostPanic) {
			t.Fatal(e)
		}
		if _, ok := vm.Get("side"); ok {
			t.Fatal("ran handler")
		}
		if !errors.Is(stale.Charge(0, 0), php.ErrCallExpired) {
			t.Fatal("expired charge")
		}
		if _, e = stale.FromGo(1); !errors.Is(e, php.ErrCallExpired) {
			t.Fatal(e)
		}
	}
}

func TestCallChargeCancellation(t *testing.T) {
	vm := php.New()
	c, cancel := context.WithCancel(context.Background())
	defer cancel()
	must(t, vm.Bind("work", func(call *php.Call) {
		cancel()
		if e := call.Charge(0, 0); !errors.Is(e, context.Canceled) {
			t.Fatal(e)
		}
	}))
	if _, e := vm.Call(c, "work"); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
}
