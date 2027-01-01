package php_test

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	php "github.com/AliceSync/go-php"
	"github.com/AliceSync/go-php/pool"
)

// A VM error can be queried by Go, kept past Reset, and passed through a
// different callback. Neither a second panic nor the query order should
// change which cause the caller sees.
type replayCause struct {
	leaf  *fs.PathError
	reads atomic.Int32
}

func (*replayCause) Error() string { return "private inventory error" }
func (e *replayCause) Unwrap() error {
	if e.reads.Add(1) != 1 {
		panic("repeated Unwrap")
	}
	return e.leaf
}

func newReplayCause() *replayCause {
	return &replayCause{leaf: &fs.PathError{Op: "read", Path: "private path", Err: fs.ErrPermission}}
}

func (e *replayCause) matches(err error, hard bool) bool {
	var path *fs.PathError
	return errors.As(err, &path) && path == e.leaf && errors.Is(err, e) && errors.Is(err, fs.ErrPermission) &&
		!errors.Is(err, php.ErrInvalidHostError) && errors.Is(err, php.ErrHostPanic) == hard &&
		errors.Is(err, php.ErrAborted) == hard && !strings.Contains(err.Error(), "private")
}

func TestHostErrorReplay(t *testing.T) {
	for _, route := range []struct {
		name                   string
		firstPanic, relayPanic bool
	}{
		{"return-return", false, false},
		{"return-panic", false, true},
		{"panic-return", true, false},
		{"panic-panic", true, true},
	} {
		for _, firstQuery := range []string{"before", "after"} {
			for _, session := range []string{"same", "reset", "reuse", "new"} {
				for _, fast := range []bool{false, true} {
					name := fmt.Sprintf("%s/%s/%s/fast=%t", route.name, firstQuery, session, fast)
					t.Run(name, func(t *testing.T) {
						checkErrorReplay(t, route.firstPanic, route.relayPanic, firstQuery == "before", session, fast)
					})
				}
			}
		}
	}
}

func checkErrorReplay(t *testing.T, firstPanic, relayPanic, queryFirst bool, session string, fast bool) {
	t.Helper()
	original := newReplayCause()
	vm := php.New(php.WithOptimizations(fast))
	must(t, vm.Bind("read_inventory", func() error {
		if firstPanic {
			panic(original)
		}
		return original
	}))
	_, first := vm.Eval(nil, "read_inventory();")
	saved := lastError(t, vm)
	if first == nil || saved == nil {
		t.Fatal("missing initial error")
	}
	if firstPanic && original.reads.Load() != 0 {
		t.Fatal("panic cause read before query")
	}
	if queryFirst && !original.matches(first, firstPanic) {
		t.Fatal("missing initial cause")
	}
	switch session {
	case "reset":
		must(t, vm.Reset())
	case "reuse":
		must(t, vm.ResetForReuse())
	case "new":
		vm = php.New(php.WithOptimizations(fast))
	}
	must(t, vm.Bind("relay", func() error {
		if relayPanic {
			panic(first)
		}
		return first
	}))
	_, second := vm.Eval(nil, "relay();")
	last := lastError(t, vm)
	hard := firstPanic || relayPanic
	if last == nil || last.Catchable() == hard || !original.matches(second, hard) || !original.matches(last, hard) {
		t.Fatalf("relay changed cause or catchability: %v", second)
	}
	if !original.matches(first, firstPanic) || !original.matches(saved, firstPanic) || original.reads.Load() != 1 {
		t.Fatalf("original error no longer queryable, reads=%d", original.reads.Load())
	}
	v, err := vm.Eval(nil, "return 42;")
	want(t, v, err, php.Int(42))
	if after := lastError(t, vm); after != nil {
		t.Fatalf("stale error %v", after)
	}
}

// Query one shared failure from independent pool callbacks. Every failed
// attempt retires its slot. A successful pass over all slots must be clean.
func TestPoolSharedPanicReplay(t *testing.T) {
	const slots, clients = 4, 12
	original := newReplayCause()
	vm := php.New()
	must(t, vm.Bind("failure", func() { panic(original) }))
	_, initial := vm.Eval(nil, "failure();")
	if initial == nil {
		t.Fatal("missing error")
	}
	must(t, vm.Reset())
	p, err := php.Compile("return $input + 1;")
	must(t, err)
	workers, err := pool.New(pool.Config{Program: p, Size: slots, MaxWaiting: clients})
	must(t, err)
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := range clients {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			_, err := workers.Run(nil, php.Int(int64(i)), func(php.Value) error {
				if i%2 == 0 {
					panic(initial)
				}
				return initial
			})
			if !original.matches(err, true) {
				t.Errorf("reader %d: lost cause: %v", i, err)
			}
		}()
	}
	close(start)
	wg.Wait()
	if !original.matches(initial, true) || original.reads.Load() != 1 {
		t.Fatal("pool reread or lost original cause")
	}
	for range slots {
		report, err := workers.Run(nil, php.Int(41), func(v php.Value) error {
			if v != php.Int(42) {
				t.Error("unexpected result", v)
			}
			return nil
		})
		must(t, err)
		if report.LastError != nil {
			t.Error(report.LastError)
		}
	}
	if s := workers.Stats(); s.Failed != clients || s.Rebuilt != clients || s.Completed != slots || s.Idle != slots || s.Waiting != 0 {
		t.Fatal(s)
	}
}

// The observer's failure and the original event both refer to the same
// panic. Reading either side of this join must leave the other side usable.
func TestObserverPanicReplay(t *testing.T) {
	cause := newReplayCause()
	var seen *php.Error
	vm := php.New(php.WithErrorObserver(func(_ context.Context, event php.ErrorEvent) {
		if event.Caught || seen != nil {
			t.Error("unexpected observer call")
		}
		seen = event.Error
		panic(seen)
	}))
	must(t, vm.Bind("read_inventory", func() { panic(cause) }))
	_, err := vm.Eval(nil, "try { read_inventory(); } catch (Throwable $e) { $caught = 1; }")
	if _, ok := vm.Get("caught"); ok || seen == nil || seen.Catchable() {
		t.Fatal("observer did not see an uncatchable error")
	}
	last := lastError(t, vm)
	must(t, vm.ResetForReuse())
	for _, saved := range []error{err, seen, last} {
		if !cause.matches(saved, true) {
			t.Fatalf("missing observer cause: %v", saved)
		}
	}
	if cause.reads.Load() != 1 {
		t.Fatalf("observer reads=%d", cause.reads.Load())
	}
}

func TestPanicReplayAcrossAPIs(t *testing.T) {
	cause := newReplayCause()
	_, initErr := php.NewChecked(func(*php.VM) { panic(cause) })
	p, err := php.Compile("return 1;")
	must(t, err)
	listingErr := p.Disassemble(failedListing{initErr})
	_, compileErr := php.CompileContext(brokenClock{context.Background(), listingErr, "Err"}, "return 1;")
	vm := php.New()
	must(t, vm.Bind("raise_it", func(c *php.Call) error { return c.Raise(compileErr) }))
	must(t, vm.Bind("inject_it", func() error { return vm.InjectError(compileErr) }))
	for _, fn := range []string{"raise_it", "inject_it"} {
		_, err := vm.Eval(nil, "try { "+fn+"(); } catch (Throwable $e) { $caught = 1; } finally { $finished = 1; }")
		if !cause.matches(err, true) {
			t.Fatalf("%s changed cause: %v", fn, err)
		}
		for _, name := range []string{"caught", "finished"} {
			if _, ok := vm.Get(name); ok {
				t.Fatalf("%s: hard stop ran PHP handler", fn)
			}
		}
	}
	v, err := vm.NewThrowable(nil, compileErr)
	if !v.IsNull() || !cause.matches(err, true) {
		t.Fatal("hard stop converted to PHP exception")
	}
	for _, saved := range []error{initErr, listingErr, compileErr} {
		if !cause.matches(saved, true) {
			t.Fatalf("missing cause: %v", saved)
		}
	}
	if cause.reads.Load() != 1 {
		t.Fatalf("reads=%d", cause.reads.Load())
	}
	v, err = vm.Eval(nil, "return 42;")
	want(t, v, err, php.Int(42))
}
