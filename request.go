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
func NewRequest(parent context.Context, limits RequestLimits) (out *Request, err error) {
	defer func() {
		if x := recover(); x != nil {
			out, err = nil, hostPanic("HostError", "Go request context panic", x)
		}
	}()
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
	// Keep the marker between the timer and any host-defined AfterFunc.
	// The standard value context exposes only Context's four methods.
	// Cancellation still follows Done; no custom stop runs on our timer.
	parent = context.WithValue(parent, requestKey{}, req)
	if limits.Timeout > 0 {
		req.ctx, req.cancel = context.WithTimeout(parent, limits.Timeout)
	} else {
		req.ctx, req.cancel = context.WithCancel(parent)
	}
	return req, nil
}

func (req *Request) Context() context.Context { return req.ctx }

// These contexts delegate Err and Deadline to the exact same parent.
// A wrapped or detached context still needs independent budget checks.
func (req *Request) directContext(ctx context.Context) bool {
	if direct, ok := ctx.(*executionContext); ok {
		ctx = direct.Context
	}
	return ctx == req.ctx
}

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
	vm     atomic.Pointer[VM]
	marker errorRequest
	used   atomic.Bool

	// A caller that only needs InjectError never has to allocate channels.
	// Keep the channel identity stable even for the first subscriber after exit.
	mu            sync.Mutex
	stage         uint8
	started, done chan struct{}
}

const (
	executionStarted = 1
	executionDone    = 2
)

// Keep the parent on the context, never on the long-lived handle.
type executionContext struct {
	context.Context
	target *Execution
}

func (ctx *executionContext) Value(key any) any {
	if _, ok := key.(executionKey); ok {
		return ctx.target
	}
	return ctx.Context.Value(key)
}

func (e *Execution) subscribe(ch *chan struct{}, stage uint8) <-chan struct{} {
	e.mu.Lock()
	defer e.mu.Unlock()
	if *ch == nil {
		*ch = make(chan struct{})
		if e.stage >= stage {
			close(*ch)
		}
	}
	return *ch
}

func (e *Execution) signal(ch *chan struct{}, stage uint8) {
	e.mu.Lock()
	e.stage = stage
	if *ch != nil {
		close(*ch)
	}
	e.mu.Unlock()
}

// WithExecution binds a one-shot target to a context. Pass the returned
// context to one VM or pool invocation. Admission failures (e.g. a full
// pool) leave the handle unused and do not close its channels.
func WithExecution(ctx context.Context) (context.Context, *Execution) {
	if ctx == nil {
		ctx = context.Background()
	}
	e := new(Execution)
	return &executionContext{ctx, e}, e
}

// Started closes when this call can accept injections. Wait for the
// invocation result too, since an operation can fail before admission.
func (e *Execution) Started() <-chan struct{} { return e.subscribe(&e.started, executionStarted) }

// Done closes on VM exit, before a pool reads the returned value.
func (e *Execution) Done() <-chan struct{} { return e.subscribe(&e.done, executionDone) }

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
	e.signal(&e.done, executionDone)
}

// Inspect custom contexts before opening admission. A faulty host Context
// must not poison the VM. Plain background calls need no context lookup.
func (vm *VM) admit(ctx context.Context) (bound context.Context, release context.CancelFunc, req *Request, e *Execution, err error) {
	defer func() {
		if x := recover(); x != nil {
			err = hostPanic("HostError", "Go context panic", x)
		}
	}()
	parent := ctx
	if direct, ok := ctx.(*executionContext); ok {
		parent, e = direct.Context, direct.target
	} else {
		e, _ = ctx.Value(executionKey{}).(*Execution)
	}
	req, _ = parent.Value(requestKey{}).(*Request)
	bound = ctx
	if req != nil && parent != req.ctx {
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
		e.signal(&e.started, executionStarted)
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
