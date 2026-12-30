package php

import (
	"context"
	"errors"
)

// SessionFunc runs after a successful entry, inside the same top-level
// execution. Use call synchronously on this goroutine only. The entry value
// may be a PHP object, closure or generator. Copy out only plain data.
type SessionFunc func(call *Call, entry Value) error

// ErrNilSession means a session was requested without a callback.
var ErrNilSession = errors.New("PHP session requires a callback")

// RunSession runs a program and then calls fn while the VM is still owned.
// Entry, callback and nested calls share limits, stats and an Execution
// handle. The callback counts as one native frame. As with Run, the VM is
// not reset. Callback errors follow the same rules as registered functions.
func (vm *VM) RunSession(ctx context.Context, p *Program, fn SessionFunc) error {
	if fn == nil {
		return ErrNilSession
	}
	_, err := vm.runProgram(ctx, p, fn)
	return err
}

// RunFileSession is RunSession with an entry resolved as in RunFile.
func (vm *VM) RunFileSession(ctx context.Context, name string, fn SessionFunc) error {
	if fn == nil {
		return ErrNilSession
	}
	_, err := vm.execute(ctx, func(r *run) Value {
		return r.session(fn, r.runFile(name))
	})
	return err
}

func (r *run) session(fn SessionFunc, v Value) Value {
	// Reuse the native boundary for suspension, exception identity,
	// cancellation and panic handling. No PHP argument is writable.
	r.deliverError()
	return r.native(&nativeBinding{fn: func(c *Call, _ []Value) (Value, error) {
		return Null(), fn(c, v.share())
	}}, arguments{})
}
