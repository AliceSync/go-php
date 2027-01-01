package php_test

import (
	"context"
	"errors"
	"testing"
	"time"

	php "github.com/AliceSync/go-php"
	"github.com/AliceSync/go-php/pool"
)

func limitedContext(t *testing.T, parent context.Context, l php.Limits) context.Context {
	t.Helper()
	c, err := php.WithRunLimits(parent, l)
	must(t, err)
	return c
}

func assertLimit(t *testing.T, err error, kind php.LimitKind, cap int64, request bool) *php.LimitError {
	t.Helper()
	var d *php.LimitError
	var e *php.Error
	if !errors.Is(err, php.ErrLimit) || !errors.Is(err, kind) || !errors.As(err, &d) || !errors.As(err, &e) || e.Catchable() ||
		d.Kind != kind || d.Limit != cap || d.Request != request || d.Used < 0 || d.Used > cap || d.Requested <= cap-d.Used {
		t.Fatalf("want %v cap=%d request=%v, got %v (%+v)", kind, cap, request, err, d)
	}
	return d
}

func TestCheckedConfiguration(t *testing.T) {
	cause := errors.New("private option failure")
	broken := func(*php.VM) { panic(cause) }
	expectContained(t, cause, func() error {
		vm, err := php.NewChecked(broken)
		if vm != nil {
			t.Fatal("partial VM")
		}
		return err
	})
	vm := php.New(broken)
	expectContained(t, cause, func() error { _, err := vm.Limits(); return err })
	expectContained(t, cause, func() error { _, err := vm.Eval(nil, "return 1;"); return err })
	expectContained(t, cause, func() error { _, err := vm.Call(nil, "strlen", php.String("x")); return err })
	if vm, err := php.NewChecked(nil); vm != nil || !errors.Is(err, php.ErrInvalidOption) {
		t.Fatal(err)
	}
	for _, l := range []php.Limits{{MaxSteps: -1}, {MaxDepth: -1}, {MaxOutput: -1}, {MaxMemory: -1}, {MaxArray: -1}, {Timeout: -1}} {
		if !errors.Is(l.Validate(), php.ErrInvalidLimits) {
			t.Fatal(l)
		}
		if vm, err := php.NewChecked(php.WithLimits(l)); vm != nil || !errors.Is(err, php.ErrInvalidLimits) {
			t.Fatal(l, err)
		}
		if _, err := php.New(php.WithLimits(l)).Eval(nil, "return 1;"); !errors.Is(err, php.ErrInvalidLimits) {
			t.Fatal(l, err)
		}
		if c, err := php.WithRunLimits(nil, l); c != nil || !errors.Is(err, php.ErrInvalidLimits) {
			t.Fatal(l, err)
		}
	}
	for _, vm := range []*php.VM{nil, new(php.VM)} {
		if _, err := vm.Eval(nil, "return 42;"); !errors.Is(err, php.ErrUninitialized) {
			t.Fatal(err)
		}
	}
	vm, err := php.NewChecked(php.WithLimits(php.Limits{MaxDepth: 2048}))
	must(t, err)
	got, err := vm.Limits()
	must(t, err)
	want := php.DefaultLimits()
	want.MaxDepth = 1024
	if got != want {
		t.Fatal(got)
	}
}
func TestRunLimitDetailsAndRestoration(t *testing.T) {
	for _, fast := range []bool{true, false} {
		for _, tc := range []struct {
			kind php.LimitKind
			l    php.Limits
			cap  int64
			src  string
		}{
			{php.LimitSteps, php.Limits{MaxSteps: 17}, 17, "while(true){}"},
			{php.LimitMemory, php.Limits{MaxMemory: 100}, 100, "return [1,2,3];"},
			{php.LimitOutput, php.Limits{MaxOutput: 4}, 4, "echo 'a'; echo 'bcde';"},
			{php.LimitArray, php.Limits{MaxArray: 2}, 2, "return [1,2,3];"},
			{php.LimitArray, php.Limits{MaxArray: 2}, 2, "$a=[1,2];$a[]=3;"},
			{php.LimitArray, php.Limits{MaxArray: 2}, 2, "return explode(',', 'a,b,c');"},
			{php.LimitArray, php.Limits{MaxArray: 2}, 2, "return json_decode('{\"a\":0,\"b\":0,\"c\":0}');"},
			{php.LimitDepth, php.Limits{MaxDepth: 2}, 2, "function f(){f();} f();"},
		} {
			t.Run(string(tc.kind), func(t *testing.T) {
				vm := php.New(php.WithOptimizations(fast))
				ctx, h := php.WithExecution(limitedContext(t, nil, tc.l))
				v, err := vm.Eval(ctx, "try {"+tc.src+"} catch(Throwable $e){ $side=1; } finally { $side=2; }")
				d := assertLimit(t, err, tc.kind, tc.cap, false)
				if !v.IsNull() {
					t.Fatal(v)
				}
				if _, ok := vm.Get("side"); ok {
					t.Fatal("hard stop intercepted")
				}
				select {
				case <-h.Done():
				default:
					t.Fatal("leaked handle")
				}
				d.Limit = 0
				last, e := vm.LastError()
				must(t, e)
				assertLimit(t, last, tc.kind, tc.cap, false)
				limits, e := vm.Limits()
				must(t, e)
				if limits != php.DefaultLimits() {
					t.Fatal(limits)
				}
				got, e := vm.Eval(nil, "return 42;")
				want(t, got, e, php.Int(42))
			})
		}
	}
}
func TestRunLimitIntersection(t *testing.T) {
	vm := php.New(php.WithLimits(php.Limits{MaxSteps: 500, MaxArray: 4, Timeout: time.Minute}))
	req := newRequest(t, php.RequestLimits{MaxSteps: 400, MaxOutput: 5, MaxExecutions: 2})
	c := limitedContext(t, req.Context(), php.Limits{MaxOutput: 10, MaxSteps: 401, MaxDepth: 8, MaxArray: 100, Timeout: time.Second})
	c = limitedContext(t, c, php.Limits{MaxOutput: 50, MaxSteps: 2000, MaxDepth: 99, Timeout: time.Hour})
	var stale *php.Call
	must(t, vm.Bind("probe", func(call *php.Call) {
		stale = call
		l, e := call.Limits()
		must(t, e)
		s, e := call.Stats()
		must(t, e)
		if l.MaxArray != 4 || l.MaxDepth != 8 || l.Timeout != time.Second || l.MaxSteps != 400 || l.MaxOutput != 5 || s.Steps < 1 || s.PeakDepth != 2 {
			t.Fatal(l, s)
		}
		if _, e := vm.Limits(); !errors.Is(e, php.ErrBusy) {
			t.Fatal(e)
		}
	}))
	_, e := vm.Eval(c, "probe();echo '12345';")
	must(t, e)
	if _, e := stale.Limits(); !errors.Is(e, php.ErrCallExpired) {
		t.Fatal(e)
	}
	if _, e := stale.Stats(); !errors.Is(e, php.ErrCallExpired) {
		t.Fatal(e)
	}
	_, e = vm.Eval(c, "echo 'x';")
	d := assertLimit(t, e, php.LimitOutput, 5, true)
	if d.Used != 5 || d.Requested != 1 {
		t.Fatal(d)
	}
	_, e = vm.Eval(c, "return 42;")
	assertLimit(t, e, php.LimitExecutions, 2, true)
	v, e := vm.Eval(nil, "echo 'done'; return 1;")
	want(t, v, e, php.Int(1))
}

func TestRunLimitPoolInput(t *testing.T) {
	p, e := php.Compile("return count($input[0]);")
	must(t, e)
	slots, e := pool.New(pool.Config{Program: p, Size: 1})
	must(t, e)
	v := php.List(php.List(php.Int(0), php.Int(1), php.Int(2)))
	c := limitedContext(t, nil, php.Limits{MaxArray: 2})
	for range 3 {
		r, err := slots.Run(c, v, func(php.Value) error { t.Fatal("read called"); return nil })
		assertLimit(t, err, php.LimitArray, 2, false)
		assertLimit(t, r.LastError, php.LimitArray, 2, false)
		_, e = slots.Run(nil, v, func(x php.Value) error {
			if x != php.Int(3) {
				t.Error(x)
			}
			return nil
		})
		must(t, e)
	}
	if s := slots.Stats(); s.Completed != 3 || s.Failed != 3 || s.Rebuilt != 3 || s.Idle != 1 {
		t.Fatal(s)
	}
}

func TestResetRequiresInitializedVM(t *testing.T) {
	for _, reset := range []func(*php.VM) error{(*php.VM).Reset, (*php.VM).ResetForReuse} {
		for _, tc := range []struct {
			vm   *php.VM
			want error
		}{
			{new(php.VM), php.ErrUninitialized},
			{nil, php.ErrUninitialized},
			{php.New(php.WithLimits(php.Limits{MaxDepth: -1})), php.ErrInvalidLimits},
		} {
			if err := reset(tc.vm); !errors.Is(err, tc.want) {
				t.Fatalf("reset: got %v, want %v", err, tc.want)
			}
			if _, err := tc.vm.Limits(); !errors.Is(err, tc.want) {
				t.Fatalf("limits after reset: got %v, want %v", err, tc.want)
			}
			if _, err := tc.vm.Eval(nil, "return 42;"); !errors.Is(err, tc.want) {
				t.Fatalf("execution after reset: got %v, want %v", err, tc.want)
			}
		}
	}
}

func TestCallLimitsEffectiveTimeout(t *testing.T) {
	parent, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	req := newRequest(t, php.RequestLimits{Timeout: 10 * time.Second})
	for _, tc := range []struct {
		name    string
		ctx     context.Context
		vm, run time.Duration
		outer   bool
	}{
		{"unbounded", context.Background(), 0, 0, false},
		{"vm", parent, time.Second, 0, false},
		{"run", parent, time.Minute, time.Second, false},
		{"parent only", parent, 0, 0, true},
		{"parent", parent, time.Minute, 30 * time.Second, true},
		{"request", req.Context(), time.Minute, 30 * time.Second, true},
		{"detached", context.WithoutCancel(req.Context()), time.Minute, 30 * time.Second, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			vm := php.New(php.WithTimeout(tc.vm))
			ctx := limitedContext(t, tc.ctx, php.Limits{Timeout: tc.run})
			var start time.Time
			var first time.Duration
			calls := 0
			must(t, vm.Bind("probe_timeout", func(c *php.Call) {
				l, err := c.Limits()
				must(t, err)
				end, ok := c.Context().Deadline()
				if tc.outer {
					// Bound the admission instant without sleeps or a fixed timing tolerance.
					if !ok || l.Timeout <= 0 || l.Timeout > end.Sub(start) || l.Timeout < time.Until(end) {
						t.Errorf("timeout %v outside the admission window for deadline %v", l.Timeout, end)
					}
				} else {
					want := tc.vm
					if tc.run > 0 {
						want = tc.run
					}
					if l.Timeout != want || ok != (want > 0) {
						t.Errorf("timeout %v (deadline %v), want %v", l.Timeout, ok, want)
					}
				}
				if calls > 0 && l.Timeout != first {
					t.Errorf("timeout changed from %v to %v", first, l.Timeout)
				}
				first = l.Timeout
				calls++
			}))
			start = time.Now()
			_, err := vm.Eval(ctx, "probe_timeout();probe_timeout();")
			must(t, err)
			if calls != 2 {
				t.Fatalf("got %d callbacks", calls)
			}
			l, err := vm.Limits()
			must(t, err)
			if l.Timeout != tc.vm {
				t.Errorf("VM timeout after call: %v, want %v", l.Timeout, tc.vm)
			}
		})
	}
}
