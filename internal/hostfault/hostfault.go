// Package hostfault shares redacted panic diagnostics between VM, pool
// and cancellation paths without importing the interpreter.
package hostfault

import "errors"

var (
	ErrAborted = errors.New("PHP execution aborted by host")
	ErrPanic   = errors.New("PHP host operation panicked")
)

// Panic retains only error values. In particular, never call String or
// Error on the panic value while unwinding a callback.
type Panic struct{ cause error }

func Recovered(value any) *Panic {
	err, _ := value.(error)
	return &Panic{cause: err}
}

func (e *Panic) Error() string { return ErrPanic.Error() }

// Inspect the private chain only if the caller asks for it. Never invoke
// host code while unwinding a panic, including on cancellation goroutines.
func (e *Panic) Unwrap() error {
	if e.cause != nil {
		if failure := Inspect(e.cause, nil); failure != nil {
			return ErrInvalid
		}
	}
	return e.cause
}
func (e *Panic) Is(target error) bool { return target == ErrAborted || target == ErrPanic }
