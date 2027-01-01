package php

import (
	"context"
	"errors"
	"fmt"
	"io/fs"

	"github.com/AliceSync/go-php/internal/hostfault"
)

var (
	// ErrBuiltinConflict indicates a host binding that would mask a PHP builtin.
	ErrBuiltinConflict = errors.New("function conflicts with a PHP builtin")
	ErrBusy            = errors.New("PHP VM is in use")
	ErrLimit           = errors.New("PHP resource limit exceeded")
	ErrAborted         = hostfault.ErrAborted
	// ErrHostPanic distinguishes a recovered host panic from an explicit Abort.
	// A non-error panic value is never formatted or exported.
	ErrHostPanic = hostfault.ErrPanic
	// ErrInvalidHostError rejects cyclic or oversized Unwrap trees.
	// Like ErrHostPanic it also matches ErrAborted.
	ErrInvalidHostError = hostfault.ErrInvalid
)

// Abort turns a host error into a hard stop. PHP catch and finally
// blocks cannot intercept it. Abort(nil) also stops execution.
// The returned error matches both ErrAborted and cause via errors.Is.
func Abort(cause error) error {
	if cause == nil {
		return ErrAborted
	}
	return &abortError{cause}
}

// Throw describes a public PHP exception for callbacks, InjectError,
// NewThrowable or ThrowInto.
// Use a canonical built-in throwable name. A bad name or a message above
// 4096 bytes produces a generic HostError. Cause is private to Go and
// remains available to errors.Is / errors.As. A hard stop takes priority.
func Throw(kind, message string, code int64, cause error) error {
	return &callbackException{kind, message, code, cause}
}

type callbackException struct {
	kind, message string
	code          int64
	cause         error
}

func (e *callbackException) Error() string { return "PHP callback exception" }
func (e *callbackException) Unwrap() error { return e.cause }

type abortError struct{ cause error }

func (a *abortError) Error() string        { return ErrAborted.Error() }
func (a *abortError) Is(target error) bool { return target == ErrAborted }
func (a *abortError) Unwrap() error        { return a.cause }

// ErrorKind is an exact, case-sensitive errors.Is target, for example
// errors.Is(err, php.ErrorKind("TypeError")). It does not match subclasses.
type ErrorKind string

func (k ErrorKind) Error() string { return string(k) }

// TraceFrame describes a PHP call site. No argument values, receiver
// handles or Go frames are exposed. Type is "->", "::" or empty.
type TraceFrame struct {
	File                  string
	Line                  int
	Function, Class, Type string
}

// Error identifies a compile error or the original location of an
// exception. Cause is a Go error, Previous is a PHP exception. The Go
// snapshot includes up to 32 PHP call sites and 64 previous exceptions.
type Error struct {
	Kind     string
	Message  string
	File     string
	Line     int
	Column   int
	Code     int64
	Cause    error `json:"-"` // private host data
	Previous *Error
	Trace    []TraceFrame
	thrown   Value
	fromPHP  bool
	forced   bool
}

func (e *Error) Error() string {
	if e == nil {
		return "<nil>"
	}
	loc := e.File
	if e.Line > 0 {
		loc += fmt.Sprintf(":%d", e.Line)
	}
	if e.Column > 0 {
		loc += fmt.Sprintf(":%d", e.Column)
	}
	if loc != "" {
		loc += ": "
	}
	return loc + e.Kind + ": " + e.Message
}
func (e *Error) Unwrap() error {
	if e == nil {
		return nil
	}
	if e.Cause != nil {
		if e.Previous != nil {
			return errors.Join(e.Cause, e.Previous)
		}
		return e.Cause
	}
	if e.Previous != nil {
		return e.Previous
	}
	return nil
}
func (e *Error) Is(target error) bool {
	kind, ok := target.(ErrorKind)
	return ok && e != nil && e.Kind == string(kind)
}

// Catchable reports whether a PHP handler could intercept this error
// if raised during execution. Compilation outside the VM has no handler.
func (e *Error) Catchable() bool { return e != nil && !e.fatal() }

func fail(kind, format string, args ...any) {
	panic(&Error{Kind: kind, Message: fmt.Sprintf(format, args...)})
}
func limit(msg string) { panic(&Error{Kind: "LimitError", Message: msg, Cause: ErrLimit}) }
func syntax(line, col int, format string, args ...any) {
	panic(&Error{Kind: "ParseError", Message: fmt.Sprintf(format, args...), Line: line, Column: col})
}
func caught(x any) *Error {
	if e, ok := x.(*Error); ok && e != nil {
		return e
	}
	return &Error{Kind: "InternalError", Message: "unexpected interpreter failure"}
}
func (e *Error) fatal() bool {
	// A user-defined Throwable may share a name with an engine failure.
	if e.fromPHP {
		return false
	}
	switch e.Kind {
	case "LimitError", "Cancelled", "InternalError":
		return true
	}
	return e.forced
}

// Visit each cause once, including every branch of errors.Join. Never
// interpolate host errors into messages visible to PHP. Looking up a
// public callback or a missing path must not mask a later hard stop.
type hostDetails struct {
	snapshot *Error
	public   *callbackException
	missing  bool
}

type hostLookup uint8

const (
	hostOnly hostLookup = iota
	hostCallback
	hostOpen
)

func hostFailure(kind, message string, cause error) *Error {
	e, _ := inspectFailure(kind, message, cause, hostOnly)
	return e
}

func inspectFailure(kind, message string, cause error, lookup hostLookup) (*Error, hostDetails) {
	e := &Error{Kind: kind, Message: message}
	var details hostDetails
	var stop *Error
	var aborted, limited, canceled bool
	safe, bad := hostfault.Protect(cause, func(item error) {
		custom, _ := item.(interface{ Is(error) bool })
		is := func(target error) bool { return item == target || custom != nil && custom.Is(target) }
		aborted = aborted || is(ErrAborted)
		limited = limited || is(ErrLimit)
		canceled = canceled || is(context.Canceled) || is(context.DeadlineExceeded)
		if lookup == hostOpen {
			details.missing = details.missing || is(fs.ErrNotExist)
		}

		as, _ := item.(interface{ As(any) bool })
		nested, ok := item.(*Error)
		if !ok && as != nil && !as.As(&nested) {
			nested = nil
		}
		if nested != nil {
			if details.snapshot == nil {
				details.snapshot = nested
			}
			if stop == nil && nested.fatal() {
				stop = nested
			}
		}
		if lookup == hostCallback && details.public == nil {
			if public, ok := item.(*callbackException); ok {
				details.public = public
			} else if as != nil && !as.As(&details.public) {
				details.public = nil
			}
		}
	})
	e.Cause = safe
	switch {
	case bad != nil:
		e.Cause, e.forced = bad, true
	case aborted:
		e.forced = true
	case limited:
		e.Kind, e.Message = "LimitError", "host resource limit exceeded"
	case canceled:
		e.Kind, e.Message = "Cancelled", "host operation cancelled"
	case stop != nil:
		e.Kind, e.forced = stop.Kind, true
	}
	return e, details
}

func hostPanic(kind, message string, cause any) *Error {
	return &Error{Kind: kind, Message: message, Cause: hostfault.Recovered(cause), forced: true}
}
