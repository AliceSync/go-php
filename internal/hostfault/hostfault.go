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
	cause error
	once  sync.Once
	safe  error
}

func Recovered(value any) *Panic {
	err, _ := value.(error)
	return &Panic{cause: err}
}

func (e *Panic) Error() string { return ErrPanic.Error() }

// Inspect the private chain only if the caller asks for it. Never invoke
// host code while unwinding a panic, including on cancellation goroutines.
func (e *Panic) Unwrap() error {
	e.once.Do(func() {
		safe, failure := protect(e.cause, nil, true)
		if failure != nil {
			e.safe = ErrInvalid
		} else {
			e.safe = safe
		}
	})
	return e.safe
}
func (e *Panic) Is(target error) bool { return target == ErrAborted || target == ErrPanic }
