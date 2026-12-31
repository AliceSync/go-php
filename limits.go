package php

import (
	"context"
	"errors"
)

var (
	ErrInvalidLimits = errors.New("negative PHP resource limit")
	ErrInvalidOption = errors.New("nil PHP VM option")
	ErrUninitialized = errors.New("PHP VM must be initialized with New or NewChecked")
)

// Validate rejects negative settings. Zero inherits the existing field.
// The VM clamps MaxDepth to 1024 even on trusted configurations.
func (l Limits) Validate() error {
	if l.Timeout < 0 || l.MaxSteps < 0 || l.MaxMemory < 0 || l.MaxDepth < 0 || l.MaxOutput < 0 || l.MaxArray < 0 {
		return ErrInvalidLimits
	}
	return nil
}

// NewChecked reports invalid options and failures in a host-supplied
// Option before any script can run.
func NewChecked(options ...Option) (vm *VM, err error) {
	defer func() {
		if x := recover(); x != nil {
			vm, err = nil, hostPanic("HostError", "Go VM option panic", x)
		}
	}()
	vm = newVM()
	for _, opt := range options {
		if opt == nil {
			return nil, ErrInvalidOption
		}
		opt(vm)
		if vm.setupErr != nil {
			return nil, vm.setupErr
		}
	}
	// Instrumentation must observe reads, instructions and whole frames.
	if vm.inspect != nil || vm.diagnostics != nil {
		vm.noFast = true
	}
	return vm, nil
}

func (vm *VM) ready() error {
	if vm == nil || vm.id == nil {
		return ErrUninitialized
	}
	return vm.setupErr
}

// Limits returns the configured per-execution limits between calls.
func (vm *VM) Limits() (Limits, error) {
	if err := vm.ready(); err != nil {
		return Limits{}, err
	}
	if !vm.acquire() {
		return Limits{}, ErrBusy
	}
	defer vm.release()
	return vm.limits, nil
}

// Limits returns the effective ceilings for the current execution,
// including any narrower per-run and cumulative request budgets.
func (c *Call) Limits() (Limits, error) {
	if !c.valid() {
		return Limits{}, ErrCallExpired
	}
	return c.r.vm.limits, nil
}

// Stats reports consumption so far, including the active callback.
func (c *Call) Stats() (Stats, error) {
	if !c.valid() {
		return Stats{}, ErrCallExpired
	}
	return c.r.stats(), nil
}

type runLimitsKey struct{}

// WithRunLimits tightens limits for each VM or pool invocation using the
// returned context. Fields are intersected, never added or raised. The
// timeout starts on VM admission. Use a context deadline for the queue,
// and NewRequest for a shared cumulative budget across invocations.
func WithRunLimits(ctx context.Context, l Limits) (bound context.Context, err error) {
	if err = l.Validate(); err != nil {
		return nil, err
	}
	if ctx == nil {
		ctx = context.Background()
	}
	defer contextPanic(&err)
	if prev, ok := ctx.Value(runLimitsKey{}).(*Limits); ok {
		l = l.intersect(*prev)
	}
	return context.WithValue(ctx, runLimitsKey{}, &l), nil
}

func lowerPositive[T ~int | ~int64](a, b T) T {
	if a == 0 || b > 0 && b < a {
		return b
	}
	return a
}

func (l Limits) intersect(other Limits) Limits {
	return Limits{
		Timeout:   lowerPositive(l.Timeout, other.Timeout),
		MaxSteps:  lowerPositive(l.MaxSteps, other.MaxSteps),
		MaxDepth:  lowerPositive(l.MaxDepth, other.MaxDepth),
		MaxArray:  lowerPositive(l.MaxArray, other.MaxArray),
		MaxMemory: lowerPositive(l.MaxMemory, other.MaxMemory),
		MaxOutput: lowerPositive(l.MaxOutput, other.MaxOutput),
	}
}

// A pool binds $input before admission. Check array-valued globals and
// constants if the call has narrowed MaxArray. This does not walk into
// existing PHP objects, closures or suspended frames.
func (r *run) checkRunArrays() {
	check := func(v Value) {
		if v = v.read(); v.kind == KindArray {
			r.poll()
			r.validate(v)
		}
	}
	g := &r.vm.globals
	check(g.binding)
	for _, v := range g.more {
		check(v)
	}
	for _, v := range r.vm.consts {
		check(v)
	}
}
