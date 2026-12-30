package php

import (
	"context"
	"errors"
)

var (
	// ErrNotRunning means that no interpreter execution accepts injections.
	ErrNotRunning = errors.New("no active PHP execution")
	// ErrErrorPending means an earlier injection has not been delivered.
	ErrErrorPending = errors.New("a PHP error is already pending")
	// ErrNilError is returned when an error injection has no cause.
	ErrNilError = errors.New("expected a non-nil error")
)

// ErrorEvent is a detached error at a matching PHP catch or at the
// top-level Go boundary. A rethrow may produce another event. Cause is
// deliberately retained for errors.Is, so handle the data as private.
type ErrorEvent struct {
	Error  *Error `json:"-"`
	Caught bool
}

// WithErrorObserver runs observe synchronously on each matching catch and
// each uncaught execution failure. It cannot suppress or replace errors.
// Its context is valid only for the call. Do not reenter the VM or block.
// Catch snapshots use the execution allocation budget. An observer panic
// aborts execution and preserves the original failure.
func WithErrorObserver(observe func(context.Context, ErrorEvent)) Option {
	return func(vm *VM) { vm.observe = observe }
}

// LastError returns a detached copy of the last top-level failure, or
// the last PHP exception caught during a successful execution. It returns
// (nil, nil) after clean success or reset. The second result is ErrBusy
// if the VM is active. Setup and inspection APIs do not change the result.
func (vm *VM) LastError() (*Error, error) {
	if !vm.acquire() {
		return nil, ErrBusy
	}
	defer vm.release()
	if vm.lastError == nil {
		return nil, nil
	}
	return vm.lastError.snapshot(), nil
}

// Raise schedules an exception on return from this synchronous callback.
// Return from Go promptly. A callback returning an explicit non-nil error
// takes precedence over an ordinary Raise. Hard stops take precedence over
// both. Raise is useful for Bind callbacks with no error return.
func (c *Call) Raise(cause error) error {
	if !c.valid() {
		return ErrCallExpired
	}
	if cause == nil {
		return ErrNilError
	}
	if c.r.nativeArgs.raised != nil {
		return ErrErrorPending
	}
	c.r.nativeArgs.raised = cause
	return nil
}

type errorRequest struct {
	cause error
	// restore identifies the same admission after delivery. A marker has
	// no cause. An injection holds no reference to a previous request.
	restore *errorRequest
}

// A single atomic gate represents idle (nil), a non-interruptible API
// or teardown (exclusive), an interpreter run open to errors, or exactly
// one pending request. Only the owning goroutine consumes the request.
var acceptingErrors, exclusive errorRequest

// InjectError queues one error in the currently executing VM. This method
// alone may be called concurrently with execution. Delivery is cooperative:
// a successful callback, interpreter checkpoint or execution exit. It
// cannot interrupt a blocked Go function. No injection survives the run.
// Do not retain a pool VM. Use Call.Raise in pool callbacks instead.
//
// A nil return acknowledges acceptance, not whether a PHP catch has run.
// An existing execution failure takes priority over a pending ordinary
// injection. A non-nil result means that nothing was enqueued.
func (vm *VM) InjectError(cause error) error {
	if cause == nil {
		return ErrNilError
	}
	open := vm.gate.Load()
	if open == nil || open == &exclusive {
		return ErrNotRunning
	}
	if open.cause != nil {
		return ErrErrorPending
	}
	return vm.inject(open, cause)
}

func (vm *VM) inject(open *errorRequest, cause error) error {
	if vm.gate.CompareAndSwap(open, &errorRequest{cause: cause, restore: open}) {
		return nil
	}
	q := vm.gate.Load()
	if q != nil && (q.restore == open || q == open) {
		return ErrErrorPending
	}
	return ErrNotRunning
}

// Only deliver at interpreter boundaries where it is safe to transfer
// control to PHP. A budget poll inside a mutation is not such a boundary.
func (r *run) deliverError() {
	if q := r.vm.gate.Load(); q != nil && q.cause != nil && r.replay == nil {
		r.raisePending(q)
	}
}

func (r *run) raisePending(q *errorRequest) {
	r.poll()
	r.vm.gate.Store(q.restore)
	panic(r.hostException(q.cause))
}

func (e *Error) snapshotCost() int {
	cost := 96
	for p := e; p != nil; p = p.Previous {
		cost += 192 + 80*len(p.Trace)
	}
	return cost
}

// An observer gets its own snapshot. Never expose a PHP object or a
// mutable trace shared with the VM, LastError or the original caller.
func (r *run) notifyError(e *Error, handled bool) (failure *Error) {
	snapshot := e.snapshot()
	// Repeatedly catching an existing object is cheap in PHP. Bound
	// copies made for a host observer using the same rule as Call.
	if handled {
		r.alloc(snapshot.snapshotCost())
	}
	active := r.active
	r.active = nil
	defer func() {
		r.active = active
		if x := recover(); x != nil {
			r.observerFailed = true
			cause, _ := x.(error)
			failure = hostFailure("HostError", "Go error observer panic", Abort(errors.Join(cause, e.snapshot())))
		}
	}()
	r.vm.observe(r.context(), ErrorEvent{Error: snapshot, Caught: handled})
	return nil
}

func (r *run) onCatch(e *Error) {
	// Keep only the last identity during the run. With no observer the
	// common rethrow loop needs just one snapshot at the Go boundary.
	r.lastCaught = e
	if r.vm.observe != nil {
		if failure := r.notifyError(e, true); failure != nil {
			panic(failure)
		}
		r.poll()
		r.checkHandlerStop(e)
	}
}

func (r *run) pendingFailure(q *errorRequest, primary bool) (e *Error) {
	defer func() {
		if x := recover(); x != nil {
			e = caught(x)
		}
	}()
	if primary {
		e, _ = r.translateHost(q.cause)
		return e
	}
	return r.hostException(q.cause)
}

// Check a concurrent hard stop before an ordinary failure can enter
// a catch or finally block. Ordinary injections remain pending.
func (r *run) checkHandlerStop(primary *Error) {
	if q := r.vm.gate.Load(); q != nil && q.cause != nil {
		if stop := r.overrideWithStop(q, primary); stop != primary {
			panic(stop)
		}
	}
}

func (r *run) overrideWithStop(q *errorRequest, primary *Error) *Error {
	if stop := r.pendingFailure(q, true); stop.fatal() {
		stop.Cause = errors.Join(stop.Cause, primary.snapshot())
		return stop
	}
	return primary
}

// The caller has atomically closed delivery and taken the final request.
// No earlier exception may disappear because a later injection arrived.
func (r *run) finishError(x any, pending *errorRequest) *Error {
	var e *Error
	if x != nil {
		e = caught(x)
	}
	if pending != nil && pending.cause != nil {
		if e == nil {
			e = r.pendingFailure(pending, false)
		} else if !e.fatal() {
			e = r.overrideWithStop(pending, e)
		}
	}
	if r.vm.observe != nil && !r.observerFailed {
		if stop := r.notifyError(e, false); stop != nil {
			e = stop
		}
	}
	r.vm.lastError = e.snapshot()
	return r.vm.lastError.snapshot()
}
