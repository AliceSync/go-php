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
