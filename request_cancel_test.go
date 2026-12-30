package php_test

import (
	"context"
	"errors"
	"testing"
	"time"

	php "github.com/AliceSync/go-php"
	"github.com/AliceSync/go-php/pool"
)

type failedParent struct {
	context.Context
	err error
}

func (c failedParent) Deadline() (time.Time, bool) { panic(c.err) }

func TestNewRequestParentFailure(t *testing.T) {
	cause := errors.New("deadline panic")
	if req, err := php.NewRequest(failedParent{ctx, cause}, php.RequestLimits{Timeout: time.Second}); req != nil || !errors.Is(err, cause) || !errors.Is(err, php.ErrAborted) {
		t.Fatal(req, err)
	}
	for _, timeout := range []time.Duration{0, 20 * time.Millisecond} {
		c := badRequestAfterFunc{ctx, make(chan struct{})}
		req, err := php.NewRequest(c, php.RequestLimits{Timeout: timeout})
		must(t, err)
		if timeout > 0 {
			select {
			case <-req.Context().Done():
			case <-time.After(3 * time.Second):
				t.Fatal("missing request timeout")
			}
			if !errors.Is(req.Context().Err(), context.DeadlineExceeded) {
				t.Fatal(req.Context().Err())
			}
		}
		req.Close()
		req.Close()
	}
}

func TestRequestDetachedRequest(t *testing.T) {
	req, e := php.NewRequest(context.Background(), php.RequestLimits{Timeout: 30 * time.Millisecond})
	if e != nil {
		t.Fatal(e)
	}
	defer req.Close()
	vm := php.New()
	e = vm.Bind("block", func(c context.Context) error {
		if _, ok := c.Deadline(); !ok {
			t.Error("request deadline lost")
		}
		select {
		case <-c.Done():
			return c.Err()
		case <-time.After(3 * time.Second):
			t.Error("request deadline did not reach Go callback")
			return nil
		}
	})
	if e != nil {
		t.Fatal(e)
	}
	_, e = vm.Eval(context.WithoutCancel(req.Context()), "block();")
	if !errors.Is(e, context.DeadlineExceeded) {
		t.Error(e)
	}
}
func TestRequestDetachedClose(t *testing.T) {
	req, e := php.NewRequest(context.Background(), php.RequestLimits{})
	if e != nil {
		t.Fatal(e)
	}
	defer req.Close()
	vm := php.New()
	e = vm.Bind("block", func(c context.Context) error {
		req.Close()
		select {
		case <-c.Done():
			return c.Err()
		case <-time.After(3 * time.Second):
			t.Error("request close did not reach Go callback")
			return nil
		}
	})
	if e != nil {
		t.Fatal(e)
	}
	detached, cancel := context.WithCancel(context.WithoutCancel(req.Context()))
	defer cancel()
	_, e = vm.Eval(detached, "block();")
	if !errors.Is(e, context.Canceled) {
		t.Error(e)
	}
}
func TestRequestDoneRace(t *testing.T) {
	vm := php.New()
	p, err := php.Compile("return 1;")
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2000; i++ {
		c, h := php.WithExecution(nil)
		go func() { _, _ = vm.Run(c, p) }()
		<-h.Done()
		if _, err = vm.LastStats(); err != nil {
			t.Fatalf("LastStats after Done, iter=%d: %v", i, err)
		}
	}
}

func TestRequestQueue(t *testing.T) {
	p, e := php.Compile("return hold();")
	if e != nil {
		t.Fatal(e)
	}
	ready, release := make(chan struct{}), make(chan struct{})
	finished := make(chan struct{})
	defer func() { close(release); <-finished }()
	slots, e := pool.New(pool.Config{Program: p, Size: 1, MaxWaiting: 1, Bind: func(vm *php.VM) error {
		return vm.Bind("hold", func() { close(ready); <-release })
	}})
	if e != nil {
		t.Fatal(e)
	}
	go func() { defer close(finished); _, _ = slots.Run(ctx, php.Null(), nil) }()
	<-ready
	req, e := php.NewRequest(ctx, php.RequestLimits{Timeout: 20 * time.Millisecond})
	if e != nil {
		t.Fatal(e)
	}
	defer req.Close()
	done := make(chan error, 1)
	go func() { _, e := slots.Run(context.WithoutCancel(req.Context()), php.Null(), nil); done <- e }()
	select {
	case e = <-done:
		if !errors.Is(e, context.DeadlineExceeded) {
			t.Error(e)
		}
	case <-time.After(3 * time.Second):
		t.Error("blocked past request deadline while waiting for slot")
	}
}

func TestRequestObserverAbort(t *testing.T) {
	c, h := php.WithExecution(ctx)
	vm := php.New(php.WithErrorObserver(func(_ context.Context, ev php.ErrorEvent) {
		if ev.Caught {
			if err := h.InjectError(php.Abort(errors.New("stop"))); err != nil {
				t.Error(err)
			}
		}
	}))
	_, e := vm.Eval(c, "$side=0; try{throw new Exception;} catch(Throwable $e){$side=1;} finally{$side=2;}")
	if !errors.Is(e, php.ErrAborted) {
		t.Errorf("expected abort, got %v", e)
	}
	if side, _ := vm.Get("side"); side != php.Int(0) {
		t.Errorf("side=%v after observer accepted abort", side)
	}
}

type badRequestAfterFunc struct {
	context.Context
	done chan struct{}
}

func (c badRequestAfterFunc) Done() <-chan struct{} { return c.done }
func (c badRequestAfterFunc) AfterFunc(f func()) func() bool {
	return func() bool { panic("broken context stop") }
}

func TestRequestContextStopPanic(t *testing.T) {
	req, e := php.NewRequest(ctx, php.RequestLimits{})
	if e != nil {
		t.Fatal(e)
	}
	defer req.Close()
	vm := php.New(php.WithTimeout(time.Minute))
	base, h := php.WithExecution(req.Context())
	c := badRequestAfterFunc{base, make(chan struct{})}
	func() {
		defer func() {
			if x := recover(); x != nil {
				t.Error("panic escaped VM:", x)
			}
		}()
		_, e = vm.Eval(c, "return 1;")
		if !errors.Is(e, php.ErrAborted) {
			t.Fatal(e)
		}
	}()
	select {
	case <-h.Done():
	default:
		t.Error("execution leaked")
	}
	if _, e = vm.LastStats(); errors.Is(e, php.ErrBusy) {
		t.Error("VM remains busy")
	}
	if _, e = php.New().Eval(req.Context(), "return 1;"); errors.Is(e, php.ErrRequestBusy) {
		t.Error("request remains busy")
	}
}

func TestContextAsyncStopPanic(t *testing.T) {
	// Force both asynchronous cancellation routes. The broken hook must
	// be stopped by the owning goroutine, never by a timer goroutine.
	for _, request := range []bool{true, false} {
		req := newRequest(t, php.RequestLimits{})
		parent := context.Background()
		if request {
			parent = req.Context()
		}
		c := badRequestAfterFunc{parent, make(chan struct{})}
		vm := php.New(php.WithTimeout(20 * time.Millisecond))
		must(t, vm.Bind("waitCancel", func(ctx context.Context) {
			if request {
				req.Close()
			}
			select {
			case <-ctx.Done():
			case <-time.After(3 * time.Second):
				t.Fatal("cancellation not delivered")
			}
		}))
		_, err := vm.Eval(c, "waitCancel();")
		target := context.DeadlineExceeded
		if request {
			target = context.Canceled
		}
		if !errors.Is(err, php.ErrAborted) || !errors.Is(err, target) {
			t.Fatal(request, err)
		}
		must(t, vm.Reset())
	}
}

func TestRequestPoolCleanupPanic(t *testing.T) {
	req := newRequest(t, php.RequestLimits{})
	program, err := php.Compile("return 1;")
	must(t, err)
	p, err := pool.New(pool.Config{Size: 1, Program: program})
	must(t, err)
	c := badRequestAfterFunc{req.Context(), make(chan struct{})}
	if _, err = p.Run(c, php.Null(), nil); !errors.Is(err, php.ErrAborted) {
		t.Fatal(err)
	}
	if _, err = p.Run(nil, php.Null(), nil); err != nil {
		t.Fatal(err)
	}
	if s := p.Stats(); s.Completed != 1 || s.Failed != 1 || s.Rebuilt != 1 || s.Idle != 1 {
		t.Fatal(s)
	}
}
