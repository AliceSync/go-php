package php

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"time"

	"github.com/AliceSync/go-php/internal/requestctx"
)

var (
	ErrRequestBusy   = errors.New("PHP request already has an active execution")
	ErrExecutionUsed = errors.New("PHP execution handle already used")
)

// RequestLimits caps a sequence of top-level VM calls. Zero leaves that
// aggregate uncapped. Per-call VM limits still apply to every execution.
type RequestLimits struct {
	MaxSteps, MaxMemory, MaxOutput int64
	MaxExecutions                  int64
	Timeout                        time.Duration
}

// RequestStats contains completed calls only, including failed executions.
type RequestStats struct {
	Executions                        int64
	Steps, MemoryCharged, OutputBytes int64
	PeakDepth                         int
}

type requestKey = requestctx.Key

// Request owns a cumulative budget. Pass Context() to each VM or pool
// operation. Calls sharing this budget must be sequential. Do not copy.
type Request struct {
	ctx    context.Context
	cancel context.CancelFunc
	limits RequestLimits
	mu     sync.Mutex
	active bool
	saved  Limits
	totals RequestStats
}

// NewRequest starts the wall clock immediately. Close the request when done.
func NewRequest(parent context.Context, limits RequestLimits) (*Request, error) {
	if limits.MaxSteps < 0 || limits.MaxMemory < 0 || limits.MaxOutput < 0 || limits.Timeout < 0 || limits.MaxExecutions < 0 {
		return nil, errors.New("negative PHP request limit")
	}
	if parent == nil {
		parent = context.Background()
	}
	if parent.Value(requestKey{}) != nil {
		return nil, errors.New("nested PHP request budgets are not supported")
	}
	req := &Request{limits: limits}
	if limits.Timeout > 0 {
		req.ctx, req.cancel = context.WithTimeout(parent, limits.Timeout)
	} else {
		req.ctx, req.cancel = context.WithCancel(parent)
	}
	req.ctx = context.WithValue(req.ctx, requestKey{}, req)
	return req, nil
}

func (req *Request) Context() context.Context { return req.ctx }

// Close cancels this request and any in-flight execution cooperatively.
func (req *Request) Close() { req.cancel() }
func (req *Request) Stats() RequestStats {
	req.mu.Lock()
	defer req.mu.Unlock()
	return req.totals
}

func (req *Request) begin(vm *VM) error {
	req.mu.Lock()
	defer req.mu.Unlock()
	if req.active {
		return ErrRequestBusy
	}
	if err := req.ctx.Err(); err != nil {
		return err
	}
	l, t := req.limits, req.totals
	if l.MaxExecutions > 0 && t.Executions >= l.MaxExecutions {
		return &Error{Kind: "LimitError", Message: "request execution count exceeded", Cause: ErrLimit}
	}
	if l.MaxSteps > 0 && t.Steps >= l.MaxSteps {
		return &Error{Kind: "LimitError", Message: "request instruction budget exhausted", Cause: ErrLimit}
	}
	req.saved, req.active = vm.limits, true
	// The VM is exclusively owned. All fast paths see the same reduced
	// caps and stats base as the bytecode interpreter.
	if l.MaxSteps > 0 {
		vm.limits.MaxSteps = min(vm.limits.MaxSteps, l.MaxSteps-t.Steps)
	}
	if l.MaxMemory > 0 {
		vm.limits.MaxMemory = min(vm.limits.MaxMemory, l.MaxMemory-t.MemoryCharged)
	}
	if l.MaxOutput > 0 {
		vm.limits.MaxOutput = min(vm.limits.MaxOutput, l.MaxOutput-t.OutputBytes)
	}
	return nil
}

func (req *Request) finish(vm *VM) {
	req.mu.Lock()
	defer req.mu.Unlock()
	t, s := &req.totals, vm.last
	t.Executions++
	t.Steps += s.Steps
	t.MemoryCharged += s.MemoryCharged
	t.OutputBytes += s.OutputBytes
	t.PeakDepth = max(t.PeakDepth, s.PeakDepth)
	vm.limits, req.active = req.saved, false
}

type executionKey struct{}

// Execution targets exactly one admitted top-level call. It can be kept
// after a VM is returned to a pool. Its token is never reused. Do not copy.
type Execution struct {
	used          atomic.Bool
	vm            atomic.Pointer[VM]
	marker        errorRequest
	started, done chan struct{}
}

// WithExecution binds a one-shot target to a context. Pass the returned
// context to one VM or pool invocation. Admission failures (e.g. a full
// pool) leave the handle unused and do not close its channels.
func WithExecution(ctx context.Context) (context.Context, *Execution) {
	if ctx == nil {
		ctx = context.Background()
	}
	e := &Execution{started: make(chan struct{}), done: make(chan struct{})}
	return context.WithValue(ctx, executionKey{}, e), e
}

// Started closes when this call can accept injections. Wait for the
// invocation result too, since an operation can fail before admission.
func (e *Execution) Started() <-chan struct{} { return e.started }

// Done closes on VM exit, before a pool reads the returned value.
func (e *Execution) Done() <-chan struct{} { return e.done }

// InjectError cannot reach a later invocation, even on the very same VM.
func (e *Execution) InjectError(cause error) error {
	if cause == nil {
		return ErrNilError
	}
	vm := e.vm.Load()
	if vm == nil {
		return ErrNotRunning
	}
	return vm.inject(&e.marker, cause)
}

func (e *Execution) finish() {
	e.vm.Store(nil)
	close(e.done)
}

// Inspect custom contexts before opening admission. A faulty host Context
// must not poison the VM. Plain background calls need no context lookup.
func (vm *VM) admit(ctx context.Context) (bound context.Context, release context.CancelFunc, req *Request, e *Execution, err error) {
	defer func() {
		if x := recover(); x != nil {
			err = hostPanic("HostError", "Go context panic", x)
		}
	}()
	req, _ = ctx.Value(requestKey{}).(*Request)
	e, _ = ctx.Value(executionKey{}).(*Execution)
	bound = ctx
	if req != nil {
		bound, release = requestctx.Guard(ctx)
	}
	if e != nil && !e.used.CompareAndSwap(false, true) {
		return nil, release, nil, nil, ErrExecutionUsed
	}
	if req != nil {
		if err = req.begin(vm); err != nil {
			if e != nil {
				e.used.Store(false)
			}
			return nil, release, nil, nil, err
		}
	}
	if e == nil {
		vm.gate.Store(&acceptingErrors)
	} else {
		vm.gate.Store(&e.marker)
		e.vm.Store(vm)
		close(e.started)
	}
	return bound, release, req, e, nil
}

func (r *run) stopContexts(primary error) *Error {
	var failure *Error
	for _, cancel := range [2]context.CancelFunc{r.cancel, r.releaseRequest} {
		if cancel == nil {
			continue
		}
		if x := requestctx.Stop(cancel); x != nil {
			failure = hostPanic("HostError", "Go context cleanup panic", x)
			if primary != nil {
				failure.Cause = errors.Join(failure.Cause, primary)
			}
			primary = failure
		}
	}
	return failure
}
