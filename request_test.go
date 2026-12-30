package php_test

import (
	"bytes"
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	php "github.com/AliceSync/go-php"
	"github.com/AliceSync/go-php/pool"
)

func newRequest(t *testing.T, l php.RequestLimits) *php.Request {
	t.Helper()
	r, err := php.NewRequest(ctx, l)
	must(t, err)
	t.Cleanup(r.Close)
	return r
}

func TestRequestMixedCalls(t *testing.T) {
	for _, fast := range []bool{true, false} {
		vm := php.New(php.WithOptimizations(fast))
		gen, err := vm.Eval(ctx, `function inc($i){return $i+1;}function values(){yield 1;yield 2;}return values();`)
		must(t, err)
		_, err = vm.Call(ctx, "inc", php.Int(2))
		must(t, err)
		r := newRequest(t, php.RequestLimits{MaxExecutions: 3})
		c := r.Context()
		var sums php.RequestStats
		add := func() {
			s, e := vm.LastStats()
			must(t, e)
			sums.Executions++
			sums.Steps += s.Steps
			sums.MemoryCharged += s.MemoryCharged
			sums.OutputBytes += s.OutputBytes
			sums.PeakDepth = max(sums.PeakDepth, s.PeakDepth)
			if got := r.Stats(); got != sums {
				t.Fatal(got, sums)
			}
		}
		v, err := vm.Call(c, "inc", php.Int(3))
		want(t, v, err, php.Int(4))
		add()
		_, v, ok, err := vm.Next(c, gen)
		want(t, v, err, php.Int(1))
		if !ok {
			t.Fatal()
		}
		add()
		_, err = vm.Eval(c, `throw new Exception('failed');`)
		if !errors.Is(err, php.ErrorKind("Exception")) {
			t.Fatal(err)
		}
		add()
		if _, _, _, err = vm.Next(c, gen); !errors.Is(err, php.ErrLimit) || sums != r.Stats() {
			t.Fatal(err, r.Stats())
		}
		_, v, _, err = vm.Next(ctx, gen)
		want(t, v, err, php.Int(2))
	}
}

func TestRequestCumulativeLimits(t *testing.T) {
	for _, fast := range []bool{true, false} {
		for _, resource := range []string{"steps", "bytes", "output"} {
			t.Run(resource, func(t *testing.T) {
				var output bytes.Buffer
				p, err := php.Compile(`echo "abc"; return [1,2,3];`)
				must(t, err)
				vm := php.New(php.WithOptimizations(fast), php.WithOutput(&output))
				_, err = vm.Run(ctx, p)
				must(t, err)
				stat, err := vm.LastStats()
				must(t, err)
				output.Reset()
				var l php.RequestLimits
				switch resource {
				case "steps":
					l.MaxSteps = stat.Steps*2 - 1
				case "bytes":
					l.MaxMemory = stat.MemoryCharged*2 - 1
				case "output":
					l.MaxOutput = 5
				}
				r := newRequest(t, l)
				for i := 0; i < 2; i++ {
					must(t, vm.ResetForReuse())
					_, err = vm.Run(r.Context(), p)
					if i == 0 && err != nil || i == 1 && !errors.Is(err, php.ErrLimit) {
						t.Fatal(err, stat, r.Stats())
					}
				}
				s := r.Stats()
				if s.Executions != 2 || resource == "steps" && s.Steps != l.MaxSteps ||
					resource == "bytes" && s.MemoryCharged > l.MaxMemory ||
					resource == "output" && (s.OutputBytes != 3 || output.String() != "abc") {
					t.Fatal(s, output.String())
				}
				_, err = vm.Run(ctx, p)
				must(t, err)
			})
		}
	}
}

func TestRequestExpiryAndPerCallCap(t *testing.T) {
	if _, err := php.NewRequest(nil, php.RequestLimits{MaxOutput: -1}); err == nil {
		t.Fatal("negative limit")
	}
	vm := php.New(php.WithLimits(php.Limits{MaxSteps: 11}))
	r := newRequest(t, php.RequestLimits{MaxSteps: 100})
	if _, err := php.NewRequest(r.Context(), php.RequestLimits{}); err == nil {
		t.Fatal("nested")
	}
	if _, err := vm.Eval(r.Context(), `while(true){}`); !errors.Is(err, php.ErrLimit) || r.Stats().Steps != 11 {
		t.Fatal(err, r.Stats())
	}
	r.Close()
	if _, err := vm.Eval(r.Context(), `return 1;`); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	exp := newRequest(t, php.RequestLimits{Timeout: time.Millisecond})
	<-exp.Context().Done()
	if _, err := vm.Eval(exp.Context(), `return 1;`); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
}

func TestExecutionSlotIsolation(t *testing.T) {
	r := newRequest(t, php.RequestLimits{MaxExecutions: 2})
	cause := errors.New("upstream")
	p, err := php.Compile(`try { hold(); return 1; } catch (HostError $e) {return 2;}`)
	must(t, err)
	ready, release := make(chan struct{}), make(chan struct{})
	workers, err := pool.New(pool.Config{Size: 1, Program: p, Bind: func(vm *php.VM) error {
		return vm.Bind("hold", func(c context.Context) error {
			select {
			case ready <- struct{}{}:
			case <-c.Done():
				return c.Err()
			}
			select {
			case <-release:
				return nil
			case <-c.Done():
				return c.Err()
			}
		})
	}})
	must(t, err)
	parent, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	var old *php.Execution
	for i := 0; i < 2; i++ {
		c, e := php.WithExecution(parent)
		if !errors.Is(e.InjectError(cause), php.ErrNotRunning) {
			t.Fatal("early injection")
		}
		finished := make(chan error, 1)
		go func() {
			var val php.Value
			report, err := workers.Run(c, php.Null(), func(v php.Value) error { val = v; return nil })
			if err == nil && (i == 0 && (val.Int() != 2 || !errors.Is(report.LastError, cause)) ||
				i == 1 && (val.Int() != 1 || report.LastError != nil)) {
				err = errors.New("wrong delivery")
			}
			finished <- err
		}()
		select {
		case <-ready:
		case err := <-finished:
			t.Fatal(err)
		case <-parent.Done():
			t.Fatal(parent.Err())
		}
		select {
		case <-e.Started():
		default:
			t.Fatal("handle not opened")
		}
		if _, err := php.New().Eval(c, `return 5;`); !errors.Is(err, php.ErrExecutionUsed) {
			t.Fatal(err)
		}
		if _, err := php.New().Eval(parent, `return 5;`); !errors.Is(err, php.ErrRequestBusy) {
			t.Fatal(err)
		}
		if !errors.Is(e.InjectError(nil), php.ErrNilError) {
			t.Fatal("nil injection")
		}
		if i == 0 {
			must(t, e.InjectError(cause))
			if !errors.Is(e.InjectError(cause), php.ErrErrorPending) {
				t.Fatal("pending")
			}
		} else {
			var group sync.WaitGroup
			for j := 0; j < 32; j++ {
				group.Add(1)
				go func() {
					defer group.Done()
					if !errors.Is(old.InjectError(cause), php.ErrNotRunning) {
						t.Error("crossed execution boundary")
					}
				}()
			}
			group.Wait()
		}
		select {
		case release <- struct{}{}:
		case <-parent.Done():
			t.Fatal(parent.Err())
		}
		must(t, <-finished)
		select {
		case <-e.Done():
		default:
			t.Fatal("handle not closed")
		}
		if _, err := php.New().Eval(c, `return 0;`); !errors.Is(err, php.ErrExecutionUsed) {
			t.Fatal(err)
		}
		old = e
	}
	if got := r.Stats(); got.Executions != 2 || got.Steps == 0 {
		t.Fatal(got)
	}
}

func TestExecutionSecondInjection(t *testing.T) {
	vm := php.New()
	c, e := php.WithExecution(nil)
	must(t, vm.Bind("notify", func() error { return e.InjectError(errors.New("host")) }))
	v, err := vm.Eval(c, `$n=0;for($i=0;$i<2;$i++){try{notify();}catch(HostError){$n++;}} return $n;`)
	want(t, v, err, php.Int(2))
	if !errors.Is(e.InjectError(errors.New("late")), php.ErrNotRunning) {
		t.Fatal("late injection")
	}
}

func TestExecutionConcurrentSubscribers(t *testing.T) {
	// Exercise all three timings, including the first channel read after exit.
	program, err := php.Compile("return 9;")
	must(t, err)
	vm := php.New()
	req := newRequest(t, php.RequestLimits{})
	timeout := time.NewTimer(10 * time.Second)
	defer timeout.Stop()
	for i := 0; i < 300; i++ {
		c, e := php.WithExecution(req.Context())
		type pair struct{ start, done <-chan struct{} }
		waits := make(chan pair, 8)
		watch := func() {
			a, b := e.Started(), e.Done()
			<-a
			<-b
			waits <- pair{a, b}
		}
		if i%3 == 0 {
			if e.Started() == e.Done() {
				t.Fatal("aliased signals")
			}
			select {
			case <-e.Started():
				t.Fatal("premature start")
			case <-e.Done():
				t.Fatal("premature end")
			default:
			}
		}
		for j := 0; j < cap(waits); j++ {
			if i%3 != 2 {
				go watch()
			}
		}
		v, err := vm.Run(c, program)
		want(t, v, err, php.Int(9))
		for j := 0; j < cap(waits); j++ {
			if i%3 == 2 {
				go watch()
			}
			select {
			case w := <-waits:
				if w.start != e.Started() || w.done != e.Done() || w.done == w.start {
					t.Fatal("channel identity changed")
				}
			case <-timeout.C:
				t.Fatal("missed close")
			}
		}
		if !errors.Is(e.InjectError(context.Canceled), php.ErrNotRunning) {
			t.Fatal("stale execution")
		}
	}
}

func TestExecutionRejectedThenRetried(t *testing.T) {
	r := newRequest(t, php.RequestLimits{MaxExecutions: 2})
	parent, cancel := context.WithCancelCause(r.Context())
	defer cancel(nil)
	current, handle := php.WithExecution(parent)
	vm := php.New()
	other := php.New()
	must(t, vm.Bind("check_busy", func() error {
		if _, err := other.Eval(current, "return 10;"); !errors.Is(err, php.ErrRequestBusy) {
			return errors.New("concurrent call admitted")
		}
		select {
		case <-handle.Started():
			return errors.New("rejected call started")
		case <-handle.Done():
			return errors.New("rejected call completed")
		default:
			return nil
		}
	}))
	_, err := vm.Eval(r.Context(), "check_busy();")
	must(t, err)
	result, err := other.Eval(current, "return 10;")
	want(t, result, err, php.Int(10))
	if r.Stats().Executions != 2 {
		t.Fatal(r.Stats())
	}
	cause := errors.New("private timeout detail")
	cancel(cause)
	if !errors.Is(context.Cause(current), cause) {
		t.Fatal(context.Cause(current))
	}
}
