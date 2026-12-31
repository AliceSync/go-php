package php

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
)

// NativeFunc is the low-overhead host interface. Args are PHP values. The
// Call is valid only for the duration of this invocation, on this goroutine.
type NativeFunc func(call *Call, args []Value) (Value, error)

// Call enables synchronous, budget-sharing PHP operations from a registered
// Go function or SessionFunc. It cannot be copied, retained or used concurrently.
type Call struct{ r *run }

// A saved (or copied) Call cannot regain access on the next invocation.
func (c *Call) valid() bool { return c != nil && c.r != nil && c.r.active == c }

// ErrCallExpired also rejects copied Calls and suspended outer callbacks.
var ErrCallExpired = errors.New("PHP native call expired")

func (c *Call) Context() context.Context {
	if !c.valid() {
		return nil
	}
	return c.r.context()
}
func (c *Call) Get(name string) (Value, bool) {
	if !c.valid() {
		return Null(), false
	}
	return c.r.vm.get(name)
}
func (c *Call) Set(name string, x any) error {
	if !c.valid() {
		return ErrCallExpired
	}
	name = strings.TrimPrefix(name, "$")
	if !validName(name) || name == "this" {
		return fmt.Errorf("invalid PHP variable name %q", name)
	}
	v, err := c.FromGo(x)
	if err != nil {
		return err
	}
	c.r.vm.writeGlobal(name, v)
	return nil
}
func (c *Call) capture(fn func(*run) Value) (v Value, err error) {
	if !c.valid() {
		return Null(), ErrCallExpired
	}
	// Suspend access even inside host code reached indirectly through a
	// writer, virtual filesystem or context. Only the active callback may reenter.
	r := c.r
	r.active = nil
	busy := r.argvBusy
	defer func() {
		if !busy && r.argvBusy {
			clear(r.argv[:])
			r.argvBusy = false
		}
		r.active = c
		if x := recover(); x != nil {
			err = c.snapshot(caught(x))
			v = Null()
		}
	}()
	r.poll()
	r.deliverError()
	v = fn(r).share()
	r.poll()
	return v, nil
}

func (c *Call) snapshot(e *Error) *Error {
	// Only snapshots cross the host boundary. A wrapper returning
	// this exact error can restore identity until this callback ends.
	snapshot := e.snapshot()
	if !e.fatal() {
		// Nested calls can fail many times in a single callback.
		// Include the retained error snapshots in its budget.
		cost := int64(snapshot.snapshotCost())
		if cost > c.r.memory {
			e = c.r.budgetError(LimitMemory, c.r.memory, cost)
			snapshot = e.snapshot()
		} else {
			c.r.memory -= cost
			table(&c.r.nativeArgs.failures)[snapshot] = e
		}
	}
	if e.fatal() {
		c.r.aborted = e
	}
	return snapshot
}

func (c *Call) Invoke(callable Value, args ...Value) (Value, error) {
	return c.capture(func(r *run) Value { r.validate(callable); return r.callValue(callable, r.hostArgs(args), nil) })
}
func (c *Call) Call(name string, args ...Value) (Value, error) {
	return c.capture(func(r *run) Value {
		return mustResult(r.indirectName(name, r.hostArgs(args), nil))
	})
}
func (c *Call) CallMethod(obj Value, name string, args ...Value) (Value, error) {
	return c.capture(func(r *run) Value { r.validate(obj); return r.callMethod(obj, name, r.hostArgs(args), nil) })
}

// SetArg writes back through a writable PHP call argument. Index is zero based.
func (c *Call) SetArg(index int, v Value) error {
	if !c.valid() {
		return ErrCallExpired
	}
	if index < 0 || index >= c.r.nativeArgs.count {
		return fmt.Errorf("invalid argument index")
	}
	_, err := c.capture(func(r *run) Value {
		r.validate(v)
		a := arguments{caller: c.r.nativeArgs.caller, meta: c.r.nativeArgs.meta}
		l := a.ref(index)
		c.r.nativeArgs.caller.write(l, v.share())
		return Null()
	})
	return err
}

// Writeback metadata and nested error identities live only for the
// callback. Argument values have already been copied for the host.
type callbackRefs struct {
	raised   error
	failures map[*Error]*Error
	caller   *frame
	meta     []callArg
	count    int
}

type nativeBinding struct {
	fn       NativeFunc
	direct   func([]Value) (Value, bool)
	checked  *checkedBinding
	intUnary func(int64) int64
	intPair  func(int64, int64) int64
}

func (vm *VM) Register(name string, fn NativeFunc) error { return vm.register(name, fn, nil) }
func (vm *VM) register(name string, fn NativeFunc, typed any) error {
	if !vm.acquire() {
		return ErrBusy
	}
	defer vm.release()
	n := lower(name)
	if !qualifiedName(n) || fn == nil {
		return fmt.Errorf("invalid function binding %q", name)
	}
	if builtins[n] != nil {
		return fmt.Errorf("%w: %s", ErrBuiltinConflict, name)
	}
	if vm.hasFunction(n) {
		return fmt.Errorf("duplicate function %s", name)
	}
	i64, _ := typed.(func(int64) int64)
	if word, ok := typed.(func(int) int); ok && ^uint(0)>>32 != 0 {
		i64 = func(x int64) int64 { return int64(word(int(x))) }
	}
	pair, _ := typed.(func(int64, int64) int64)
	if word, ok := typed.(func(int, int) int); ok && ^uint(0)>>32 != 0 {
		pair = func(x, y int64) int64 { return int64(word(int(x), int(y))) }
	}
	binding := &nativeBinding{fn: fn, direct: directBinding(typed), intUnary: i64, intPair: pair}
	if !vm.noFast && binding.direct == nil {
		binding.checked = checkedAdapter(typed)
	}
	table(&vm.native)[n] = binding
	return nil
}

// Keep this boundary around the user function only. A context or VM
// budget panic outside it must retain its own error category.
func callbackPanic() {
	if cause := recover(); cause != nil {
		panic(hostPanic("HostError", "Go callback panic", cause))
	}
}
func protectedIntCall(fn func(int64) int64, x int64) int64 {
	defer callbackPanic()
	return fn(x)
}
func protectedPair(fn func(int64, int64) int64, x, y int64) int64 {
	defer callbackPanic()
	return fn(x, y)
}
func (r *run) beginNative() *Call {
	if r.depth >= r.vm.limits.MaxDepth {
		r.depthLimit("native call depth exceeded")
	}
	r.poll()
	r.step(1)
	r.enter()
	// Suspend the outer callback even if a specialized binding does not
	// receive a Call of its own. Reentry must use the active invocation.
	prev := r.active
	r.active = nil
	return prev
}
func (r *run) endNative(prev *Call) { r.depth--; r.active = prev }

// The result is by construction a PHP int. It cannot carry a foreign VM
// handle or alias a register. Use the same entry, exit and poll boundaries.
func (r *run) nativeInt(fn func(int64) int64, x int64) Value {
	prev := r.beginNative()
	defer r.endNative(prev)
	result := protectedIntCall(fn, x)
	r.poll()
	r.deliverError()
	return Int(result)
}
func (r *run) native(binding *nativeBinding, a arguments) Value {
	if binding.intUnary != nil && !r.vm.noFast && len(a.values) == 1 && a.values[0].kind == KindInt {
		return r.nativeInt(binding.intUnary, a.values[0].n)
	}
	prev := r.beginNative()
	defer r.endNative(prev)
	v, err := r.invokeHost(binding, a)
	r.poll()
	if err != nil {
		panic(err)
	}
	r.validate(v)
	r.deliverError()
	return v.share()
}

func (r *run) invokeHost(binding *nativeBinding, a arguments) (Value, *Error) {
	if binding.direct != nil {
		if v, ok := invokeDirect(binding.direct, a.values); ok {
			return v, nil
		}
	}
	if b := binding.checked; b != nil && b.accepts(a.values) {
		v, err := b.call(r, a.values)
		if err == nil {
			return v, nil
		}
		// This host function never owned a Call. A suspended caller's
		// nested exception identities do not belong to this invocation.
		failure, charge := translateCallback(err, nil)
		if charge != 0 {
			r.alloc(charge)
		}
		return Null(), failure
	}
	// Keep the exposed arguments independent from the VM register file.
	// Co-allocate common small argument lists with their unique Call token.
	var c *Call
	var values []Value
	switch len(a.values) {
	case 0:
		c = &Call{}
	case 1:
		x := new(struct {
			Call
			v [1]Value
		})
		x.v[0] = a.values[0]
		c = &x.Call
		values = x.v[:]
	case 2:
		x := new(struct {
			Call
			v [2]Value
		})
		x.v[0], x.v[1] = a.values[0], a.values[1]
		c = &x.Call
		values = x.v[:]
	default:
		c = &Call{}
		values = make([]Value, len(a.values))
		copy(values, a.values)
	}
	prevArgs := r.nativeArgs
	c.r = r
	r.active, r.nativeArgs = c, callbackRefs{caller: a.caller, meta: a.meta, count: len(values)}
	defer func() { c.r = nil; r.active = nil; r.nativeArgs = prevArgs }()
	var v Value
	var err error
	if r.argvBusy {
		v, err = r.reentrantCallback(binding.fn, c, values)
	} else {
		v, err = invokeCallback(binding.fn, c, values)
	}
	// The callback is over. A custom error's Is/As/Unwrap methods must
	// not regain control of the VM during error translation.
	r.active = nil
	// A hard stop cannot be suppressed by a second result. If both
	// errors are ordinary, prefer an explicit callback return.
	pending := r.nativeArgs.raised
	if err == nil {
		err, pending = pending, nil
	}
	if err == nil {
		return v, nil
	}
	failure, charge := r.translateHost(err)
	if pending != nil && !failure.fatal() {
		if stop, _ := r.translateHost(pending); stop.fatal() {
			return Null(), stop
		}
	}
	if charge > 0 {
		r.alloc(charge)
	}
	return Null(), failure
}

// An autoloader or error handler can call Go before an outer method
// binds its arguments. Save that window on the Go stack, once per host
// callback, so its nested PHP calls can all reuse the same three slots.
func (r *run) reentrantCallback(fn NativeFunc, c *Call, values []Value) (Value, error) {
	saved := r.argv
	r.argvBusy = false
	defer func() { r.argv = saved; r.argvBusy = true }()
	return invokeCallback(fn, c, values)
}

// Restrict panic translation to the actual host operation. Interpreter
// faults while constructing the exception must retain their category.
func invokeCallback(fn NativeFunc, c *Call, values []Value) (Value, error) {
	defer callbackPanic()
	return fn(c, values)
}
func invokeDirect(fn func([]Value) (Value, bool), values []Value) (Value, bool) {
	defer callbackPanic()
	return fn(values)
}

func (r *run) hostException(err error) *Error {
	e, charge := r.translateHost(err)
	if charge != 0 {
		r.alloc(charge)
	}
	return e
}

func (r *run) translateHost(err error) (*Error, int) {
	return translateCallback(err, r.nativeArgs.failures)
}

func translateCallback(err error, failures map[*Error]*Error) (*Error, int) {
	failure, details := inspectFailure("HostError", "Go callback failed", err, hostCallback)
	if failure.fatal() {
		return failure, 0
	}
	// A PHP wrapper may have a nested public Go error. Prefer the
	// actual outer exception returned by the current callback.
	if original := failures[details.snapshot]; original != nil {
		return original, 0
	}
	if public := details.public; public != nil && len(public.kind) <= 64 && len(public.message) <= 4096 {
		if cl := builtinClasses[lower(public.kind)]; cl != nil && cl.throwable && cl.name == public.kind {
			failure.Kind, failure.Message, failure.Code = cl.name, public.message, public.code
			return failure, len(public.message)
		}
	}
	return failure, 0
}

// Specialize common typed bindings once at registration. A mismatch goes
// through hostConvert so overflow checks and error behavior stay identical.
// No untrusted function ever sees the slice backed by VM temporaries.
func directBinding(fn any) func([]Value) (Value, bool) {
	switch f := fn.(type) {
	case func(int64) int64:
		return func(a []Value) (Value, bool) {
			if len(a) == 1 && a[0].kind == KindInt {
				return Int(f(a[0].n)), true
			}
			return Null(), false
		}
	case func(int64, int64) int64:
		return func(a []Value) (Value, bool) {
			if len(a) == 2 && a[0].kind == KindInt && a[1].kind == KindInt {
				return Int(f(a[0].n, a[1].n)), true
			}
			return Null(), false
		}
	case func(int) int:
		return func(a []Value) (Value, bool) {
			if len(a) == 1 && a[0].kind == KindInt && int64(int(a[0].n)) == a[0].n {
				return Int(int64(f(int(a[0].n)))), true
			}
			return Null(), false
		}
	case func(int, int) int:
		return func(a []Value) (Value, bool) {
			if len(a) == 2 && a[0].kind == KindInt && a[1].kind == KindInt && int64(int(a[0].n)) == a[0].n && int64(int(a[1].n)) == a[1].n {
				return Int(int64(f(int(a[0].n), int(a[1].n)))), true
			}
			return Null(), false
		}
	case func(Value) Value:
		return func(a []Value) (Value, bool) {
			if len(a) == 1 {
				return f(a[0]), true
			}
			return Null(), false
		}
	case func(Value, Value) Value:
		return func(a []Value) (Value, bool) {
			if len(a) == 2 {
				return f(a[0], a[1]), true
			}
			return Null(), false
		}
	case func(string) int64:
		return func(a []Value) (Value, bool) {
			if len(a) == 1 && a[0].kind == KindString {
				return Int(f(a[0].str())), true
			}
			return Null(), false
		}
	case func(string) string:
		return func(a []Value) (Value, bool) {
			if len(a) == 1 && a[0].kind == KindString {
				return String(f(a[0].str())), true
			}
			return Null(), false
		}
	case func(string) bool:
		return func(a []Value) (Value, bool) {
			if len(a) == 1 && a[0].kind == KindString {
				return Bool(f(a[0].str())), true
			}
			return Null(), false
		}
	}
	return nil
}

var (
	callType      = reflect.TypeOf((*Call)(nil))
	ctxType       = reflect.TypeOf((*context.Context)(nil)).Elem()
	valueType     = reflect.TypeOf(Value{})
	errorType     = reflect.TypeOf((*error)(nil)).Elem()
	byteSliceType = reflect.TypeOf([]byte{})
	valuesType    = reflect.TypeOf([]Value{})
	pairsType     = reflect.TypeOf([]Pair{})
)

func bindable(t reflect.Type) bool {
	if t == valueType || t == byteSliceType || t == valuesType || t == pairsType {
		return true
	}
	switch t.Kind() {
	case reflect.Bool, reflect.String, reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Float32, reflect.Float64:
		return true
	}
	return false
}
func hostConvert(v Value, t reflect.Type) (reflect.Value, error) {
	switch t {
	case valueType:
		return reflect.ValueOf(v), nil
	case byteSliceType:
		if v.kind == KindString {
			return reflect.ValueOf([]byte(v.str())), nil
		}
	case valuesType:
		if v.kind == KindArray {
			items := make([]Value, v.Len())
			for i, p := range v.arr().items {
				if p.Key != Int(int64(i)) {
					return reflect.Value{}, fmt.Errorf("expected packed array")
				}
				items[i] = p.Value.read().share()
			}
			return reflect.ValueOf(items), nil
		}
	case pairsType:
		if v.kind == KindArray {
			return reflect.ValueOf(v.Pairs()), nil
		}
	}
	x := reflect.New(t).Elem()
	switch t.Kind() {
	case reflect.String:
		if v.kind == KindString {
			x.SetString(v.str())
			return x, nil
		}
	case reflect.Bool:
		if v.kind == KindBool {
			x.SetBool(v.Bool())
			return x, nil
		}
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		if v.kind == KindInt && !x.OverflowInt(v.n) {
			x.SetInt(v.n)
			return x, nil
		}
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		if v.kind == KindInt && v.n >= 0 && !x.OverflowUint(uint64(v.n)) {
			x.SetUint(uint64(v.n))
			return x, nil
		}
	case reflect.Float32, reflect.Float64:
		if (v.kind == KindInt || v.kind == KindFloat) && !x.OverflowFloat(v.Float()) {
			x.SetFloat(v.Float())
			return x, nil
		}
	}
	return reflect.Value{}, fmt.Errorf("cannot pass PHP %s to Go %v", v.kind, t)
}

// Bind adapts a typed Go function. It may take *Call or context.Context first,
// followed by scalars, Value, []byte, []Value or []Pair. It may return a value,
// an error, both, or neither. Parameters are checked without lossy integer casts.
func (vm *VM) Bind(name string, fn any) error {
	if n, ok := fn.(NativeFunc); ok {
		return vm.Register(name, n)
	}
	target := reflect.ValueOf(fn)
	if target.Kind() != reflect.Func || target.IsNil() {
		return fmt.Errorf("Bind requires a non-nil Go function")
	}
	t := target.Type()
	offset := 0
	if t.NumIn() > 0 && (t.In(0) == callType || t.In(0) == ctxType) {
		offset = 1
	}
	fixed := t.NumIn() - offset
	if t.IsVariadic() {
		fixed--
	}
	for i := offset; i < t.NumIn(); i++ {
		typ := t.In(i)
		if t.IsVariadic() && i == t.NumIn()-1 {
			typ = typ.Elem()
		}
		if !bindable(typ) {
			return fmt.Errorf("unsupported argument type %s", typ)
		}
	}
	hasErr := t.NumOut() > 0 && t.Out(t.NumOut()-1) == errorType
	n := t.NumOut() - asInt(hasErr)
	if n > 1 || n == 1 && t.Out(0) == errorType {
		return fmt.Errorf("expected Go result (value, error), value, error or void")
	}
	return vm.register(name, func(c *Call, args []Value) (Value, error) {
		if len(args) < fixed || !t.IsVariadic() && len(args) != fixed {
			return Null(), fmt.Errorf("%s: expected %d fixed arguments, got %d", name, fixed, len(args))
		}
		in := make([]reflect.Value, len(args)+offset)
		if offset != 0 {
			if t.In(0) == ctxType {
				in[0] = reflect.ValueOf(c.Context())
			} else {
				in[0] = reflect.ValueOf(c)
			}
		}
		for i, x := range args {
			var typ reflect.Type
			if i < fixed {
				typ = t.In(i + offset)
			} else {
				typ = t.In(t.NumIn() - 1).Elem()
			}
			// These conversions copy the PHP value into an independent
			// host buffer. Charge it before allocation.
			var count, unit int
			switch {
			case typ == byteSliceType && x.kind == KindString:
				count, unit = len(x.str()), 1
			case typ == valuesType && x.kind == KindArray:
				count, unit = x.Len(), 32
			case typ == pairsType && x.kind == KindArray:
				count, unit = x.Len(), 64
			}
			if count != 0 {
				_, err := c.capture(func(r *run) Value {
					r.allocItems(count, unit, 0)
					if unit == 1 {
						r.step(int64(count) / 64)
					} else {
						r.step(int64(count))
					}
					return Null()
				})
				if err != nil {
					return Null(), err
				}
			}
			v, e := hostConvert(x, typ)
			if e != nil {
				return Null(), fmt.Errorf("%s argument %d: %w", name, i+1, e)
			}
			in[i+offset] = v
		}
		out := target.Call(in)
		if hasErr && !out[n].IsNil() {
			return Null(), out[n].Interface().(error)
		}
		if n == 0 {
			return Null(), nil
		}
		result := out[0].Interface()
		switch out[0].Kind() {
		case reflect.Array, reflect.Map, reflect.Slice, reflect.Interface:
			return c.FromGo(result)
		}
		// Scalars cannot allocate a container or copy a byte slice.
		return FromGo(result)
	}, fn)
}
