package php

import (
	"errors"
	"fmt"
	"testing"
)

func linkedImage(t *testing.T, source string) *Program {
	t.Helper()
	p, err := Compile(source)
	if err != nil {
		t.Fatal(err)
	}
	data, err := p.MarshalBinary()
	if err != nil {
		t.Fatal(err)
	}
	p, err = LoadProgram(data)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestInitialClassGroup(t *testing.T) {
	const first = `final class Origin {public static int $seen=0;}`
	for _, tc := range []struct{ name, src string }{
		{"one", first},
		{"many", first + `interface Tag {} class Record implements Tag {}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := linkedImage(t, tc.src+`return ++Origin::$seen;`)
			next := linkedImage(t, `class Extra{} class Line extends Extra{} return ++Origin::$seen;`)
			for _, fast := range []bool{true, false} {
				vm := New(WithOptimizations(fast))
				v, e := vm.Run(nil, p)
				if e != nil || v != Int(1) || vm.classNamed("origin") == nil || (vm.initialClasses != nil) != fast {
					t.Fatal(fast, v, e)
				}
				origin := vm.classNamed("origin")
				for _, s := range []string{`class ORIGIN{}`, `class Partial{} class oRiGin{}`} {
					if _, e = vm.Eval(nil, s); !errors.Is(e, ErrorKind("Error")) || vm.classNamed("partial") != nil || vm.classNamed("origin") != origin {
						t.Fatal("conflict", s, e)
					}
				}
				v, e = vm.Run(nil, next)
				if e != nil || v != Int(2) || vm.initialClasses != nil || vm.classes["origin"] != origin || vm.classes["line"].parent != vm.classes["extra"] {
					t.Fatal("second group", v, e)
				}
				if e = vm.ResetForReuse(); e != nil || vm.classNamed("origin") != nil || vm.classNamed("extra") != nil {
					t.Fatal("reset", e)
				}
				v, e = vm.Run(nil, p)
				if e != nil || v != Int(1) {
					t.Fatal("reuse", v, e)
				}
				if e = vm.Reset(); e != nil {
					t.Fatal(e)
				}
				if _, e = vm.Run(nil, p); e != nil {
					t.Fatal(e)
				}
				// A failing non-prelinked batch must remove only its own declarations.
				_, e = vm.Eval(nil, `class Partial{} class Invalid extends Origin{}`)
				if !errors.Is(e, ErrorKind("Error")) || vm.classNamed("partial") != nil || vm.classNamed("invalid") != nil || vm.classNamed("origin") == nil {
					t.Fatal("rollback", e)
				}
				v, e = vm.Eval(nil, `if (true) { class Partial {} } return ++Origin::$seen;`)
				if e != nil || v != Int(2) || vm.classNamed("partial") == nil {
					t.Fatal("dynamic", e)
				}
			}
		})
	}
}

func TestInitialClassGroupIsolation(t *testing.T) {
	p := linkedImage(t, `class Base {public static int $n=0;} enum Flag:int {case On=1;}return ++Base::$n+Flag::On->value;`)
	if p.classesPlan == nil || len(p.classesPlan.types) != 2 {
		t.Fatal("missing immutable class group")
	}
	const workers = 12
	results := make(chan error, workers)
	for id := range workers {
		child := linkedImage(t, fmt.Sprintf(`class Child extends Base {const ID=%d;}return Child::ID+ ++Child::$n;`, id))
		go func() {
			vm := New()
			run := func() error {
				for i := range 96 {
					if v, e := vm.Run(nil, p); e != nil || v != Int(2) || vm.classNamed("child") != nil {
						return fmt.Errorf("base %d/%d: %v %v", id, i, v, e)
					}
					if i%3 != 0 {
						if v, e := vm.Run(nil, child); e != nil || v != Int(int64(id+2)) {
							return fmt.Errorf("child %d/%d: %v %v", id, i, v, e)
						}
					}
					reset := vm.Reset
					if i%2 == 0 {
						reset = vm.ResetForReuse
					}
					if e := reset(); e != nil || vm.initialClasses != nil || vm.classNamed("base") != nil || vm.classNamed("flag") != nil || vm.classNamed("child") != nil {
						return fmt.Errorf("reset %d/%d: %v", id, i, e)
					}
				}
				return nil
			}
			results <- run()
		}()
	}
	for range workers {
		if err := <-results; err != nil {
			t.Error(err)
		}
	}
	if len(p.classesPlan.types) != 2 || p.classesPlan.types["base"] == nil || p.classesPlan.types["flag"] == nil {
		t.Fatal("shared table changed")
	}
}
