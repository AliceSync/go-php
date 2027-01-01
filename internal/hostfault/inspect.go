package hostfault

// Inspect walks an error tree in the same order as errors.Is. Unwrap may
// return a cycle (including a single-child loop) or a very large tree.
// Bound both the recursion and the work, even for non-comparable errors.
// Visit and Unwrap are host boundaries. Do not format any values here.
func Inspect(err error, visit func(error)) error {
	return inspect(err, visit, false)
}

func inspect(err error, visit func(error), resolvingPanic bool) (failure error) {
	if err == nil {
		return nil
	}
	defer func() {
		if x := recover(); x != nil {
			failure = Recovered(x)
		}
	}()
	w := walker{visit: visit, left: 1024, resolvingPanic: resolvingPanic}
	if !w.walk(err, 256) {
		return ErrInvalid
	}
	return nil
}

type walker struct {
	visit          func(error)
	left           int
	resolvingPanic bool
}

func (w *walker) walk(err error, depth int) bool {
	if depth == 0 || w.left == 0 {
		return false
	}
	w.left--
	if err == nil {
		return true
	}
	// Reentry through a previous VM error must neither replay host Unwrap
	// nor build nested matching proxies. Count the original nodes as well.
	if s, ok := err.(*snapshot); ok {
		if len(s.nodes) > w.left+1 {
			return false
		}
		w.left -= len(s.nodes) - 1
		if w.visit != nil {
			for _, item := range s.nodes {
				w.visit(item)
			}
		}
		return true
	}
	if w.visit != nil {
		w.visit(err)
	}
	// Ordinary traversals reuse the panic's cached snapshot. While building
	// that snapshot, follow raw links under the same depth and node limits
	// so a cyclic cause cannot reenter sync.Once.
	if p, ok := err.(*Panic); ok && w.resolvingPanic {
		return p.cause == nil || w.walk(p.cause, depth-1)
	}
	switch e := err.(type) {
	case interface{ Unwrap() error }:
		if cause := e.Unwrap(); cause != nil {
			return w.walk(cause, depth-1)
		}
	case interface{ Unwrap() []error }:
		for _, cause := range e.Unwrap() {
			if !w.walk(cause, depth-1) {
				return false
			}
		}
	}
	return true
}

type invalid struct{}

func (*invalid) Error() string        { return "invalid or oversized PHP host error chain" }
func (*invalid) Is(target error) bool { return target == ErrAborted }

// ErrInvalid replaces an error tree that should not escape to errors.Is.
var ErrInvalid error = new(invalid)

// Checked prepares a host error for return to the caller.
func Checked(err error) error {
	switch err.(type) {
	case nil, *Panic, *snapshot, *invalid:
		return err
	}
	safe, failure := Protect(err, nil)
	if failure != nil {
		return failure
	}
	return safe
}
