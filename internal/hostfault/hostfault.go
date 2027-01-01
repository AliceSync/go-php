// Package hostfault shares redacted panic diagnostics between VM, pool
// and cancellation paths without importing the interpreter.
package hostfault

import (
	"errors"
	"sync"
)

var (
	ErrAborted = errors.New("PHP execution aborted by host")
	ErrPanic   = errors.New("PHP host operation panicked")
)

// Panic retains only error values. In particular, never call String or
// Error on the panic value while unwinding a callback.
type Panic struct {
	cause panicCause
	once  sync.Once
	safe  error
}

func Recovered(value any) *Panic {
	err, _ := value.(error)
	return &Panic{cause: panicCause{err: err}}
}

func (e *Panic) Error() string { return ErrPanic.Error() }

// Inspect the private chain only if the caller asks for it. Never invoke
// host code while unwinding a panic, including on cancellation goroutines.
func (e *Panic) Unwrap() error {
	e.once.Do(func() {
		safe, failure := protect(e.cause.err, nil, &e.cause)
		if failure != nil {
			e.safe = ErrInvalid
		} else {
			e.safe = safe
		}
	})
	return e.safe
}
func (e *Panic) Is(target error) bool { return target == ErrAborted || target == ErrPanic }

// A recovered value may itself contain previously recovered errors. Cache
// just one Unwrap at a time. Inner and outer queries share these results,
// but never wait for another node while holding this node's Once.
type panicCause struct {
	err      error
	once     sync.Once
	invalid  bool
	children []panicCause
}

func (c *panicCause) read() {
	// Once also completes when Unwrap panics. Remember an interrupted
	// read so later queries cannot mistake the failed node for a leaf.
	c.invalid = true
	switch e := c.err.(type) {
	case interface{ Unwrap() error }:
		if next := e.Unwrap(); next != nil {
			c.children = []panicCause{{err: next}}
		}
	case interface{ Unwrap() []error }:
		children := e.Unwrap()
		// The parent already consumes one node. Do not copy a group
		// which could never fit even when queried on its own.
		if len(children) >= maxNodes {
			return
		}
		c.children = make([]panicCause, len(children))
		for i, child := range children {
			c.children[i].err = child
		}
	}
	c.invalid = false
}
