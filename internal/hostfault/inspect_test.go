package hostfault

import (
	"errors"
	"testing"
)

type cycle struct{}

func (*cycle) Error() string   { panic("formatted a host error") }
func (c *cycle) Unwrap() error { return c }

type tree []error

func (tree) Error() string     { panic("formatted a host tree") }
func (t tree) Unwrap() []error { return []error(t) }

type broken struct{ value any }

func (b *broken) Error() string { panic("formatted a host error") }
func (b *broken) Unwrap() error { panic(b.value) }

func TestInspect(t *testing.T) {
	cause := errors.New("private")
	bad := &broken{cause}
	self := tree{nil}
	self[0] = self
	for _, e := range []error{&cycle{}, self, make(tree, 1024)} {
		got := Checked(e)
		if !errors.Is(got, ErrInvalid) || !errors.Is(got, ErrAborted) {
			t.Fatal("unsafe tree returned")
		}
		if !errors.Is(Recovered(e), ErrInvalid) {
			t.Fatal("panic retained unsafe chain")
		}
	}
	if got := Checked(bad); !errors.Is(got, ErrPanic) || !errors.Is(got, cause) {
		t.Fatal(got)
	}
	loop := &broken{}
	loop.value = loop
	if !errors.Is(Checked(loop), ErrInvalid) {
		t.Fatal("panic cycle")
	}
	a, b := errors.New("a"), errors.New("b")
	root := errors.Join(a, b)
	var seen []error
	if Inspect(root, func(e error) { seen = append(seen, e) }) != nil || len(seen) != 3 || seen[0] != root || seen[1] != a || seen[2] != b || Checked(root) != root {
		t.Fatal(seen)
	}
}

type matchingError struct {
	calls int
	cause error
}

func (*matchingError) Error() string { panic("private text") }
func (m *matchingError) Unwrap() error {
	m.calls++
	if m.calls > 1 {
		panic("repeated Unwrap")
	}
	return m.cause
}
func (*matchingError) Is(error) bool { panic("Is") }
func (*matchingError) As(p any) bool {
	if out, ok := p.(**broken); ok {
		*out = &broken{}
	}
	panic("As")
}

type alias struct{ marker error }

func (*alias) Error() string          { return "alias" }
func (a *alias) Is(target error) bool { return target == a.marker }
func (a *alias) As(p any) bool {
	if out, ok := p.(**cycle); ok {
		*out = &cycle{}
		return true
	}
	return false
}

func TestCheckedMatches(t *testing.T) {
	marker := errors.New("alias marker")
	for _, panicValue := range []bool{false, true} {
		leaf := errors.New("leaf")
		m := &matchingError{cause: leaf}
		a := &alias{marker}
		root := errors.Join(m, a)
		var err error
		if panicValue {
			err = Recovered(root)
		} else {
			err = Checked(root)
		}
		for range 2 {
			var matched *alias
			var miss *broken
			var proxy *cycle
			if errors.Is(err, ErrInvalid) || !errors.Is(err, m) || !errors.Is(err, root) || !errors.Is(err, leaf) || !errors.Is(err, marker) ||
				!errors.As(err, &matched) || matched != a || errors.As(err, &miss) || miss != nil || !errors.As(err, &proxy) || proxy == nil {
				t.Fatal("incorrect error lookup")
			}
		}
		outer := Checked(errors.Join(ErrAborted, err))
		if !errors.Is(outer, leaf) || !errors.Is(outer, marker) {
			t.Fatal("reusing a checked error changed its causes")
		}
		if m.calls != 1 {
			t.Fatalf("Unwrap called %d times", m.calls)
		}
	}
}
