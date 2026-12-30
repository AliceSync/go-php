package php_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	php "github.com/AliceSync/go-php"
)

func TestRunSession(t *testing.T) {
	const src = `
        class Basket {
            function __construct(public int $amount){}
            function stream() {
                try {
                    try {yield 'due' => $this->amount;}
                    catch(InvalidArgumentException $e){yield 'credit' => $e->getCode();}
                } finally { echo 'closed'; }
            }
        }
        function twice(int $n):int{return $n*2;}
        function bad($n){return $n===2 ? 'bad' : 1;}
        function process($n){return nested($n);}
        $reason='entry';
        return static fn($n)=>twice($n)+1;
    `
	p, e := php.Compile(src)
	must(t, e)
	for _, fast := range []bool{true, false} {
		var output bytes.Buffer
		vm := php.New(php.WithOptimizations(fast), php.WithOutput(&output))
		req := newRequest(t, php.RequestLimits{MaxExecutions: 1})
		exec, target := php.WithExecution(req.Context())
		var saved *php.Call
		var expired php.Value
		must(t, vm.Bind("nested", func(c *php.Call, n int64) (int64, error) {
			if saved.Context() != nil || !errors.Is(saved.Set("x", 1), php.ErrCallExpired) {
				return 0, errors.New("outer callback active during reentry")
			}
			v, e := c.Call("twice", php.Int(n))
			return v.Int(), e
		}))
		err := vm.RunSession(exec, p, func(c *php.Call, entry php.Value) error {
			saved = c
			if c.Context() != exec || entry.Kind() != php.KindClosure {
				t.Fatal(entry)
			}
			copy := *c
			if copy.Context() != nil || !errors.Is(copy.Set("x", 1), php.ErrCallExpired) {
				t.Fatal("copy gained authority")
			}
			if _, e := vm.GetProperty(ctx, entry, "x"); !errors.Is(e, php.ErrBusy) {
				t.Fatal(e)
			}
			if _, e := php.New().Eval(req.Context(), "return 1;"); !errors.Is(e, php.ErrRequestBusy) {
				t.Fatal(e)
			}
			if e := c.SetArg(0, php.Int(3)); e == nil {
				t.Fatal("writable entry")
			}
			select {
			case <-target.Started():
			default:
				t.Fatal("missing start")
			}
			select {
			case <-target.Done():
				t.Fatal("early done")
			default:
			}
			if v, ok := c.Get("reason"); !ok || v != php.String("entry") {
				t.Fatal(v, ok)
			}
			must(t, c.Set("reason", "session"))
			v, e := c.Invoke(entry, php.Int(9))
			want(t, v, e, php.Int(19))
			obj, e := c.NewObject("Basket", v)
			must(t, e)
			must(t, c.SetProperty(obj, "amount", php.Int(29)))
			v, e = c.GetProperty(obj, "amount")
			want(t, v, e, php.Int(29))
			v, e = c.Call("process", php.Int(20))
			want(t, v, e, php.Int(40))
			ints, e := c.MapInts("twice", []int64{2, 4, 5, 8})
			if e != nil || !slices.Equal(ints, []int64{4, 8, 10, 16}) {
				t.Fatal(ints, e)
			}
			if vals, e := c.MapInts("bad", []int64{1, 2}); vals != nil || !errors.Is(e, php.ErrorKind("TypeError")) {
				t.Fatal(vals, e)
			}
			gen, e := c.CallMethod(obj, "stream")
			must(t, e)
			expired = gen
			key, v, ok, e := c.Next(gen)
			if e != nil || !ok || key != php.String("due") || v != php.Int(29) {
				t.Fatal(key, v, ok, e)
			}
			if _, _, _, e = c.ThrowInto(gen, nil); !errors.Is(e, php.ErrNilError) {
				t.Fatal(e)
			}
			key, v, ok, e = c.ThrowInto(gen, php.Throw("InvalidArgumentException", "over limit", 37, nil))
			if e != nil || !ok || key != php.String("credit") || v != php.Int(37) {
				t.Fatal(key, v, ok, e)
			}
			must(t, c.CloseGenerator(gen))
			if _, _, ok, e = c.Next(gen); e != nil || ok {
				t.Fatal(ok, e)
			}
			return nil
		})
		must(t, err)
		if output.String() != "closed" {
			t.Fatal(output.String())
		}
		select {
		case <-target.Done():
		default:
			t.Fatal("missing done")
		}
		if v, _ := vm.Get("reason"); v != php.String("session") {
			t.Fatal(v)
		}
		st, e := vm.LastStats()
		must(t, e)
		r := req.Stats()
		if st.Steps == 0 || st.PeakDepth < 4 || st.OutputBytes != 6 || r.Executions != 1 || r.MemoryCharged != st.MemoryCharged || r.Steps != st.Steps {
			t.Fatal(st, r)
		}
		last, e := vm.LastError()
		if e != nil || last == nil || last.Code != 37 {
			t.Fatal(e, last)
		}
		if saved.Context() != nil {
			t.Fatal("retained context")
		}
		_, e1 := saved.NewObject("Basket")
		_, e2 := saved.MapInts("twice", nil)
		_, _, _, e3 := saved.Next(expired)
		_, _, _, e4 := saved.ThrowInto(expired, errors.New("late"))
		for _, e := range []error{e1, e2, e3, e4, saved.CloseGenerator(expired)} {
			if !errors.Is(e, php.ErrCallExpired) {
				t.Fatal(e)
			}
		}
		must(t, vm.ResetForReuse())
		if _, _, _, e := vm.Next(ctx, expired); e == nil {
			t.Fatal("stale generator")
		}
	}
}

func TestSessionErrorBoundary(t *testing.T) {
	secret := errors.New("private database failure")
	p, err := php.CompileFile("main.php", `function bad(){nestedFailure();} function nestedFailure(){throw new LogicException('bad state',17);} return 7;`)
	must(t, err)
	cases := []struct {
		name string
		fn   php.SessionFunc
		want error
	}{
		{"panic", func(*php.Call, php.Value) error { panic(secret) }, php.ErrAborted},
		{"return", func(*php.Call, php.Value) error { return secret }, secret},
		{"raise", func(c *php.Call, _ php.Value) error {
			return c.Raise(php.Throw("RuntimeException", "visible", 32, secret))
		}, php.ErrorKind("RuntimeException")},
		{"stop", func(c *php.Call, _ php.Value) error { _ = c.Raise(php.Abort(secret)); return errors.New("mask") }, php.ErrAborted},
		{"nested", func(c *php.Call, _ php.Value) error { _, e := c.Call("bad"); return fmt.Errorf("inside: %w", e) }, php.ErrorKind("LogicException")},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			vm := php.New()
			err := vm.RunSession(ctx, p, tc.fn)
			if !errors.Is(err, tc.want) {
				t.Fatal(err)
			}
			last, e := vm.LastError()
			if e != nil || last == nil || !errors.Is(last, tc.want) {
				t.Fatal(e, last)
			}
			if tc.name == "nested" {
				if last.File != "main.php" || len(last.Trace) != 1 || last.Trace[0].Function != "nestedFailure" || last.Code != 17 {
					t.Fatal(last)
				}
			} else if !errors.Is(err, secret) || bytes.Contains([]byte(err.Error()), []byte(secret.Error())) {
				t.Fatal(err)
			}
			must(t, vm.ResetForReuse())
		})
	}
	vm := php.New()
	if !errors.Is(vm.RunSession(nil, p, nil), php.ErrNilSession) || !errors.Is(vm.RunFileSession(nil, "missing", nil), php.ErrNilSession) {
		t.Fatal("nil session accepted")
	}
	never := func(*php.Call, php.Value) error { t.Fatal("callback after entry failure"); return nil }
	if vm.RunSession(nil, nil, never) == nil || vm.RunFileSession(nil, "../bad", never) == nil {
		t.Fatal("bad entry")
	}
	bad, e := php.Compile(`throw new Exception;`)
	must(t, e)
	if e = vm.RunSession(nil, bad, never); !errors.Is(e, php.ErrorKind("Exception")) {
		t.Fatal(e)
	}
}

func TestSessionHardStops(t *testing.T) {
	p, e := php.Compile(`function sum($x){echo 'x';return $x+1;}function stream(){yield 1;yield 2;}return stream();`)
	must(t, e)
	for _, l := range []php.Limits{{MaxSteps: 40}, {MaxDepth: 1}, {MaxOutput: 1}, {MaxMemory: 1150}, {MaxArray: 1}} {
		vm := php.New(php.WithLimits(l))
		err := vm.RunSession(ctx, p, func(c *php.Call, g php.Value) error {
			_, _, _, _ = c.Next(g)
			_, _ = c.MapInts("sum", []int64{1, 2, 3, 4, 5, 6, 7, 8, 9, 10})
			return nil // Ignoring a hard stop must not turn it into success.
		})
		if !errors.Is(err, php.ErrLimit) {
			t.Fatal(l, err)
		}
		must(t, vm.Reset())
	}
	vm := php.New(php.WithTimeout(15 * time.Millisecond))
	err := vm.RunSession(ctx, p, func(c *php.Call, _ php.Value) error {
		select {
		case <-c.Context().Done():
		case <-time.After(3 * time.Second):
			t.Fatal("missed VM timeout")
		}
		return nil
	})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
}
