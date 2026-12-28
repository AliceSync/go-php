package php

import (
	"errors"
	"fmt"
)

var (
	ErrBusy  = errors.New("PHP VM is in use")
	ErrLimit = errors.New("PHP resource limit exceeded")
)

// Error identifies a compile error or the original location of a runtime
// error. Cause is set for host errors, cancellation, and resource limits.
type Error struct {
	Kind    string
	Message string
	File    string
	Line    int
	Column  int
	Cause   error
	thrown  Value
}

func (e *Error) Error() string {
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
func (e *Error) Unwrap() error { return e.Cause }

func fail(kind, format string, args ...any) {
	panic(&Error{Kind: kind, Message: fmt.Sprintf(format, args...)})
}
func limit(msg string) { panic(&Error{Kind: "LimitError", Message: msg, Cause: ErrLimit}) }
func syntax(line, col int, format string, args ...any) {
	panic(&Error{Kind: "ParseError", Message: fmt.Sprintf(format, args...), Line: line, Column: col})
}
func caught(x any) *Error {
	if e, ok := x.(*Error); ok {
		return e
	}
	return &Error{Kind: "InternalError", Message: fmt.Sprintf("unexpected interpreter failure: %v", x)}
}
func (e *Error) fatal() bool {
	// A user-defined Throwable may share a name with an engine failure.
	// Only faults originating outside PHP bypass catch handlers.
	if e.thrown.kind == KindObject {
		return false
	}
	switch e.Kind {
	case "LimitError", "Cancelled", "InternalError", "HostError", "OutputError":
		return true
	}
	return false
}
