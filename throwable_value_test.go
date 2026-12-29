package php_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	php "github.com/AliceSync/go-php"
)

func TestThrowableValueRoundTrip(t *testing.T) {
	private := errors.New("private source")
	for _, fast := range []bool{true, false} {
		vm := php.New(php.WithOptimizations(fast))
		v, err := vm.NewThrowable(ctx, php.Throw("InvalidArgumentException", "bad quantity", 41, private))
		must(t, err)
		must(t, vm.SetValue("issue", v))
		p, err := php.CompileFile("handler.php", `<?php
function report($issue){
    try { throw $issue; }
    catch(LogicException $caught){
        if ($caught!==$issue || $caught->getMessage()!=='bad quantity' || $caught->getCode()!==41) return false;
        return new RuntimeException('retry',9,$caught);
    }
}
return report($issue);`)
		must(t, err)
		result, err := vm.Run(ctx, p)
		must(t, err)
		before, err := vm.LastStats()
		must(t, err)
		e, err := vm.ThrowableError(result)
		must(t, err)
		if e.Kind != "RuntimeException" || e.Code != 9 || e.Previous == nil || e.Previous.Kind != "InvalidArgumentException" || e.Previous.Code != 41 || e.Previous.File != "handler.php" || e.Previous.Line != 3 || len(e.Previous.Trace) != 1 || e.Previous.Trace[0].Function != "report" || !errors.Is(e, private) {
			t.Fatal(e, e.Previous)
		}
		e.Previous.Message = "mutated"
		e.Previous.Trace[0].Function = "mutated"
		again, err := vm.ThrowableError(result)
		must(t, err)
		if again.Previous.Message != "bad quantity" || again.Previous.Trace[0].Function != "report" {
			t.Fatal(again)
		}
		after, err := vm.LastStats()
		must(t, err)
		if after != before {
			t.Fatal("reading an exception changed execution statistics")
		}
		for _, bad := range []php.Value{php.Null(), php.Int(5), php.String("invalid")} {
			if got, err := vm.ThrowableError(bad); got != nil || !errors.Is(err, php.ErrorKind("TypeError")) {
				t.Fatal(got, err)
			}
		}
		if got, err := php.New().ThrowableError(result); got != nil || err == nil {
			t.Fatal("foreign value")
		}
		must(t, vm.ResetForReuse())
		if got, err := vm.ThrowableError(result); got != nil || err == nil {
			t.Fatal("stale value")
		}
		if !errors.Is(again, private) || again.Previous.Code != 41 {
			t.Fatal("lost snapshot after reset")
		}
	}
}

func TestThrowableValueCallback(t *testing.T) {
	vm := php.New()
	private := errors.New("private source")
	var saved *php.Call
	must(t, vm.Register("convert", func(c *php.Call, args []php.Value) (php.Value, error) {
		saved = c
		if _, err := vm.NewThrowable(ctx, private); !errors.Is(err, php.ErrBusy) {
			t.Fatal(err)
		}
		if _, err := vm.ThrowableError(php.Null()); !errors.Is(err, php.ErrBusy) {
			t.Fatal(err)
		}
		if _, err := c.NewThrowable(nil); !errors.Is(err, php.ErrNilError) {
			t.Fatal(err)
		}
		if _, err := c.ThrowableError(php.Int(1)); !errors.Is(err, php.ErrorKind("TypeError")) {
			t.Fatal(err)
		}
		return c.NewThrowable(private)
	}))
	must(t, vm.Register("rethrow", func(c *php.Call, args []php.Value) (php.Value, error) {
		e, err := c.ThrowableError(args[0])
		must(t, err)
		if !errors.Is(e, private) || e.Kind != "HostError" || strings.Contains(e.Message, "private") || e.Line != 1 {
			t.Fatal(e)
		}
		e.Message = "rewritten"
		return php.Null(), fmt.Errorf("relay: %w", e)
	}))
	result, err := vm.Eval(ctx, `$e=convert();
try {rethrow($e);} catch(HostError $caught) {
    if ($caught===$e && $caught->getMessage()!=='rewritten') return $caught;
}`)
	must(t, err)
	e, err := vm.ThrowableError(result)
	must(t, err)
	if !errors.Is(e, private) || strings.Contains(e.Message, "private") {
		t.Fatal(e)
	}
	if _, err := saved.NewThrowable(private); err == nil {
		t.Fatal("expired callback")
	}
	if _, err := saved.ThrowableError(result); err == nil {
		t.Fatal("expired callback")
	}
}

func TestThrowableValueBoundaries(t *testing.T) {
	vm := php.New()
	if v, err := vm.NewThrowable(ctx, nil); !v.IsNull() || !errors.Is(err, php.ErrNilError) {
		t.Fatal(v, err)
	}
	for _, cause := range []error{php.ErrLimit, context.Canceled, context.DeadlineExceeded, php.Abort(nil)} {
		v, err := vm.NewThrowable(ctx, php.Throw("RuntimeException", "public", 3, cause))
		var e *php.Error
		if !v.IsNull() || !errors.As(err, &e) || e.Catchable() || !errors.Is(err, cause) {
			t.Fatal(v, err)
		}
	}
	must(t, vm.Bind("swallow", func(c *php.Call) { _, _ = c.NewThrowable(php.Abort(nil)) }))
	_, err := vm.Eval(ctx, `try{swallow();}catch(Throwable $e){return 1;}finally{return 2;}`)
	if !errors.Is(err, php.ErrAborted) {
		t.Fatal(err)
	}

	limited := php.New(php.WithLimits(php.Limits{MaxMemory: 4096}))
	must(t, limited.Register("repeat", func(c *php.Call, args []php.Value) (php.Value, error) {
		for i := 0; i < 100; i++ {
			v, e := c.ThrowableError(args[0])
			if e != nil {
				if v != nil || !errors.Is(e, php.ErrLimit) {
					t.Fatal(v, e)
				}
				return php.Null(), nil
			}
		}
		return php.Null(), nil
	}))
	_, err = limited.Eval(ctx, `try{repeat(new Exception);}catch(Throwable $e){return 1;}`)
	if !errors.Is(err, php.ErrLimit) {
		t.Fatal(err)
	}
}

func TestThrowIntoDelegation(t *testing.T) {
	private := errors.New("private cause")
	for _, fast := range []bool{false, true} {
		vm := php.New(php.WithOptimizations(fast))
		p, err := php.CompileFile("stream.php", `<?php
function source(){
    try { yield 'first'=>1; }
    catch(InvalidArgumentException $e){yield 'problem'=>$e;}
    finally {global $closed;$closed=true;}
    return 9;
}
function stream(){
    $answer=yield from source();
    yield 'final'=>$answer;
}
return stream();`)
		must(t, err)
		gen, err := vm.Run(ctx, p)
		must(t, err)
		_, _, ok, err := vm.Next(ctx, gen)
		if !ok || err != nil {
			t.Fatal(ok, err)
		}
		k, v, ok, err := vm.ThrowInto(ctx, gen, php.Throw("InvalidArgumentException", "bad event", 23, private))
		if !ok || err != nil || k != php.String("problem") {
			t.Fatal(k, v, ok, err)
		}
		got, err := vm.ThrowableError(v)
		must(t, err)
		if got.File != "stream.php" || got.Line != 3 || got.Code != 23 || got.Message != "bad event" || !errors.Is(got, private) || len(got.Trace) != 1 || got.Trace[0].Function != "source" {
			t.Fatal(got)
		}
		k, v, ok, err = vm.Next(ctx, gen)
		if !ok || err != nil || k != php.String("final") || v != php.Int(9) {
			t.Fatal(k, v, ok, err)
		}
		if closed, ok := vm.Get("closed"); !ok || closed != php.Bool(true) {
			t.Fatal("missing cleanup")
		}
		must(t, vm.CloseGenerator(ctx, gen))
	}
}

func TestThrowIntoUncaught(t *testing.T) {
	vm := php.New()
	cause := errors.New("private detail")
	gen, e := vm.Eval(ctx, `function g(){try{yield from [1,2];}finally{throw new Exception("cleanup",11);}}return g();`)
	must(t, e)
	_, _, _, e = vm.Next(ctx, gen)
	must(t, e)
	k, v, ok, err := vm.ThrowInto(ctx, gen, cause)
	var pe *php.Error
	if ok || !k.IsNull() || !v.IsNull() || !errors.As(err, &pe) || pe.Message != "cleanup" || pe.Previous == nil || pe.Previous.Kind != "HostError" || !errors.Is(err, cause) || strings.Contains(pe.Previous.Message, "private") {
		t.Fatal(k, v, ok, err)
	}
}

func TestThrowIntoInvalidAndStopped(t *testing.T) {
	vm := php.New()
	gen, e := vm.Eval(ctx, `function g(){global $ran;$ran=true;try{yield 1;}catch(Throwable $e){return 3;}finally{$ran=4;}}return g();`)
	must(t, e)
	cause := errors.New("stop")
	if _, _, _, err := vm.ThrowInto(ctx, gen, cause); !errors.Is(err, php.ErrorKind("Error")) {
		t.Fatal(err)
	}
	if _, ok := vm.Get("ran"); ok {
		t.Fatal("started generator early")
	}
	_, _, _, e = vm.Next(ctx, gen)
	must(t, e)
	if _, _, _, err := php.New().ThrowInto(ctx, gen, cause); !errors.Is(err, php.ErrorKind("TypeError")) {
		t.Fatal(err)
	}
	if _, _, _, err := vm.ThrowInto(ctx, gen, nil); !errors.Is(err, php.ErrNilError) {
		t.Fatal(err)
	}
	for _, hard := range []error{context.Canceled, php.ErrLimit, php.Abort(cause)} {
		if _, _, ok, err := vm.ThrowInto(ctx, gen, hard); ok || !errors.Is(err, hard) {
			t.Fatal(ok, err)
		}
	}
	if ran, ok := vm.Get("ran"); !ok || ran != php.Bool(true) {
		t.Fatal("hard stop entered PHP")
	}
	if _, _, ok, err := vm.ThrowInto(ctx, gen, cause); ok || err != nil {
		t.Fatal(ok, err)
	}
	if ran, ok := vm.Get("ran"); !ok || ran != php.Int(4) {
		t.Fatal("missing finally")
	}
	if _, _, _, err := vm.ThrowInto(ctx, gen, cause); !errors.Is(err, php.ErrorKind("Error")) {
		t.Fatal(err)
	}
	if v, err := vm.CallMethod(ctx, gen, "getReturn"); err != nil || v != php.Int(3) {
		t.Fatal(v, err)
	}
	must(t, vm.Reset())
	if _, _, _, err := vm.ThrowInto(ctx, gen, cause); !errors.Is(err, php.ErrorKind("TypeError")) {
		t.Fatal(err)
	}
}

func TestThrowableValueCallbackOwnership(t *testing.T) {
	vm := php.New()
	foreign, err := php.New().NewThrowable(ctx, errors.New("private"))
	must(t, err)
	must(t, vm.Register("restore", func(c *php.Call, args []php.Value) (php.Value, error) {
		if got, err := c.ThrowableError(foreign); got != nil || !errors.Is(err, php.ErrorKind("TypeError")) {
			t.Fatal(got, err)
		}
		e, err := c.ThrowableError(args[0])
		must(t, err)
		if e.Kind != "PaymentError" || e.Previous == nil || e.Previous.Code != 47 {
			t.Fatal(e)
		}
		e.Previous.Message = "changed"
		return c.NewThrowable(fmt.Errorf("relay: %w", e))
	}))
	v, err := vm.Eval(ctx, `class PaymentError extends RuntimeException {}
$e=new PaymentError('wrapper',5,new TypeError('bad',47));
return restore($e)===$e && $e->getPrevious()->getMessage()==='bad';`)
	want(t, v, err, php.Bool(true))
}
