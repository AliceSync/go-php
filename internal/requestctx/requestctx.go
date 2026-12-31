// Package requestctx shares request cancellation between the interpreter
// and pool admission, including across context.WithoutCancel.
package requestctx

import (
	"context"
	"time"
)

type Key struct{}
type owner interface{ Context() context.Context }
type guarded struct{ context.Context }

// Cancellation from a timer or an AfterFunc runs on a separate goroutine.
// A custom parent's stop hook must run only during synchronous cleanup,
// where the VM or pool can turn a panic into a host error.
func isolateStop(ctx context.Context) (context.Context, context.CancelFunc) {
	if _, ok := ctx.(interface{ AfterFunc(func()) func() bool }); ok {
		return context.WithCancel(ctx)
	}
	return ctx, nil
}

// If a deadline query fails after registering an AfterFunc, unregister
// it synchronously. A secondary stop panic cannot mask the original one.
func derive(ctx context.Context, deadline time.Time, timed bool) (child context.Context, cancel, release context.CancelFunc) {
	ctx, src := protect(ctx)
	ctx, release = isolateStop(ctx)
	if release != nil {
		defer func() {
			if child == nil {
				Stop(release)
			}
		}()
	}
	if timed {
		child, cancel = context.WithDeadline(ctx, deadline)
	} else {
		child, cancel = context.WithCancel(ctx)
	}
	if src != nil {
		child = &derived{child, src}
		if src.fault.Load() != nil {
			cancel()
		}
	}
	return
}

// New wraps a request marker. Its value context masks optional host
// hooks, so cleanup cannot call a user stop hook from a timer.
func New(ctx context.Context, owner any, timeout time.Duration) (context.Context, context.CancelFunc) {
	parent := context.WithValue(ctx, Key{}, owner)
	var end time.Time
	if timeout > 0 {
		end = time.Now().Add(timeout)
	}
	child, cancel, _ := derive(parent, end, timeout > 0)
	return child, cancel
}

func WithDeadline(ctx context.Context, deadline time.Time) (context.Context, context.CancelFunc) {
	child, cancel, release := derive(ctx, deadline, true)
	if release == nil {
		return child, cancel
	}
	return child, func() { cancel(); release() }
}

// Guard keeps the caller's values and deadline while enforcing the
// original request cancellation. A nil release needs no cleanup.
func Guard(ctx context.Context) (context.Context, context.CancelFunc) {
	if _, ok := ctx.(guarded); ok {
		return ctx, nil
	}
	req, ok := ctx.Value(Key{}).(owner)
	if !ok {
		return ctx, nil
	}
	parent := req.Context()
	if ctx == parent || ctx.Done() == parent.Done() {
		return ctx, nil
	}
	deadline, hasDeadline := parent.Deadline()
	merged, cancel, release := derive(ctx, deadline, hasDeadline)
	// When the request deadline fires the merged timer supplies exactly
	// DeadlineExceeded. Forwarding it as a cancel would change its cause.
	propagate := func() {
		if !hasDeadline || parent.Err() != context.DeadlineExceeded {
			cancel()
		}
	}
	if parent.Err() != nil {
		propagate()
	}
	stop := context.AfterFunc(parent, propagate)
	return guarded{merged}, func() {
		stop()
		cancel()
		if release != nil {
			release()
		}
	}
}

// Stop contains failures from a custom Context.AfterFunc stop hook.
func Stop(cancel context.CancelFunc) (failure any) {
	defer func() { failure = recover() }()
	cancel()
	return nil
}
