package php

import (
	"fmt"
	"strings"
)

type arguments struct {
	values []Value
	meta   []callArg
	caller *frame
	// Internal callbacks are weak and may receive non-writable arguments.
	callback      bool
	privateResult bool // only array_sum or array_values may consume this temporary
}

func (r *run) hostArgs(args []Value) arguments {
	// A synchronous host invocation borrows this run's private slice.
	// Nested calls during class loading, error conversion or callbacks
	// must never replace an outer call's arguments before binding.
	var a arguments
	if n := len(args); n != 0 {
		if n <= len(r.argv) && !r.argvBusy {
			r.argvBusy = true
			a.values = r.argv[:n:n]
			copy(a.values, args)
		} else {
			a.values = append([]Value(nil), args...)
		}
	}
	for _, v := range a.values {
		r.validate(v)
		v.share()
	}
	return a
}

// Complex calls need a separate slice. Unpacking also expands the
// metadata. The caller already charged for explicit arguments.
func (f *frame) expandArgs(site *callSite, a *arguments) {
	r := f.r
	a.values = make([]Value, 0, len(site.args))
	var final Value
	if n := len(site.args); n > 1 {
		if last := site.args[n-1]; last.spread && f.slots[last.src].kind != KindArray {
			// A final iterator may modify an earlier reference. Consume it
			// before reading those cells, reusing the argument scratch space.
			r.step(int64(n - 1))
			roots := a.values[:n-1]
			for i, prev := range site.args[:n-1] {
				roots[i] = f.slots[prev.src]
			}
			final = r.finishUnpack(f.slots[last.src], roots)
			clear(roots)
		}
	}
	expanded := false
	for i, arg := range site.args {
		v := f.slots[arg.src]
		if !arg.spread {
			a.values = append(a.values, v)
			if expanded {
				a.meta = append(a.meta, arg)
			}
			continue
		}
		if final.kind == KindArray && i == len(site.args)-1 {
			v = final
		} else if v.kind != KindArray {
			v = r.prepareUnpack(v)
		}
		if !expanded {
			a.meta = append([]callArg{}, site.args[:i]...)
			expanded = true
		}
		r.allocItems(v.Len(), 112, 112)
		r.step(int64(v.Len()))
		var base *place
		if v.arr().origin != iteratorArgs {
			// PHP writes back only when unpacking a variable. A property
			// or subscript expression supplies a temporary array.
			slot := -1
			if arg.ref != nil && len(arg.ref.path) == 0 && f.slots[arg.ref.base].read() == v {
				slot = arg.ref.base
			}
			base = &place{unpack: &unpackedArray{slot: slot, snapshot: v}}
		}
		for j, p := range v.arr().items {
			if j&255 == 255 {
				r.poll()
			}
			m := callArg{src: j, ref: base, iterator: base == nil}
			if p.Key.kind == KindString {
				m.name = p.Key.str()
				m.emptyName = m.name == ""
			}
			a.meta = append(a.meta, m)
			a.values = append(a.values, p.Value.read().share())
		}
	}
}
func (a arguments) ref(i int) *place {
	if a.caller == nil || i >= len(a.meta) || a.meta[i].ref == nil {
		fail("Error", "argument %d must be passed by reference", i+1)
	}
	m := a.meta[i]
	if m.ref.unpack != nil {
		a.caller.r.alloc(48)
		return &place{base: m.src, unpack: m.ref.unpack}
	}
	return m.ref
}

// A Traversable sends values even to a reference parameter. As for an
// internal callback, warn and let the callee change a temporary copy.
func (a arguments) temporaryReference(i int) bool {
	if i >= len(a.meta) {
		return a.callback
	}
	return a.meta[i].iterator || a.callback && a.meta[i].ref == nil
}

func (r *run) outputRef(a arguments, i int) *place {
	if a.temporaryReference(i) {
		r.diagnose(DiagnosticByReference)
		return nil
	}
	return a.ref(i)
}
func (a arguments) writeResult(target *place, v Value) {
	if target != nil {
		a.caller.write(target, v)
	}
}

func (m callArg) named() bool        { return m.name != "" || m.emptyName }
func (a arguments) named(i int) bool { return i < len(a.meta) && a.meta[i].named() }
func (a arguments) name(i int) string {
	if i < len(a.meta) {
		return a.meta[i].name
	}
	return ""
}

// Two expressions often leave their results in nonadjacent registers.
// A typed, fixed-arity callback can take copies of the two integers
// without materializing an argument slice. Preserve callback accounting
// and cancellation on both sides of the Go call.
func (f *frame) integerPair(site *callSite) (Value, bool) {
	a, b := site.args[0], site.args[1]
	if a.spread || b.spread || a.name != "" || b.name != "" || site.dynamic >= 0 || site.firstClass {
		return Null(), false
	}
	r := f.r
	fn := r.vm.native[site.name]
	if fn == nil || fn.intPair == nil || r.vm.funcs[site.name] != nil {
		return Null(), false
	}
	x, y := f.slots[a.src], f.slots[b.src]
	if x.kind != KindInt || y.kind != KindInt {
		return Null(), false
	}
	r.alloc(64)
	prev := r.beginNative()
	defer r.endNative(prev)
	z := protectedPair(fn.intPair, x.n, y.n)
	r.poll()
	r.deliverError()
	return Int(z), true
}
func (f *frame) call(site *callSite, ins *instruction, pc int) (Value, *Error) {
	r := f.r
	// A namespace-local PHP or Go function can shadow a global builtin,
	// even if it was installed after this program was compiled.
	direct := site.builtin != nil && !r.vm.noFast && (site.fallback == "" || r.vm.funcs[site.name] == nil && r.vm.native[site.name] == nil)
	if !direct && len(site.args) == 2 && site.op == "call" && r.vm.native != nil && !r.vm.noFast {
		if v, ok := f.integerPair(site); ok {
			return v, nil
		}
	}
	a := arguments{caller: f, meta: site.args}
	if n := len(site.args); n > 0 {
		r.alloc(n * 32)
		if w := site.window; direct && w != nil {
			start := len(f.slots)
			end := start + len(w.args)
			a.meta = w.args
			a.values = f.slots[start:end:end]
			for i, p := range w.args {
				if p.src < 0 {
					a.values[i] = w.defaults[i]
				} else {
					a.values[i] = f.slots[p.src]
				}
			}
		} else if site.contiguous {
			// Borrow a read-only register window for the duration of
			// the call. Host callbacks receive a separate copy.
			base := site.args[0].src
			a.values = f.slots[base : base+n : base+n]
		} else if site.gather && !r.vm.noFast {
			start := len(f.slots)
			end := start + n
			a.values = f.slots[start:end:end]
			for i, arg := range site.args {
				a.values[i] = f.slots[arg.src]
			}
		} else {
			f.expandArgs(site, &a)
		}
	}
	name := site.name
	if direct {
		if site.fallback != "" {
			name = site.fallback
		}
		a.privateResult = site.pair == pairSum || site.pair == pairValues || site.localResult
		v := site.builtin(r, name, a)
		if site.releaseInput {
			slot := site.args[0].src
			r.vm.recycle(f.slots[slot])
			f.slots[slot] = Null()
		}
		return v, nil
	}
	if site.dynamic >= 0 {
		name = r.text(f.slots[site.dynamic])
	}
	if site.firstClass {
		return f.firstClass(site, name), nil
	}
	switch site.op {
	case "call":
		if site.fallback != "" && r.vm.funcs[name] == nil && r.vm.native[name] == nil {
			name = site.fallback
		}
		return r.named(name, a, f)
	case "dynamic":
		return r.indirect(f.slots[site.target], a, f)
	case "new":
		return r.newObject(r.resolve(f.slots[site.target], f), a, f), nil
	case "::":
		return r.staticCall(f.slots[site.target], name, site.methodKey, a, f)
	default:
		v := f.slots[site.target]
		if site.dynamic < 0 {
			if m := f.cachedMethod(v, site.methodKey, ins, pc); m != nil {
				return r.resolvedMethod(v, v.obj(), m, a, f)
			}
		}
		return r.instanceCall(v, name, site.methodKey, a, f)
	}
}
func (r *run) invokeNamed(fn *function, a arguments, f *frame) (Value, *Error) {
	if !r.vm.noFast {
		if fn.recursive {
			return r.recursive(fn, a, f), nil
		}
		if fn.record != nil {
			if v, ok := r.recordCall(fn, nil, a, nil, nil); ok {
				return v, nil
			}
		}
		if fn.hasScalar() {
			if v, ok := r.fastLeaf(fn, a, nil, nil); ok {
				return v, nil
			}
		}
	}
	return r.invokePHP(fn, scope{}, a, f, false)
}

func (r *run) named(name string, a arguments, f *frame) (Value, *Error) {
	if fn := r.vm.funcs[name]; fn != nil {
		return r.invokeNamed(fn, a, f)
	}
	return r.builtinOrHost(name, a), nil
}
func (r *run) builtinOrHost(name string, a arguments) Value {
	for _, m := range a.meta {
		if m.named() {
			return r.namedBuiltin(name, a)
		}
	}
	if fn := r.vm.native[name]; fn != nil {
		return r.native(fn, a)
	}
	if fn := builtins[name]; fn != nil {
		return fn(r, name, a)
	}
	fail("Error", "undefined function %s()", name)
	return Null()
}
func instanceMethod(c *class, name string, f *frame) *field {
	if caller := parentScope(f); caller != nil && caller != c && c.derives(caller) {
		if private := caller.methods[name]; private != nil && private.access == "private" {
			return private
		}
	}
	return c.method(name)
}
func (r *run) callMethod(v Value, name string, a arguments, f *frame) Value {
	return mustResult(r.instanceCall(v, name, "", a, f))
}

// Only a fixed method's lookup key is reusable. Dispatch, visibility
// and overloads depend on the receiver and the current scope. In
// particular __call and __callStatic must see the original spelling.
func (r *run) instanceCall(v Value, raw, name string, a arguments, f *frame) (Value, *Error) {
	if v.kind == KindClosure && nameIs(raw, "__invoke") {
		return r.indirect(v, a, f)
	}
	if v.kind != KindObject {
		fail("Error", "method %s on %s", raw, v.kind)
	}
	if name == "" || r.vm.noFast {
		name = lower(raw)
	}
	o := v.obj()
	c := o.class
	if o.gen != nil {
		return r.generatorMethod(o.gen, name, a), nil
	}
	if c.enumMethod(name) {
		return r.enumCall(c, name, a, f), nil
	}
	m := instanceMethod(c, name, f)
	if m == nil && c.throwable {
		if result, ok := r.throwableMethod(o, name, a, f); ok {
			return result, nil
		}
	}
	accessible := m != nil && visible(m, f)
	if !accessible && name != "__call" {
		if hook := c.method("__call"); hook != nil {
			return r.overload(hook, scope{self: v, class: hook.owner, called: c}, raw, a, f), nil
		}
	}
	if m == nil {
		fail("Error", "undefined method %s::%s", c.name, name)
	}
	if !accessible {
		checkAccess(m, f)
	}
	return r.resolvedMethod(v, o, m, a, f)
}
func (r *run) resolvedMethod(v Value, o *object, m *field, a arguments, f *frame) (Value, *Error) {
	c := o.class
	if m.static {
		v = Null()
	} else if fn := m.method; !r.vm.noFast && fn != nil {
		if fn.mutation != nil {
			if result, ok := r.mutate(m, o, a); ok {
				return result, nil
			}
		} else if fn.hasScalar() {
			if result, ok := r.fastLeaf(fn, a, o, m.owner); ok {
				return result, nil
			}
		} else if fn.record != nil {
			if result, ok := r.recordCall(fn, nil, a, o, m.owner); ok {
				return result, nil
			}
		}
	}
	return r.invokePHP(m.method, scope{self: v, class: m.owner, called: c}, a, f, false)
}
func (r *run) callStatic(v Value, name string, a arguments, f *frame) Value {
	return mustResult(r.staticCall(v, name, "", a, f))
}
func (r *run) staticCall(v Value, raw, name string, a arguments, f *frame) (Value, *Error) {
	c := r.resolve(v, f)
	if name == "" || r.vm.noFast {
		name = lower(raw)
	}
	if c.enumMethod(name) {
		return r.enumCall(c, name, a, f), nil
	}
	m := c.method(name)
	if m == nil && c.throwable && f != nil && f.self.kind == KindObject && f.self.obj().class.derives(c) {
		if result, ok := r.throwableMethod(f.self.obj(), name, a, f); ok {
			return result, nil
		}
	}
	if (m == nil || !visible(m, f)) && name != "__callstatic" {
		if hook := c.method("__callstatic"); hook != nil {
			return r.overload(hook, scope{class: hook.owner, called: c}, raw, a, f), nil
		}
	}
	if m == nil {
		fail("Error", "undefined method %s::%s", c.name, name)
	}
	checkAccess(m, f)
	if m.abstract {
		fail("Error", "cannot call abstract method %s::%s", c.name, name)
	}
	sc := scope{class: m.owner, called: c}
	if f != nil && v.kind == KindString && (nameIs(v.str(), "self") || nameIs(v.str(), "parent")) {
		sc.called = f.called
	}
	if !m.static {
		if f == nil || f.self.kind != KindObject || !f.self.obj().class.derives(c) {
			fail("Error", "non-static method %s::%s", c.name, name)
		}
		sc.self = f.self
	}
	return r.invokePHP(m.method, sc, a, f, false)
}

// Function strings are literal, independent of the caller's namespace.
// This lookup must never invoke an autoloader or resolve a class method.
func (r *run) functionExists(raw string) bool {
	if len(raw) > 1024 {
		// Go bindings may exceed the source identifier limit. Keep
		// folding bounded by the string allocation and polling policy.
		return r.vm.hasFunction(r.asciiCase(Null(), raw, false).str())
	}
	return r.vm.hasFunction(lower(raw))
}

// Verify callability in the initiating PHP scope. Do not run a magic
// method while checking it. The original spelling is used at invocation.
func (r *run) callable(v Value) bool {
	switch v.kind {
	case KindClosure:
		return true
	case KindObject:
		return v.obj().class.method("__invoke") != nil
	case KindString:
		raw := strings.TrimPrefix(v.str(), "\\")
		if c, m, ok := strings.Cut(raw, "::"); ok {
			return r.callableMethod(String(c), m)
		}
		return r.functionExists(raw)
	case KindArray:
		if v.Len() == 2 {
			x, _ := v.Lookup(Int(0))
			m, _ := v.Lookup(Int(1))
			return m.kind == KindString && r.callableMethod(x, m.str())
		}
	}
	return false
}

func (r *run) callbackKey(s string) string {
	if len(s) > 1024 {
		return r.asciiCase(Null(), s, false).str()
	}
	return lower(s)
}

func throwableMethodName(key string) bool {
	switch key {
	case "__construct", "__tostring", "getmessage", "getcode", "getfile", "getline", "getprevious", "gettrace", "gettraceasstring":
		return true
	}
	return false
}

func (r *run) callableMethod(receiver Value, raw string) bool {
	key := r.callbackKey(raw)
	f := r.current
	if receiver.kind == KindClosure {
		return key == "__invoke"
	}
	if receiver.kind == KindObject {
		o := receiver.obj()
		if o.gen != nil {
			return generatorMethodName(key)
		}
		c := o.class
		if c.enumMethod(key) || c.throwable && throwableMethodName(key) {
			return true
		}
		m := instanceMethod(c, key, f)
		return m != nil && !m.abstract && visible(m, f) || c.method("__call") != nil
	}
	if receiver.kind != KindString {
		return false
	}
	name := strings.TrimPrefix(receiver.str(), "\\")
	classKey := r.callbackKey(name)
	c := r.vm.classNamed(classKey)
	if c == nil {
		c = r.autoload(name, classKey)
	}
	if c == nil {
		return false
	}
	if c.enumMethod(key) {
		return true
	}
	m := c.method(key)
	if m != nil && visible(m, f) {
		return m.static && !m.abstract
	}
	return c.method("__callstatic") != nil
}
func (r *run) callValue(v Value, a arguments, f *frame) Value {
	return mustResult(r.indirect(v, a, f))
}
func (r *run) indirectName(name string, a arguments, f *frame) (Value, *Error) {
	raw := strings.TrimPrefix(name, "\\")
	if c, m, ok := strings.Cut(raw, "::"); ok {
		return r.staticCall(String(c), m, r.callbackKey(m), a, f)
	}
	return r.named(r.callbackKey(raw), a, f)
}

func (r *run) indirect(v Value, a arguments, f *frame) (Value, *Error) {
	switch v.kind {
	case KindString:
		return r.indirectName(v.str(), a, f)
	case KindClosure:
		cl := v.data.(*closure)
		if !cl.target.IsNull() {
			bound := &frame{fn: cl.fn, r: r, scope: cl.scope}
			return r.indirect(cl.target, a, bound)
		}
		if cl.fn.record != nil && !r.vm.noFast {
			if v, ok := r.recordCall(cl.fn, cl.captured, a, nil, nil); ok {
				return v, nil
			}
		}
		if !r.vm.noFast && cl.fn.hasScalar() {
			if v, ok := r.fastLeaf(cl.fn, a, nil, nil); ok {
				return v, nil
			}
		}
		sc := cl.scope
		sc.closure = cl
		return r.invokePHP(cl.fn, sc, a, f, false)
	case KindObject:
		return r.instanceCall(v, "__invoke", "", a, f)
	case KindArray:
		if v.Len() == 2 {
			x, _ := v.Lookup(Int(0))
			m, _ := v.Lookup(Int(1))
			if m.kind == KindString {
				if x.kind == KindObject || x.kind == KindClosure {
					return r.instanceCall(x, m.str(), "", a, f)
				}
				if x.kind == KindString {
					return r.staticCall(x, m.str(), "", a, f)
				}
			}
		}
	}
	fail("TypeError", "value is not callable")
	return Null(), nil
}

func (f *frame) bindReference(slot, i int, a arguments) {
	if a.temporaryReference(i) {
		f.r.diagnose(DiagnosticByReference)
		f.slots[slot] = a.values[i].share()
		return
	}
	l := a.ref(i)
	f.slots[slot] = a.caller.ref(l)
}

// Unknown names and variadics are handled after fixed positions.
func (fn *function) parameterIndex(name string) int {
	if fn.paramIndex != nil {
		if i, ok := fn.paramIndex[name]; ok {
			return i
		}
	} else {
		for i, p := range fn.params {
			if !p.variadic && p.name == name {
				return i
			}
		}
	}
	return len(fn.params)
}

func (f *frame) bindArgs(a arguments) {
	params := f.fn.params
	if len(params) > 8 || len(a.values) > 8 {
		f.r.step(int64(len(params) + len(a.values)))
	}
	if len(params) == 0 && len(a.meta) == 0 {
		return
	}
	if (f.fn.positional || f.fn.directRefs) && len(params) == len(a.values) && !f.r.vm.noFast {
		plain := true
		for i := range a.meta {
			if a.meta[i].named() {
				plain = false
				break
			}
		}
		if plain {
			for i, p := range params {
				if p.ref {
					f.bindReference(p.slot, i, a)
				} else {
					f.slots[p.slot] = a.values[i].share()
				}
			}
			return
		}
	}
	for _, p := range params {
		f.slots[p.slot] = Value{kind: kindUndefined}
	}
	var variadic *array
	n := len(params)
	if n > 0 && params[n-1].variadic {
		n--
		f.r.entries(max(0, len(a.values)-n))
		arr := makeArray(max(0, len(a.values)-n))
		variadic = arr.arr()
		f.slots[params[n].slot] = arr
	}
	named := false
	for i, v := range a.values {
		idx := i
		name := a.name(i)
		if a.named(i) {
			named = true
			idx = f.fn.parameterIndex(name)
		} else if named {
			fail("Error", "positional argument after named argument")
		}
		if idx >= n {
			if variadic != nil {
				if len(variadic.items) >= f.r.vm.limits.MaxArray {
					f.r.arrayLimit("variadic arguments exceed array size", int64(len(variadic.items)), 1)
				}
				if a.named(i) {
					k := stringKey(name)
					if _, ok := variadic.find(k); ok {
						fail("Error", "duplicate named argument")
					}
					variadic.put(k, v.share())
				} else {
					variadic.append(v.share())
				}
			} else if a.named(i) {
				fail("Error", "unknown named argument $%s", name)
			}
			continue
		}
		p := params[idx]
		if f.slots[p.slot].kind != kindUndefined {
			fail("Error", "duplicate argument $%s", p.name)
		}
		if p.ref {
			f.bindReference(p.slot, i, a)
		} else {
			f.slots[p.slot] = v.share()
		}
	}
	for _, p := range params {
		if !p.optional && f.slots[p.slot].kind == kindUndefined {
			fail("ArgumentCountError", "missing argument $%s for %s()", p.name, f.fn.name)
		}
	}
}

func (f *frame) makeClosure(site *closureSite) Value {
	f.r.alloc(160 + len(site.slots)*32)
	// Small capture lists live exactly as long as the closure. Store
	// their Values alongside it, still promoting referenced locals.
	var cl *closure
	switch len(site.slots) {
	case 1:
		c := new(struct {
			closure
			cells [1]Value
		})
		cl = &c.closure
		cl.captured = c.cells[:]
	case 2:
		c := new(struct {
			closure
			cells [2]Value
		})
		cl = &c.closure
		cl.captured = c.cells[:]
	default:
		cl = &closure{captured: make([]Value, len(site.slots))}
	}
	cl.id, cl.fn, cl.scope = f.r.vm.id, site.fn, f.scope
	cl.scope.closure = nil
	if site.static {
		cl.scope.self = Null()
	}
	for i, slot := range site.slots {
		if site.fn.captures[i].ref {
			cl.captured[i] = reference(&f.slots[slot])
		} else {
			cl.captured[i] = f.slots[slot].read().share()
		}
	}
	return Value{kind: KindClosure, data: cl}
}
func (f *frame) constant(n string) Value {
	switch lower(n) {
	case "__function__":
		if f.fn.name == "{main}" {
			return String("")
		}
		if f.fn.name == "" {
			return String("{closure}")
		}
		return String(f.fn.name)
	case "__class__":
		if f.class != nil {
			return String(f.class.name)
		}
		return String("")
	case "__method__":
		if f.class != nil {
			return String(f.class.name + "::" + f.fn.name)
		}
		return f.constant("__FUNCTION__")
	case "__file__":
		return String(f.fn.file)
	case "__dir__":
		if i := strings.LastIndexByte(f.fn.file, '/'); i >= 0 {
			return String(f.fn.file[:i])
		}
		return String(".")
	}
	if v, ok := f.r.vm.consts[n]; ok {
		return v.share()
	}
	if v, ok := builtinConstants[n]; ok {
		return v
	}
	fail("Error", "undefined constant %s", n)
	return Null()
}
func (r *run) debugName(f *frame) string {
	if f.class != nil {
		return fmt.Sprintf("%s::%s", f.class.name, f.fn.name)
	}
	return f.fn.name
}

func (f *frame) firstClass(site *callSite, name string) Value {
	r := f.r
	raw := name
	name = r.callbackKey(name)
	var target Value
	switch site.op {
	case "call":
		if site.fallback != "" && r.vm.funcs[name] == nil && r.vm.native[name] == nil {
			name = site.fallback
		}
		target = String(name)
	case "dynamic":
		target = f.slots[site.target]
		if target.kind == KindClosure {
			return target
		}
	case "::":
		c := r.resolve(f.slots[site.target], f)
		m := c.method(name)
		if !c.enumMethod(name) {
			if m == nil || !visible(m, f) {
				if c.method("__callstatic") == nil {
					fail("Error", "invalid static callable %s", name)
				}
			} else if m.abstract || !m.static {
				fail("Error", "invalid static callable %s", name)
			}
		}
		target = List(String(c.name), String(raw))
	case "->":
		obj := f.slots[site.target]
		if obj.kind == KindClosure && name == "__invoke" {
			return obj
		}
		if obj.kind != KindObject {
			fail("Error", "callable requires object")
		}
		if !r.callableMethod(obj, raw) {
			fail("Error", "undefined or inaccessible method %s", name)
		}
		target = List(obj, String(raw))
	default:
		fail("Error", "invalid first-class callable")
	}
	if site.op == "dynamic" && target.kind == KindArray && target.Len() == 2 {
		// PHP captures the resolved receiver and method, not mutable
		// reference cells in the original array.
		obj, _ := target.Lookup(Int(0))
		method, _ := target.Lookup(Int(1))
		if obj.kind == KindClosure && method.kind == KindString && nameIs(method.str(), "__invoke") {
			return obj
		}
		target = List(obj, method)
	}
	if (site.op == "call" || site.op == "dynamic") && !r.callable(target) {
		fail("Error", "invalid callable")
	}
	r.alloc(320)
	return Value{kind: KindClosure, data: &closure{target: target.share(), id: r.vm.id, fn: f.fn, scope: f.scope}}
}
