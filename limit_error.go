package php

import "fmt"

// LimitKind identifies a configurable budget. It is also an errors.Is
// target. Timeouts continue to match context.DeadlineExceeded.
type LimitKind string

const (
	LimitSteps      LimitKind = "steps"
	LimitMemory     LimitKind = "memory"
	LimitOutput     LimitKind = "output"
	LimitDepth      LimitKind = "depth"
	LimitArray      LimitKind = "array"
	LimitExecutions LimitKind = "executions"
)

func (k LimitKind) Error() string { return "PHP " + string(k) + " limit exceeded" }

// LimitError describes a denied charge, before applying it. Steps are
// special: the VM consumes any remaining steps on a failed operation.
// For arrays, Used is the number of existing elements and Requested is
// the number to add (zero and the desired width for preallocation).
// Request is true for an aggregate limit, including an equal per-run cap.
// Otherwise the numbers refer to the active execution or host conversion.
type LimitError struct {
	Kind                   LimitKind
	Limit, Used, Requested int64
	Request                bool
}

func (e *LimitError) Error() string {
	return fmt.Sprintf("%s (limit=%d used=%d requested=%d)", e.Kind.Error(), e.Limit, e.Used, e.Requested)
}
func (e *LimitError) Unwrap() error { return ErrLimit }
func (e *LimitError) Is(target error) bool {
	k, ok := target.(LimitKind)
	return ok && e != nil && k == e.Kind
}

func denied(msg string, kind LimitKind, cap, used, requested int64, aggregate bool) *Error {
	return &Error{Kind: "LimitError", Message: msg, Cause: &LimitError{Kind: kind, Limit: cap, Used: used, Requested: requested, Request: aggregate}}
}

// Slow path only. A Request cannot be admitted on another VM until
// finish publishes this execution, so its prior totals are stable here.
func (r *run) budgetError(kind LimitKind, left, want int64) *Error {
	var msg string
	var cap, total, prior int64
	l := r.vm.limits
	req := r.request
	switch kind {
	case LimitSteps:
		msg, cap = "instruction budget exceeded", l.MaxSteps
		if req != nil {
			total, prior = req.limits.MaxSteps, req.totals.Steps
		}
	case LimitMemory:
		msg, cap = "allocation budget exceeded", l.MaxMemory
		if req != nil {
			total, prior = req.limits.MaxMemory, req.totals.MemoryCharged
		}
	case LimitOutput:
		msg, cap = "output limit exceeded", l.MaxOutput
		if req != nil {
			total, prior = req.limits.MaxOutput, req.totals.OutputBytes
		}
	}
	if total > 0 && cap == total-prior {
		return denied(msg, kind, total, total-left, want, true)
	}
	return denied(msg, kind, cap, cap-left, want, false)
}

func (r *run) arrayLimit(msg string, used, want int64) {
	panic(denied(msg, LimitArray, int64(r.vm.limits.MaxArray), used, want, false))
}

func (r *run) depthLimit(msg string) {
	panic(denied(msg, LimitDepth, int64(r.vm.limits.MaxDepth), int64(r.depth), 1, false))
}
