package php

import "context"

// A fixed signature with no *Call parameter exposes neither the argument
// slice nor a token for reentry. Build its adapter once at registration.
// A nil binding or a mismatched argument still uses the reflection adapter.
type checkedBinding struct {
	arity  int
	kind   Kind // KindNull means an arbitrary Value.
	invoke func(*run, Value) (Value, error)
}

func (b *checkedBinding) accepts(a []Value) bool {
	return len(a) == b.arity && (b.kind == KindNull || a[0].kind == b.kind)
}

func (b *checkedBinding) call(r *run, a []Value) (Value, error) {
	defer callbackPanic()
	var v Value
	if len(a) > 0 {
		v = a[0]
	}
	return b.invoke(r, v)
}

func intResult(n int64, err error) (Value, error) { return Int(n), err }

func checkedAdapter(fn any) *checkedBinding {
	switch f := fn.(type) {
	case func() error:
		return &checkedBinding{0, KindNull, func(*run, Value) (Value, error) { return Null(), f() }}
	case func(context.Context) error:
		return &checkedBinding{0, KindNull, func(r *run, _ Value) (Value, error) { return Null(), f(r.context()) }}
	case func(context.Context) int64:
		return &checkedBinding{0, KindNull, func(r *run, _ Value) (Value, error) { return Int(f(r.context())), nil }}
	case func(context.Context) (int64, error):
		return &checkedBinding{0, KindNull, func(r *run, _ Value) (Value, error) { return intResult(f(r.context())) }}
	case func(context.Context) (Value, error):
		return &checkedBinding{0, KindNull, func(r *run, _ Value) (Value, error) { return f(r.context()) }}
	case func(int64) error:
		return &checkedBinding{1, KindInt, func(_ *run, v Value) (Value, error) { return Null(), f(v.n) }}
	case func(int64) (int64, error):
		return &checkedBinding{1, KindInt, func(_ *run, v Value) (Value, error) { return intResult(f(v.n)) }}
	case func(string) (int64, error):
		return &checkedBinding{1, KindString, func(_ *run, v Value) (Value, error) { return intResult(f(v.str())) }}
	case func(string) (Value, error):
		return &checkedBinding{1, KindString, func(_ *run, v Value) (Value, error) { return f(v.str()) }}
	case func(Value) (Value, error):
		return &checkedBinding{1, KindNull, func(_ *run, v Value) (Value, error) { return f(v) }}
	case func(context.Context, int64) int64:
		return &checkedBinding{1, KindInt, func(r *run, v Value) (Value, error) { return Int(f(r.context(), v.n)), nil }}
	case func(context.Context, int64) (int64, error):
		return &checkedBinding{1, KindInt, func(r *run, v Value) (Value, error) { return intResult(f(r.context(), v.n)) }}
	case func(context.Context, string) int64:
		return &checkedBinding{1, KindString, func(r *run, v Value) (Value, error) { return Int(f(r.context(), v.str())), nil }}
	case func(context.Context, string) (int64, error):
		return &checkedBinding{1, KindString, func(r *run, v Value) (Value, error) { return intResult(f(r.context(), v.str())) }}
	case func(context.Context, string) (Value, error):
		return &checkedBinding{1, KindString, func(r *run, v Value) (Value, error) { return f(r.context(), v.str()) }}
	case func(context.Context, Value) (Value, error):
		return &checkedBinding{1, KindNull, func(r *run, v Value) (Value, error) { return f(r.context(), v) }}
	}
	return nil
}
