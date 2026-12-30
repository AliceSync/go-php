package php_test

import (
	"context"
	"runtime"
	"testing"
	"time"

	php "github.com/AliceSync/go-php"
)

// A marker is a leaf, never a member of the VM's pointer cycle. Its size
// prevents it from sharing a tiny allocation with an unrelated live object.
type gcMarker struct{ payload [128]byte }
type gcKey struct{}

func gcSignal(ch chan<- string, label string) *gcMarker {
	m := new(gcMarker)
	runtime.SetFinalizer(m, func(*gcMarker) { ch <- label })
	return m
}

//go:noinline
func suspendedGCFixture(t *testing.T, ch chan<- string) (*php.VM, php.Value, *php.Call) {
	t.Helper()
	vm := php.New()
	var expired *php.Call
	must(t, vm.Register("save", func(c *php.Call, _ []php.Value) (php.Value, error) {
		expired = c
		if c.Context().Value(gcKey{}) == nil {
			t.Error("missing execution context")
		}
		return php.Int(1), nil
	}))
	callCtx := context.WithValue(ctx, gcKey{}, gcSignal(ch, "execution context"))
	g, e := vm.Eval(callCtx, `function stream(){try{yield save();yield 2;}finally{echo "done";}}return stream();`)
	must(t, e)
	_, v, _, e := vm.Next(callCtx, g)
	want(t, v, e, php.Int(1))
	return vm, g, expired
}

//go:noinline
func discardedGCFixture(t *testing.T, ch chan<- string) {
	t.Helper()
	vm := php.New()
	token := gcSignal(ch, "discarded VM")
	// The registered Go closure refers back to its own VM.
	must(t, vm.Bind("linked", func() int { runtime.KeepAlive(token); runtime.KeepAlive(vm); return 1 }))
	_, e := vm.Eval(ctx, `class Node{public $parent;public $cb;}
  function stream($node){yield $node;yield linked();}
  $n=new Node();$n->parent=$n;$n->cb=fn()=>$n;
  $a=[];$a[]=&$a;$g=stream($n);$g->current();`)
	must(t, e)
	runtime.KeepAlive(vm)
}
func TestGCRelease(t *testing.T) {
	ch := make(chan string, 2)
	vm, g, expired := suspendedGCFixture(t, ch)
	discardedGCFixture(t, ch)
	pending := map[string]bool{"execution context": true, "discarded VM": true}
	deadline := time.NewTimer(5 * time.Second)
	defer deadline.Stop()
	for len(pending) > 0 {
		runtime.GC()
		select {
		case name := <-ch:
			delete(pending, name)
		case <-deadline.C:
			t.Fatal("unreleased marker", pending)
		case <-time.After(10 * time.Millisecond):
		}
	}
	if expired.Context() != nil {
		t.Fatal("expired callback retained context")
	}
	_, v, _, e := vm.Next(ctx, g)
	want(t, v, e, php.Int(2))
	must(t, vm.CloseGenerator(ctx, g))
	runtime.KeepAlive(expired)
	runtime.KeepAlive(vm)
}
func TestGCGeneratorPopulation(t *testing.T) {
	vm := php.New()
	_, err := vm.Eval(ctx, `function pending(){yield 1;while(true)yield 2;}`)
	must(t, err)
	before := runtime.NumGoroutine()
	streams := make([]php.Value, 2000)
	for i := range streams {
		g, e := vm.Call(ctx, "pending")
		must(t, e)
		_, v, _, e := vm.Next(ctx, g)
		want(t, v, e, php.Int(1))
		streams[i] = g
	}
	runtime.GC()
	if n := runtime.NumGoroutine(); n > before+8 {
		t.Fatalf("suspended generators created goroutines: %d -> %d", before, n)
	}
	for _, g := range streams {
		must(t, vm.CloseGenerator(ctx, g))
	}
	must(t, vm.Reset())
	if _, _, _, e := vm.Next(ctx, streams[0]); e == nil {
		t.Fatal("retired generator was accepted")
	}
}

type sessionError struct{ marker *gcMarker }

func (*sessionError) Error() string { return "request marker" }

//go:noinline
func retainOnlySessionShell(t *testing.T, ch chan<- string) (*php.VM, *php.Call, *php.Execution) {
	t.Helper()
	vm := php.New()
	code, e := php.Compile(`class Cache { public static $reason; }
        function remember($error){Cache::$reason=$error;}
        return 1;`)
	must(t, e)
	ctx, target := php.WithExecution(context.WithValue(ctx, gcKey{}, gcSignal(ch, "session context")))
	var used *php.Call
	must(t, vm.RunSession(ctx, code, func(c *php.Call, _ php.Value) error {
		used = c
		issue, e := c.NewThrowable(&sessionError{gcSignal(ch, "field error")})
		if e != nil {
			return e
		}
		_, e = c.Call("remember", issue)
		return e
	}))
	must(t, vm.ResetForReuse())
	return vm, used, target
}

func TestGCSessionHandles(t *testing.T) {
	ch := make(chan string, 2)
	vm, used, target := retainOnlySessionShell(t, ch)
	deadline := time.NewTimer(5 * time.Second)
	defer deadline.Stop()
	pending := map[string]bool{"session context": true, "field error": true}
	for len(pending) > 0 {
		runtime.GC()
		select {
		case label := <-ch:
			delete(pending, label)
		case <-deadline.C:
			t.Fatal("retained session values", pending)
		case <-time.After(10 * time.Millisecond):
		}
	}
	if used.Context() != nil {
		t.Fatal("callback still active")
	}
	runtime.KeepAlive(target)
	runtime.KeepAlive(vm)
	runtime.KeepAlive(used)
}
