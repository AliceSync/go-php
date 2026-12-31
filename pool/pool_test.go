package pool_test

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	php "github.com/AliceSync/go-php"
	"github.com/AliceSync/go-php/pool"
)

func program(t *testing.T, src string) *php.Program {
	t.Helper()
	p, err := php.Compile(src)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func newPool(t *testing.T, c pool.Config) *pool.Pool {
	t.Helper()
	p, err := pool.New(c)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestConfig(t *testing.T) {
	entry := program(t, "return 1;")
	for _, c := range []pool.Config{
		{Size: 1}, {Size: 1, Program: &php.Program{}}, {Program: entry},
		{Program: entry, Size: 65537}, {Program: entry, Size: 1, MaxWaiting: -1},
		{Program: entry, Size: 1, Limits: php.Limits{Timeout: -1}},
		{Program: entry, Size: 1, Limits: php.Limits{MaxMemory: -1}},
		{Program: entry, Size: 1, Limits: php.Limits{MaxSteps: -1}},
		{Program: entry, Size: 1, Limits: php.Limits{MaxDepth: -1}},
		{Program: entry, Size: 1, Limits: php.Limits{MaxOutput: -1}},
		{Program: entry, Size: 1, Limits: php.Limits{MaxArray: -1}},
	} {
		if _, err := pool.New(c); err == nil {
			t.Fatal("invalid configuration accepted")
		}
	}
	fail := errors.New("binding failed")
	if _, err := pool.New(pool.Config{Size: 1, Program: entry, Bind: func(*php.VM) error { return fail }}); !errors.Is(err, fail) {
		t.Fatal(err)
	}
}

type requestID struct{}

func TestPoolIsolation(t *testing.T) {
	const workers, requests = 32, 128
	m, err := php.CompileModules(map[string]string{"policy.php": `<?php
		class Policy { public static int $calls=0; }
		function sequence() { static $n=0; return ++$n; }
		function rows() {yield 7; yield 8;}
		return 42;`})
	if err != nil {
		t.Fatal(err)
	}
	src := `if (isset($previous) || isset($bound)) { throw new Exception("leaked global"); }
		$previous=$input;
		$ok=(require_once 'policy.php')===42 && (require_once 'policy.php')===true;
		$g=rows();
		$alias=&$previous;
		$fn=fn()=>$input;
		return $ok && $fn()===$alias && sequence()===1 && ++Policy::$calls===1 &&
		       $g->current()===7 && request_id()===$input ? $input : -1;`
	var bindings atomic.Int64
	p := newPool(t, pool.Config{Program: program(t, src), Modules: m, Size: 4, MaxWaiting: workers,
		Bind: func(vm *php.VM) error {
			bindings.Add(1)
			if err := vm.Set("bound", 42); err != nil {
				return err
			}
			return vm.Bind("request_id", func(ctx context.Context) int64 { return ctx.Value(requestID{}).(int64) })
		}})
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			for j := 0; j < requests; j++ {
				id := int64(i*requests + j)
				var value int64
				r, err := p.Run(context.WithValue(ctx, requestID{}, id), php.Int(id), func(v php.Value) error {
					if v.Kind() != php.KindInt {
						return fmt.Errorf("wrong kind %s", v.Kind())
					}
					value = v.Int()
					return nil
				})
				if err != nil || r.Slot < 1 || r.Slot > 4 || r.Stats.ModulesLoaded != 1 || value != id {
					t.Errorf("request %d: got %d report %+v err %v", id, value, r, err)
					return
				}
			}
		}(i)
	}
	close(start)
	wg.Wait()
	if s := p.Stats(); s.Completed != workers*requests || s.Failed+s.Rebuilt+s.Rejected+s.Canceled != 0 || s.Idle != 4 || s.Waiting != 0 || bindings.Load() != 4 {
		t.Fatal(s, bindings.Load())
	}
}

// Hold the only slot until all contenders have either queued or been
// rejected. Exercise the cancellation path and the nil Done path with
// the same admission limit. No scheduler sleeps or timing assumptions.
func TestConcurrentQueueBound(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const limit = 11
		const calls = 96
		p := newPool(t, pool.Config{Size: 1, MaxWaiting: limit, Program: program(t, "return 7;")})
		release := make(chan struct{})
		entered := make(chan struct{})
		first := make(chan error, 1)
		go func() {
			_, err := p.Run(nil, php.Null(), func(php.Value) error { close(entered); <-release; return nil })
			first <- err
		}()
		<-entered
		defer func() {
			if release != nil {
				close(release)
			}
		}()
		var rejected, canceled uint64
		for pass := range 3 {
			var ctx context.Context = context.Background()
			var cancel context.CancelFunc
			if pass < 2 {
				ctx, cancel = context.WithCancel(ctx)
				defer cancel()
			}
			results := make(chan error, calls)
			for range calls {
				go func() {
					_, err := p.Run(ctx, php.Null(), nil)
					results <- err
				}()
			}
			synctest.Wait()
			rejected += calls - limit
			stats := p.Stats()
			if stats.Waiting != limit || stats.MaxWaiting != limit || stats.Idle != 0 ||
				stats.Rejected != rejected || len(results) != calls-limit {
				if cancel != nil {
					cancel()
				}
				t.Fatalf("pass %d: queued %+v, %d returned", pass, stats, len(results))
			}
			for range calls - limit {
				if err := <-results; err != pool.ErrFull {
					t.Fatalf("rejection: %v", err)
				}
			}
			var want error
			if cancel != nil {
				cancel()
				canceled += limit
				want = context.Canceled
			} else {
				close(release)
				if err := <-first; err != nil {
					t.Fatal(err)
				}
				release = nil
			}
			for range limit {
				if err := <-results; err != want {
					t.Fatalf("pass %d: got %v, want %v", pass, err, want)
				}
			}
			if s := p.Stats(); s.Waiting != 0 || s.Canceled != canceled || s.Rejected != rejected {
				t.Fatal(s)
			}
		}
		if s := p.Stats(); s.Completed != limit+1 || s.Idle != 1 || s.Failed+s.Rebuilt != 0 {
			t.Fatal(s)
		}
	})
}

func TestBoundedWaiting(t *testing.T) {
	p := newPool(t, pool.Config{Size: 1, MaxWaiting: 1, Program: program(t, "return $input;")})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	acquired, release := make(chan struct{}), make(chan struct{})
	done := make(chan error, 1)
	go func() {
		_, err := p.Run(ctx, php.Null(), func(php.Value) error {
			close(acquired)
			select {
			case <-release:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		})
		done <- err
	}()
	select {
	case <-acquired:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	wait, stop := context.WithCancel(ctx)
	defer stop()
	out := make(chan error, 1)
	go func() {
		_, err := p.Run(wait, php.Null(), nil)
		out <- err
	}()
	for p.Stats().Waiting != 1 {
		if ctx.Err() != nil {
			t.Fatal("no queued call")
		}
		runtime.Gosched()
	}
	if r, err := p.Run(ctx, php.Null(), nil); r.Slot != 0 || !errors.Is(err, pool.ErrFull) {
		t.Fatal(r, err)
	}
	stop()
	if err := <-out; !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if r, err := p.Run(wait, php.Null(), nil); r.Slot != 0 || !errors.Is(err, context.Canceled) {
		t.Fatal(r, err)
	}
	if _, err := p.Run(ctx, php.Null(), nil); err != nil {
		t.Fatal(err)
	}
	if s := p.Stats(); s.Rejected != 1 || s.Canceled != 2 || s.Completed != 2 || s.Waiting != 0 || s.Idle != 1 {
		t.Fatal(s)
	}
}

func TestFaultsReturnCapacity(t *testing.T) {
	ctx := context.Background()
	broken := errors.New("temporary bind failure")
	binds := 0
	p := newPool(t, pool.Config{
		Size: 1, Limits: php.Limits{MaxSteps: 500, MaxOutput: 8, MaxArray: 3, MaxDepth: 8, MaxMemory: 8192},
		Program: program(t, `
			if (isset($dirty)) throw new Exception('dirty');
			$dirty=1;
			function recurse(){return recurse();}
			if ($input===1) throw new Exception('test');
			if ($input===2) while(true){}
			if ($input===3) return bad();
			if ($input===4) echo "too much output";
			if ($input===5) recurse();
			if ($input===6) return [0,1,2,3];
			return 42;`),
		Bind: func(vm *php.VM) error {
			binds++
			if binds == 2 {
				return broken
			}
			return vm.Bind("bad", func() { panic("test panic") })
		},
	})
	run := func(n int64) error {
		t.Helper()
		r, err := p.Run(ctx, php.Int(n), func(v php.Value) error {
			if v != php.Int(42) {
				t.Fatal(v)
			}
			return nil
		})
		if p.Stats().Idle != 1 || r.Slot != 1 {
			t.Fatal("lost capacity")
		}
		if n > 0 && r.Stats.Steps == 0 {
			t.Fatal("lost error counters")
		}
		return err
	}
	if run(1) == nil || !errors.Is(run(0), broken) {
		t.Fatal("missing failure")
	}
	for i := int64(2); i <= 6; i++ {
		err := run(i)
		if i == 3 {
			var e *php.Error
			if !errors.As(err, &e) || e.Kind != "HostError" {
				t.Fatal(err)
			}
		} else if !errors.Is(err, php.ErrLimit) {
			t.Fatal(i, err)
		}
		if err = run(0); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := p.Run(ctx, php.Int(0), func(php.Value) error { return broken }); !errors.Is(err, broken) {
		t.Fatal(err)
	}
	if _, err := p.Run(ctx, php.Null(), func(php.Value) error { panic("read panic") }); !errors.Is(err, php.ErrHostPanic) || !errors.Is(err, php.ErrAborted) {
		t.Fatal("read panic did not abort", err)
	}
	if err := run(0); err != nil {
		t.Fatal(err)
	}
	if s := p.Stats(); s.Failed != 9 || s.Rebuilt != 8 || s.Idle != 1 {
		t.Fatal(s)
	}
}

func TestCancelDuringExecution(t *testing.T) {
	started := make(chan struct{})
	p := newPool(t, pool.Config{Size: 1, Program: program(t, `if ($input) wait_for_cancel();return 42;`),
		Bind: func(vm *php.VM) error {
			return vm.Bind("wait_for_cancel", func(ctx context.Context) { close(started); <-ctx.Done() })
		}})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	stop, trigger := context.WithCancel(ctx)
	defer trigger()
	ch := make(chan error, 1)
	go func() {
		_, err := p.Run(stop, php.Bool(true), nil)
		ch <- err
	}()
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if _, err := p.Run(ctx, php.Bool(false), nil); !errors.Is(err, pool.ErrFull) {
		t.Fatal(err)
	}
	trigger()
	if err := <-ch; !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if _, err := p.Run(ctx, php.Bool(false), nil); err != nil {
		t.Fatal(err)
	}
	if s := p.Stats(); s.Completed != 1 || s.Failed != 1 || s.Rejected != 1 || s.Rebuilt != 1 {
		t.Fatal(s)
	}
}

func TestTimeoutAndForeignInput(t *testing.T) {
	ctx := context.Background()
	p := newPool(t, pool.Config{Size: 1, Program: program(t, "if ($input) wait_for_timeout(); return 7;"),
		Limits: php.Limits{Timeout: 25 * time.Millisecond},
		Bind:   func(vm *php.VM) error { return vm.Bind("wait_for_timeout", func(ctx context.Context) { <-ctx.Done() }) }})
	if _, err := p.Run(ctx, php.Bool(true), nil); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
	foreign, err := php.New().Eval(ctx, "$v=2;return [[&$v]];")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = p.Run(ctx, foreign, nil); err == nil {
		t.Fatal("foreign reference accepted")
	}
	if _, err = p.Run(ctx, php.Null(), nil); err != nil {
		t.Fatal(err)
	}
}

func TestCancelWhileReading(t *testing.T) {
	p := newPool(t, pool.Config{Size: 1, Program: program(t, "return 42;")})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	r, err := p.Run(ctx, php.Null(), func(php.Value) error { cancel(); return nil })
	if !errors.Is(err, context.Canceled) || r.Slot != 1 || r.Stats.Steps == 0 {
		t.Fatal(r, err)
	}
	if _, err = p.Run(nil, php.Null(), nil); err != nil {
		t.Fatal(err)
	}
	if s := p.Stats(); s.Failed != 1 || s.Completed != 1 || s.Rebuilt != 1 || s.Idle != 1 {
		t.Fatal(s)
	}
}

// A non-tiny leaf can be finalized independently of the VM or request.
type marker struct{ data [128]byte }

//go:noinline
func requestWithMarker(t *testing.T, p *pool.Pool, collected chan<- struct{}, fail bool) {
	t.Helper()
	m := new(marker)
	runtime.SetFinalizer(m, func(*marker) { collected <- struct{}{} })
	ctx := context.WithValue(context.Background(), requestID{}, m)
	_, err := p.Run(ctx, php.Bool(fail), nil)
	if (err != nil) != fail {
		t.Fatal("unexpected result", err)
	}
}

func TestCollectRequestContexts(t *testing.T) {
	p := newPool(t, pool.Config{Size: 2, Program: program(t, `
		function rows(){ yield active(); yield false; }
		$g=rows();
		if (!$g->current()) throw new Exception('missing context');
		if ($input) throw new Exception('discard');
		return true;`),
		Bind: func(vm *php.VM) error {
			return vm.Bind("active", func(ctx context.Context) bool {
				_, ok := ctx.Value(requestID{}).(*marker)
				return ok
			})
		}})
	signals := make(chan struct{}, 2)
	requestWithMarker(t, p, signals, false)
	requestWithMarker(t, p, signals, true)
	deadline := time.NewTimer(5 * time.Second)
	defer deadline.Stop()
	for remaining := 2; remaining > 0; {
		runtime.GC()
		select {
		case <-signals:
			remaining--
		case <-deadline.C:
			t.Fatal("retained request contexts", remaining)
		case <-time.After(10 * time.Millisecond):
		}
	}
	if s := p.Stats(); s.Completed != 1 || s.Failed != 1 || s.Idle != 2 {
		t.Fatal(s)
	}
	runtime.KeepAlive(p)
}

func TestResetModes(t *testing.T) {
	entry := program(t, `function next_id(){static $n=0;return ++$n;} $seen=isset($x);$x=$input;return $seen ? 0 : next_id();`)
	var first php.Stats
	for _, discard := range []bool{true, false} {
		p := newPool(t, pool.Config{Program: entry, Size: 1, DiscardBuffers: discard})
		for idx := 0; idx < 32; idx++ {
			r, err := p.Run(context.Background(), php.Int(int64(idx)), func(v php.Value) error {
				if v != php.Int(1) {
					return errors.New("unexpected PHP state")
				}
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
			if discard && idx == 0 {
				first = r.Stats
			}
			if r.Stats != first || first.MemoryCharged <= 0 {
				t.Fatal(discard, idx, r)
			}
		}
	}
}
