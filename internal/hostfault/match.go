package hostfault

import (
	"errors"
	"reflect"
)

type isMatcher interface{ Is(error) bool }
type asMatcher interface{ As(any) bool }

// Keep the identity of ordinary leaves and joins made entirely of them.
// In particular, don't call a custom Unwrap twice to rediscover its tree.
var joinType = reflect.TypeOf(errors.Join(ErrAborted))

// Protect classifies and records one bounded traversal. A caller can ask
// about a different Is/As target long after the VM has released ownership.
// Never let errors.Is or errors.As descend directly into custom matchers.
func Protect(err error, visit func(error)) (safe, failure error) {
	return protect(err, visit, false)
}

func protect(err error, visit func(error), resolvingPanic bool) (safe, failure error) {
	if err == nil {
		return nil, nil
	}
	var nodes []error
	guard := false
	failure = inspect(err, func(item error) {
		if visit != nil {
			visit(item)
		}
		nodes = append(nodes, item)
		switch item.(type) {
		case isMatcher, asMatcher, interface{ Unwrap() error }:
			guard = true
		case interface{ Unwrap() []error }:
			guard = guard || reflect.TypeOf(item) != joinType
		}
	}, resolvingPanic)
	if failure != nil {
		return nil, failure
	}
	if !guard {
		return err, nil
	}
	return &snapshot{nodes}, nil
}

// A snapshot has no Unwrap method. Keep depth-first matching order,
// including the original root, but isolate each call into host code.
type snapshot struct{ nodes []error }

func (s *snapshot) Error() (message string) {
	defer func() {
		if recover() != nil {
			message = "PHP host error"
		}
	}()
	return s.nodes[0].Error()
}

func (s *snapshot) Is(target error) bool {
	comparable := reflect.ValueOf(target).Comparable()
	for _, e := range s.nodes {
		if comparable && e == target {
			return true
		}
		if m, ok := e.(isMatcher); ok && matchIs(m, target) {
			return true
		}
	}
	return false
}

func matchIs(m isMatcher, target error) bool {
	defer func() { recover() }()
	return m.Is(target)
}

func (s *snapshot) As(target any) bool {
	dst := reflect.ValueOf(target).Elem()
	for _, e := range s.nodes {
		if reflect.TypeOf(e).AssignableTo(dst.Type()) {
			dst.Set(reflect.ValueOf(e))
			return true
		}
		if m, ok := e.(asMatcher); ok && matchAs(m, dst) {
			return true
		}
	}
	return false
}

func matchAs(m asMatcher, dst reflect.Value) bool {
	defer func() { recover() }()
	// A matcher may write to its argument before failing.
	out := reflect.New(dst.Type())
	if !m.As(out.Interface()) {
		return false
	}
	dst.Set(out.Elem())
	return true
}
