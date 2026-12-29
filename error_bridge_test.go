package php_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	php "github.com/AliceSync/go-php"
)

func lastError(t *testing.T, vm *php.VM) *php.Error {
	t.Helper()
	last, err := vm.LastError()
	must(t, err)
	return last
}

func TestRaiseAndObserver(t *testing.T) {
	for _, fast := range []bool{false, true} {
		var events []php.ErrorEvent
		var saved *php.Call
		secret := errors.New("private account")
		vm := php.New(php.WithOptimizations(fast), php.WithErrorObserver(func(ctx context.Context, event php.ErrorEvent) {
			events = append(events, event)
		}))
		must(t, vm.Bind("raise_now", func(c *php.Call) {
			saved = c
			if !errors.Is(c.Raise(nil), php.ErrNilError) {
				t.Error("invalid nil result")
			}
			must(t, c.Raise(php.Throw("InvalidArgumentException", "invalid quantity", 42, secret)))
			if !errors.Is(c.Raise(secret), php.ErrErrorPending) {
				t.Error("replaced pending error")
			}
		}))
		p, err := php.CompileFile("order.php", `<?php
 function item(){raise_now();}
 try{
   try{item();}catch(InvalidArgumentException $e){
     throw new RuntimeException('order rejected',9,$e);
   }
 }catch(RuntimeException $e){return $e->getPrevious()->getCode();}finally{$done=1;}`)
		must(t, err)
		got, err := vm.Run(ctx, p)
		want(t, got, err, php.Int(42))
		if len(events) != 2 || !events[0].Caught || !events[1].Caught || events[0].Error.Code != 42 || events[1].Error.Code != 9 {
			t.Fatal(events)
		}
		if v, _ := vm.Get("done"); v != php.Int(1) {
			t.Fatal(v)
		}
		if saved.Raise(secret) == nil {
			t.Fatal("expired Raise")
		}
		e := lastError(t, vm)
		if e == nil || e.Previous == nil || e.Previous.File != "order.php" || e.Previous.Line != 2 || len(e.Previous.Trace) == 0 || !errors.Is(e, secret) || !e.Catchable() {
			t.Fatal(e)
		}
		e.Previous.Trace[0].Function = "changed"
		events[1].Error.Previous.Code = 0
		if x := lastError(t, vm); x.Previous.Trace[0].Function != "item" || x.Previous.Code != 42 {
			t.Fatal(x.Previous)
		}
		_, err = vm.Eval(ctx, `throw new Exception('top',3);`)
		if !errors.Is(err, php.ErrorKind("Exception")) || len(events) != 3 || events[2].Caught {
			t.Fatal(events, err)
		}
		err.(*php.Error).Code = 6
		events[2].Error.Code = 4
		if x := lastError(t, vm); x.Code != 3 {
			t.Fatal(x)
		}
		_, err = vm.Eval(ctx, `return 1;`)
		if err != nil || lastError(t, vm) != nil {
			t.Fatal(err)
		}
	}
}

func TestRaisePriorityAndBudget(t *testing.T) {
	secret := errors.New("private")
	for _, tc := range []struct{ raised, returned, want error }{
		{php.Throw("Exception", "public", 3, nil), secret, secret},
		{secret, php.Abort(secret), php.ErrAborted},
		{php.Abort(secret), secret, php.ErrAborted},
		{php.Throw("Exception", strings.Repeat("a", 4096), 1, nil), php.Abort(secret), php.ErrAborted},
		{secret, php.Throw("Exception", "business", 2, nil), php.ErrorKind("Exception")},
		{php.Throw("Exception", strings.Repeat("a", 4096), 1, nil), nil, php.ErrLimit},
	} {
		vm := php.New(php.WithLimits(php.Limits{MaxMemory: 3072}))
		must(t, vm.Bind("reject", func(c *php.Call) error {
			if e := c.Raise(tc.raised); e != nil {
				t.Error(e)
			}
			return tc.returned
		}))
		_, err := vm.Eval(ctx, `reject();`)
		if !errors.Is(err, tc.want) || !errors.Is(lastError(t, vm), tc.want) {
			t.Fatalf("want %v got %v", tc.want, err)
		}
		if tc.want == php.ErrLimit && errors.Is(err, php.ErrAborted) {
			t.Fatal("allocation fault classified as host panic")
		}
	}
}

func TestObserveCatchSites(t *testing.T) {
	var events []php.ErrorEvent
	vm := php.New(php.WithErrorObserver(func(_ context.Context, e php.ErrorEvent) { events = append(events, e) }))
	_, err := vm.Eval(ctx, `function values(){
 try{yield 4;throw new LogicException("bad",6);}
 catch(LogicException $e){throw $e;}
 }
 try {foreach(values() as $v){}}
 catch(TypeError $e){}
 catch(LogicException $e){throw $e;}`)
	if !errors.Is(err, php.ErrorKind("LogicException")) || len(events) != 3 || !events[0].Caught || !events[1].Caught || events[2].Caught {
		t.Fatal(err, events)
	}
	for _, e := range events {
		if e.Error.Code != 6 {
			t.Fatal(e)
		}
	}
	events = nil
	_, err = vm.Eval(ctx, `try{throw new Exception('ignored');}finally{return 5;}`)
	if err != nil || len(events) != 0 || lastError(t, vm) != nil {
		t.Fatal(err, events)
	}
	_, err = vm.Eval(ctx, `if (`)
	if !errors.Is(err, php.ErrorKind("ParseError")) || len(events) != 1 || events[0].Caught {
		t.Fatal(err, events)
	}
	must(t, vm.Reset())
	if lastError(t, vm) != nil {
		t.Fatal("reset retained failure")
	}
}

func TestObserverAndFastCall(t *testing.T) {
	vm := php.New()
	_, e := vm.Eval(ctx, `function plus(int $n):int{return $n+1;}`)
	must(t, e)
	_, e = vm.Call(ctx, "plus", php.Int(1))
	must(t, e)
	_, e = vm.Eval(ctx, `try{1/0;}catch(Throwable){}`)
	must(t, e)
	if lastError(t, vm) == nil {
		t.Fatal("missing handled error")
	}
	value, e := vm.Call(ctx, "plus", php.Int(1))
	want(t, value, e, php.Int(2))
	if lastError(t, vm) != nil {
		t.Fatal("stale fast call error")
	}
}

func TestCallbackWrappedPublicException(t *testing.T) {
	secret := errors.New("not for PHP")
	vm := php.New()
	must(t, vm.Bind("inner", func() error { return php.Throw("InvalidArgumentException", "bad", 7, secret) }))
	must(t, vm.Register("relay", func(c *php.Call, _ []php.Value) (php.Value, error) {
		_, e := c.Call("wrap")
		return php.Null(), fmt.Errorf("wrapper: %w", e)
	}))
	v, e := vm.Eval(ctx, `
 function wrap(){
   global $outer;
   try{inner();}catch(Throwable $e){$outer=new RuntimeException('service',22,$e);throw $outer;}
 }
 try{relay();}catch(RuntimeException $e){return $e===$outer && $e->getPrevious()->getCode()===7;}`)
	want(t, v, e, php.Bool(true))
	if !errors.Is(lastError(t, vm), secret) {
		t.Fatal("lost inner cause")
	}
}

func TestInjectError(t *testing.T) {
	for _, fast := range []bool{true, false} {
		for _, native := range []string{"typed", "pair", "generic"} {
			vm := php.New(php.WithOptimizations(fast))
			secret := errors.New("private backend data")
			if !errors.Is(vm.InjectError(secret), php.ErrNotRunning) || !errors.Is(vm.InjectError(nil), php.ErrNilError) {
				t.Fatal("accepted injection while idle")
			}
			started := make(chan struct{})
			unblock := make(chan struct{})
			wait := func() { close(started); <-unblock }
			var call string
			switch native {
			case "typed":
				call = "hold(1)"
				must(t, vm.Bind("hold", func(x int64) int64 { wait(); return x }))
			case "pair":
				call = "hold(1,2)"
				must(t, vm.Bind("hold", func(x, y int64) int64 { wait(); return x + y }))
			default:
				call = "hold()"
				must(t, vm.Register("hold", func(c *php.Call, a []php.Value) (php.Value, error) { wait(); return php.Null(), nil }))
			}
			p, e := php.CompileFile("during.php", `try{`+call+`;return 1;}catch(InvalidArgumentException $e){return $e->getCode();}finally{$ran=1;}`)
			must(t, e)
			finished := make(chan error, 1)
			go func() {
				result, err := vm.Run(ctx, p)
				if err == nil && result != php.Int(409) {
					err = fmt.Errorf("unexpected result %v", result)
				}
				finished <- err
			}()
			select {
			case <-started:
			case err := <-finished:
				t.Fatal(err)
			case <-time.After(4 * time.Second):
				close(unblock)
				t.Fatal("callback not reached")
			}
			if _, err := vm.LastError(); !errors.Is(err, php.ErrBusy) {
				t.Error(err)
			}
			var accepted atomic.Int32
			var wg sync.WaitGroup
			for i := 0; i < 16; i++ {
				wg.Add(1)
				go func() {
					defer wg.Done()
					err := vm.InjectError(php.Throw("InvalidArgumentException", "conflict", 409, secret))
					if err == nil {
						accepted.Add(1)
					} else if !errors.Is(err, php.ErrErrorPending) {
						t.Error(err)
					}
				}()
			}
			wg.Wait()
			close(unblock)
			must(t, <-finished)
			if accepted.Load() != 1 {
				t.Fatal(accepted.Load())
			}
			if x, _ := vm.Get("ran"); x != php.Int(1) {
				t.Fatal("finally skipped")
			}
			if x := lastError(t, vm); x == nil || x.File != "during.php" || x.Code != 409 || !errors.Is(x, secret) {
				t.Fatal(x)
			}
			must(t, vm.ResetForReuse())
			if lastError(t, vm) != nil {
				t.Fatal("retained error")
			}
			v, e := vm.Eval(ctx, `return 1;`)
			want(t, v, e, php.Int(1))
		}
	}
}

func TestInjectionPrecedence(t *testing.T) {
	secret := errors.New("private")
	for _, tc := range []struct{ pending, returned, want error }{
		{secret, php.Abort(nil), php.ErrAborted},
		{secret, context.Canceled, context.Canceled},
		{php.Abort(secret), nil, php.ErrAborted},
		{secret, nil, secret},
		{php.Abort(secret), errors.New("later"), php.ErrAborted},
	} {
		vm := php.New()
		must(t, vm.Bind("go_fail", func() error {
			if e := vm.InjectError(tc.pending); e != nil {
				t.Error(e)
			}
			return tc.returned
		}))
		_, e := vm.Eval(ctx, `go_fail();`)
		if !errors.Is(e, tc.want) || strings.Contains(e.Error(), "private") {
			t.Fatal(tc.want, e)
		}
		v, e := vm.Eval(ctx, `return 42;`)
		want(t, v, e, php.Int(42))
	}
}

// Trigger delivery in the final poll, after the last PHP frame has gone.
type finishingContext struct {
	context.Context
	checks int
	inject func()
}

func (c *finishingContext) Err() error {
	c.checks++
	if c.checks == 2 {
		c.inject()
	}
	return nil
}

func TestInjectionAtExit(t *testing.T) {
	p, e := php.Compile("return 7;")
	must(t, e)
	var n int
	vm := php.New(php.WithErrorObserver(func(_ context.Context, event php.ErrorEvent) {
		if event.Caught || event.Error.Code != 12 {
			t.Error(event)
		}
		n++
	}))
	c := &finishingContext{Context: ctx, inject: func() {
		if err := vm.InjectError(php.Throw("LogicException", "late", 12, nil)); err != nil {
			t.Error(err)
		}
	}}
	v, e := vm.Run(c, p)
	if !v.IsNull() || !errors.Is(e, php.ErrorKind("LogicException")) || n != 1 || lastError(t, vm).Code != 12 {
		t.Fatal(v, e, n)
	}
	v, e = vm.Run(ctx, p)
	want(t, v, e, php.Int(7))
	if lastError(t, vm) != nil {
		t.Fatal("stale error")
	}
}

func TestInjectionAtCheckpoint(t *testing.T) {
	p, e := php.Compile(`try{ $i=0; while(true){$i++;} }catch(HostError $e){return $i;}`)
	must(t, e)
	for _, fast := range []bool{true, false} {
		vm := php.New(php.WithOptimizations(fast))
		cause := errors.New("private")
		c := &finishingContext{Context: ctx, inject: func() {
			if err := vm.InjectError(cause); err != nil {
				t.Error(err)
			}
		}}
		got, e := vm.Run(c, p)
		if e != nil || got.Int() <= 0 || !errors.Is(lastError(t, vm), cause) {
			t.Fatal(got, e)
		}
	}
}

func TestInjectionRaceWithExit(t *testing.T) {
	vm := php.New()
	p, e := php.Compile("return 7;")
	must(t, e)
	cause := errors.New("queued")
	// A successful send must either reach the interpreter or turn its
	// final result into the original failure. No other request can see it.
	for i := 0; i < 400; i++ {
		accepted := make(chan error, 1)
		go func() { accepted <- vm.InjectError(cause) }()
		v, e := vm.Run(ctx, p)
		if send := <-accepted; send == nil {
			if !v.IsNull() || !errors.Is(e, cause) {
				t.Fatalf("lost accepted injection %v %v", v, e)
			}
		} else if !errors.Is(send, php.ErrNotRunning) || v != php.Int(7) || e != nil {
			t.Fatal(send, v, e)
		}
		v, e = vm.Run(ctx, p)
		want(t, v, e, php.Int(7))
	}
}

func TestObserverBudgetAndHardStops(t *testing.T) {
	vm := php.New(php.WithLimits(php.Limits{MaxMemory: 8192}), php.WithErrorObserver(func(_ context.Context, e php.ErrorEvent) {}))
	// Reusing one Throwable repeatedly must not bypass the listener budget.
	_, err := vm.Eval(ctx, `$e=new Exception;for($i=0;$i<100;$i++){try{throw $e;}catch(Throwable){}}`)
	if !errors.Is(err, php.ErrLimit) || !errors.Is(lastError(t, vm), php.ErrLimit) {
		t.Fatal(err)
	}
	var calls int
	vm = php.New(php.WithErrorObserver(func(_ context.Context, e php.ErrorEvent) { calls++; panic("private panic") }))
	_, err = vm.Eval(ctx, `throw new InvalidArgumentException('wrong');`)
	if calls != 1 || !errors.Is(err, php.ErrAborted) || !errors.Is(err, php.ErrorKind("InvalidArgumentException")) || strings.Contains(err.Error(), "private") {
		t.Fatal(calls, err)
	}
}

func TestRaiseScopedToCallback(t *testing.T) {
	vm := php.New()
	must(t, vm.Bind("reject_outer", func(c *php.Call) error {
		if e := c.Raise(php.Throw("LogicException", "outer", 10, nil)); e != nil {
			return e
		}
		// Nested PHP must not consume an exception for the outer callback.
		_, e := c.Call("inner_work")
		return e
	}))
	got, e := vm.Eval(ctx, `function inner_work(){global $ready;try{$ready=true;}catch(Throwable){$ready=false;}}
 try {reject_outer();}catch(LogicException $e){return $ready && $e->getCode()===10;}`)
	want(t, got, e, php.Bool(true))
}

func TestInjectionAbortBeforeHandlers(t *testing.T) {
	for _, generator := range []bool{false, true} {
		var events []php.ErrorEvent
		vm := php.New(php.WithErrorObserver(func(_ context.Context, event php.ErrorEvent) {
			events = append(events, event)
		}))
		halt, ordinary := errors.New("halt"), errors.New("ordinary")
		must(t, vm.Bind("conflict", func() error {
			if err := vm.InjectError(php.Abort(halt)); err != nil {
				t.Fatal(err)
			}
			return ordinary
		}))
		source := `try { conflict(); } catch (Throwable $e) { $side = 1; } finally { $side = 2; }`
		if generator {
			source = `function produce(){ global $side; ` + source + ` yield 1; } return produce();`
		}
		v, err := vm.Eval(ctx, `$side = 0;`+source)
		if generator {
			must(t, err)
			_, _, _, err = vm.Next(ctx, v)
		}
		side, _ := vm.Get("side")
		if !errors.Is(err, php.ErrAborted) || !errors.Is(err, halt) || !errors.Is(err, ordinary) ||
			side != php.Int(0) || len(events) != 1 || events[0].Caught {
			t.Errorf("generator=%t, side=%v, events=%v, err=%v", generator, side, events, err)
		}
	}
}
