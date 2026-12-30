package php

import "context"

// NewThrowable converts a Go error to a PHP object owned by this session.
// It may be passed to SetValue, Call or Invoke. PHP decides when to throw
// it. Use Throw to expose a public message and code. Ordinary causes stay
// private to Go. A hard stop returns an error and never creates an object.
func (vm *VM) NewThrowable(ctx context.Context, cause error) (Value, error) {
	if cause == nil {
		return Null(), ErrNilError
	}
	return vm.execute(ctx, func(r *run) Value { return r.newThrowable(cause) })
}

// NewThrowable creates an exception value within the active callback's
// budget. A hard stop aborts the execution even if the callback ignores it.
func (c *Call) NewThrowable(cause error) (Value, error) {
	if !c.valid() {
		return Null(), ErrCallExpired
	}
	if cause == nil {
		return Null(), ErrNilError
	}
	return c.capture(func(r *run) Value { return r.newThrowable(cause) })
}

func (r *run) newThrowable(cause error) Value {
	e := r.hostException(cause)
	if e.fatal() {
		panic(e)
	}
	if r.current != nil && e.thrown.IsNull() {
		e.locate(r.current)
	}
	return r.exception(e)
}

// ThrowableError reads a session-local PHP exception as a detached Go
// snapshot without executing PHP or changing the last execution's stats.
// The second result reports an invalid object or a busy VM.
func (vm *VM) ThrowableError(v Value) (*Error, error) {
	if !vm.acquire() {
		return nil, ErrBusy
	}
	defer vm.release()
	e, err := vm.checkedThrowable(v)
	if err != nil {
		return nil, err
	}
	return e.snapshot(), nil
}

func (vm *VM) checkedThrowable(v Value) (*Error, error) {
	if v.kind != KindObject || v.obj().id != vm.id || v.obj().exception == nil {
		return nil, &Error{Kind: "TypeError", Message: "expected a Throwable from the current PHP session"}
	}
	return phpThrown(v), nil
}

// ThrowableError reads an exception passed to the current callback.
// Returning this snapshot as the callback error rethrows the same object
// while the callback remains active. Edits to the snapshot stay in Go.
func (c *Call) ThrowableError(v Value) (*Error, error) {
	var snapshot *Error
	_, err := c.capture(func(r *run) Value {
		e, invalid := r.vm.checkedThrowable(v)
		if invalid != nil {
			panic(invalid)
		}
		snapshot = c.snapshot(e)
		return Null()
	})
	if err != nil {
		return nil, err
	}
	if snapshot.fatal() {
		return nil, snapshot
	}
	return snapshot, nil
}

// ThrowInto delivers a Go error at the current yield of a paused generator,
// including the active child of yield from. The result has the same shape as
// Next. A generator that has not yielded yet or has finished is rejected.
// Hard stops fail the operation before resumption and cannot enter PHP catch.
func (vm *VM) ThrowInto(ctx context.Context, gen Value, cause error) (key, value Value, ok bool, err error) {
	if cause == nil {
		return Null(), Null(), false, ErrNilError
	}
	_, err = vm.execute(ctx, func(r *run) Value {
		key, value, ok = r.next(gen, cause)
		return Null()
	})
	if err != nil {
		return Null(), Null(), false, err
	}
	return
}

// ThrowInto delivers a Go error to a paused generator within this callback.
func (c *Call) ThrowInto(gen Value, cause error) (key, value Value, ok bool, err error) {
	if !c.valid() {
		return Null(), Null(), false, ErrCallExpired
	}
	if cause == nil {
		return Null(), Null(), false, ErrNilError
	}
	return c.advance(gen, cause)
}
