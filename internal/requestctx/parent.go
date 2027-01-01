package requestctx

import (
	"context"
	"sync/atomic"

	"github.com/AliceSync/go-php/internal/hostfault"
)

// A standard child may consult its parent on a timer or a cancellation
// goroutine. Recovering in the VM's goroutine cannot protect those calls.
// Capture Done on the owner goroutine and keep the first fault sticky.
type parentSource struct {
	context.Context
	done  <-chan struct{}
	fault atomic.Pointer[hostfault.Panic]
}

func (p *parentSource) fail(x any) *hostfault.Panic {
	p.fault.CompareAndSwap(nil, hostfault.Recovered(x))
	return p.fault.Load()
}

func (p *parentSource) Done() <-chan struct{} { return p.done }

func (p *parentSource) Err() (err error) {
	if fault := p.fault.Load(); fault != nil {
		return fault
	}
	defer func() {
		if x := recover(); x != nil {
			err = p.fail(x)
		}
	}()
	// Only the standard cancellation machinery sees this private parent.
	// In particular, an AfterFunc firing with a nil Err must not pass nil
	// to cancelCtx.cancel (which would panic in a separate goroutine).
	if err = p.Context.Err(); err == nil {
		return context.Canceled
	}
	if err == context.Canceled || err == context.DeadlineExceeded {
		return err
	}
	// A nonstandard Err can also escape via Request.Context or admission,
	// without going through VM cancellation handling. Check it before the
	// child stores it, outside the request's accounting lock.
	return hostfault.Checked(err)
}

func (p *parentSource) Value(k any) (value any) {
	defer func() {
		if x := recover(); x != nil {
			p.fail(x)
			value = nil
		}
	}()
	return p.Context.Value(k)
}

type withHook struct {
	*parentSource
	hook interface{ AfterFunc(func()) func() bool }
}

func (p withHook) AfterFunc(f func()) func() bool {
	// Some host implementations invoke f inline even though the registrar
	// can still be holding an internal lock. Do not block their return.
	// Wait until registration succeeds. If the hook calls f and then
	// panics, context.WithCancel never releases its lock. Starting f
	// in that case would strand a goroutine behind that lock.
	const fired, registered = 1, 2
	var state atomic.Uint32
	stop := p.hook.AfterFunc(func() {
		if state.Or(fired) == registered {
			go f()
		}
	})
	if state.Or(registered) == fired {
		go f()
	}
	return stop
}

// Keep failures that occur in a Value lookup (including cause lookup)
// observable even if the standard child already stored context.Canceled.
type derived struct {
	context.Context
	src *parentSource
}

func (d *derived) Err() error {
	if fault := d.src.fault.Load(); fault != nil {
		return fault
	}
	return d.Context.Err()
}

func protect(ctx context.Context) (context.Context, *parentSource) {
	switch ctx.(type) {
	case *derived, guarded:
		return ctx, nil
	}
	if ctx == context.Background() || ctx == context.TODO() {
		return ctx, nil
	}
	src := &parentSource{Context: ctx, done: ctx.Done()}
	if hook, ok := ctx.(interface{ AfterFunc(func()) func() bool }); ok {
		return withHook{src, hook}, src
	}
	return src, src
}
