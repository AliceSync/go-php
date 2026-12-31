package hostfault

// Inspect walks an error tree in the same order as errors.Is. Unwrap may
// return a cycle (including a single-child loop) or a very large tree.
// Bound both the recursion and the work, even for non-comparable errors.
// Visit and Unwrap are host boundaries. Do not format any values here.
func Inspect(err error, visit func(error)) (failure error) {
	if err == nil {
		return nil
	}
	defer func() {
		if x := recover(); x != nil {
			failure = Recovered(x)
		}
	}()
	left := 1024
	if !walk(err, visit, 256, &left) {
		return ErrInvalid
	}
	return nil
}

func walk(err error, visit func(error), depth int, left *int) bool {
	if depth == 0 || *left == 0 {
		return false
	}
	*left--
	if err == nil {
		return true
	}
	if visit != nil {
		visit(err)
	}
	switch e := err.(type) {
	case *Panic:
		// Avoid recursing through the external Unwrap guard.
		if e.cause != nil {
			return walk(e.cause, visit, depth-1, left)
		}
	case interface{ Unwrap() error }:
		if cause := e.Unwrap(); cause != nil {
			return walk(cause, visit, depth-1, left)
		}
	case interface{ Unwrap() []error }:
		for _, cause := range e.Unwrap() {
			if !walk(cause, visit, depth-1, left) {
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

// Checked returns err intact unless traversing it is unsafe.
func Checked(err error) error {
	if err != nil {
		if failure := Inspect(err, nil); failure != nil {
			return failure
		}
	}
	return err
}
