// Package requestctx shares request cancellation between the interpreter
// and pool admission, including across context.WithoutCancel.
package requestctx

import "context"

type Key struct{}
type owner interface{ Context() context.Context }
type guarded struct{ context.Context }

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
	if ctx.Done() == parent.Done() {
		return ctx, nil
	}
	var merged context.Context
	var cancel context.CancelFunc
	deadline, hasDeadline := parent.Deadline()
	if hasDeadline {
		merged, cancel = context.WithDeadline(ctx, deadline)
	} else {
		merged, cancel = context.WithCancel(ctx)
	}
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
	return guarded{merged}, func() { stop(); cancel() }
}

// Stop contains failures from a custom Context.AfterFunc stop hook.
func Stop(cancel context.CancelFunc) (failure any) {
	defer func() { failure = recover() }()
	cancel()
	return nil
}
