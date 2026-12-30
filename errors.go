package php

import (
	"context"
	"errors"
	"fmt"
)

var (
	// ErrBuiltinConflict indicates a host binding that would mask a PHP builtin.
	ErrBuiltinConflict = errors.New("function conflicts with a PHP builtin")
	ErrBusy            = errors.New("PHP VM is in use")
	ErrLimit           = errors.New("PHP resource limit exceeded")
	ErrAborted         = errors.New("PHP execution aborted by host")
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

// Never interpolate host errors into messages visible to PHP. The host
// can inspect the complete cause through errors.Is and errors.As.
func hostFailure(kind, message string, cause error) *Error {
	e := &Error{Kind: kind, Message: message, Cause: cause}
	var nested *Error
	switch {
	case errors.Is(cause, ErrAborted):
		e.forced = true
	case errors.Is(cause, ErrLimit):
		e.Kind, e.Message = "LimitError", "host resource limit exceeded"
	case errors.Is(cause, context.Canceled), errors.Is(cause, context.DeadlineExceeded):
		e.Kind, e.Message = "Cancelled", "host operation cancelled"
	case errors.As(cause, &nested) && nested != nil && nested.fatal():
		e.Kind, e.forced = nested.Kind, true
	}
	return e
}

func hostPanic(kind, message string, cause any) *Error {
	err, _ := cause.(error)
	return &Error{Kind: kind, Message: message, Cause: Abort(err), forced: true}
}
