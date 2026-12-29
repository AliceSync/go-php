package php

import (
	"fmt"
	"strings"
)

type class struct {
	enum                   *enumInfo
	kind                   string
	readonly, abstract     bool
	interfaces             map[*class]bool
	requirements           map[string]*member
	members                []*member
	name                   string
	parent                 *class
	final, throwable       bool
	methods, props, consts map[string]*field
	fields                 []*field
}
type field struct {
	ready, initializing bool
	caseIndex           uint32 // index into the owning enum, never a session value
	*member
	owner   *class
	storage string
	value   Value
}
type object struct {
	gen       *generator
	id        *owner
	class     *class
	index     map[string]*Value
	order     []objectSlot
	exception *throwable
}
type scope struct {
	self          Value
	class, called *class
	closure       *closure
}
type closure struct {
	statics  map[int]*Value
	target   Value
	id       *owner
	fn       *function
	scope    scope
	captured []Value
}

func (c *class) derives(target *class) bool {
	for ; c != nil; c = c.parent {
		if c == target || c.interfaces[target] {
			return true
		}
	}
	return false
}
func (c *class) method(name string) *field {
	for ; c != nil; c = c.parent {
		if m := c.methods[name]; m != nil {
			return m
		}
	}
	return nil
}
func (c *class) lookup(name string, constant bool) *field {
	for ; c != nil; c = c.parent {
		var m *field
		if constant {
			m = c.consts[name]
		} else {
			m = c.props[name]
		}
		if m != nil {
			return m
		}
	}
	return nil
}
func visible(m *field, f *frame) bool {
	if m.access == "public" {
		return true
	}
	if f == nil || f.class == nil {
		return false
	}
	if m.access == "private" {
		return f.class == m.owner
	}
	return f.class.derives(m.owner) || m.owner.derives(f.class)
}
func checkAccess(m *field, f *frame) {
	if !visible(m, f) {
		fail("Error", "cannot access %s %s::%s", m.access, m.owner.name, m.name)
	}
}
func parentScope(f *frame) *class {
	if f != nil {
		return f.class
	}
	return nil
}

// Builtin descriptors contain no script state. Only this initialization
// constructs them. All user fields, including inherited static properties,
// are resolved in the per-VM class table.
var builtinClasses = func() map[string]*class {
	classes := make(map[string]*class, 18)
	traversable := &class{name: "Traversable", kind: "interface"}
	iterator := &class{name: "Iterator", kind: "interface", interfaces: map[*class]bool{traversable: true}}
	classes["traversable"] = traversable
	classes["iterator"] = iterator
	classes["generator"] = &class{name: "Generator", kind: "generator", final: true, interfaces: map[*class]bool{iterator: true, traversable: true}}
	unit := &class{name: "UnitEnum", kind: "interface"}
	classes["unitenum"] = unit
	classes["backedenum"] = &class{name: "BackedEnum", kind: "interface", interfaces: map[*class]bool{unit: true}}
	classes["stdclass"] = &class{name: "stdClass"}
	for _, spec := range [][2]string{
		{"Exception", ""}, {"Error", ""}, {"TypeError", "error"}, {"ArgumentCountError", "typeerror"},
		{"ValueError", "error"}, {"ArithmeticError", "error"}, {"DivisionByZeroError", "arithmeticerror"},
		{"UnhandledMatchError", "error"}, {"RuntimeException", "exception"}, {"LogicException", "exception"},
		{"InvalidArgumentException", "logicexception"}, {"OutOfBoundsException", "runtimeexception"},
		{"CompileError", "error"}, {"ParseError", "compileerror"},
		{"HostError", "runtimeexception"}, {"OutputError", "runtimeexception"},
	} {
		classes[lower(spec[0])] = &class{name: spec[0], parent: classes[spec[1]], throwable: true}
	}
	return classes
}()

func (vm *VM) classNamed(name string) *class {
	if c := vm.classes[name]; c != nil {
		return c
	}
	return builtinClasses[name]
}

func reservedType(n string) bool {
	return n == "throwable" || n == "closure" || n == "self" || n == "parent" || n == "static"
}
func (r *run) declareClasses(defs []*classDef) {
	if len(defs) == 0 {
		return
	}
	r.step(int64(len(defs)))
	pending := map[string]*classDef{}
	for _, d := range defs {
		n := lower(d.name)
		if r.vm.classNamed(n) != nil || reservedType(n) {
			fail("Error", "class %s already defined or reserved", d.name)
		}
		pending[n] = d
	}
	var loading *classDef
	defer func() {
		if v := recover(); v != nil {
			r.vm.typeRollback = true
			for _, def := range defs {
				delete(r.vm.classes, lower(def.name))
			}
			err := caught(v)
			if err.Line == 0 && loading != nil {
				err.File = loading.file
				err.Line = loading.line
			}
			panic(err)
		}
	}()
	var load func(*classDef, int)
	load = func(d *classDef, depth int) {
		loading = d
		if depth > 128 {
			limit("inheritance depth exceeded")
		}
		n := lower(d.name)
		if r.vm.classNamed(n) != nil {
			return
		}
		delete(pending, n)
		var parent *class
		if d.parent != "" {
			p := lower(d.parent)
			if other := pending[p]; other != nil {
				load(other, depth+1)
			}
			parent = r.vm.classNamed(p)
			if parent == nil || parent.final || parent.kind == "interface" || parent.kind == "trait" || parent.readonly != d.readonly {
				fail("Error", "cannot extend %s", d.parent)
			}
			height := 0
			for x := parent; x != nil; x = x.parent {
				height++
				if height > 128 {
					limit("inheritance depth exceeded")
				}
			}
		}
		r.step(int64(len(d.members)))
		r.alloc(384 + len(d.members)*128)
		c := &class{name: d.name, kind: d.kind, readonly: d.readonly, abstract: d.abstract, parent: parent, final: d.final, throwable: parent != nil && parent.throwable}
		if parent != nil {
			r.alloc(8 * len(parent.fields))
			c.fields = append(c.fields, parent.fields...)
		}
		c.compose(r, d, func(name string) *class {
			key := lower(name)
			if dep := pending[key]; dep != nil {
				load(dep, depth+1)
			}
			target := r.vm.classNamed(key)
			if target == nil {
				fail("Error", "missing type or cyclic dependency %s", name)
			}
			return target
		})
		loading = d
		for i, m := range c.members {
			if i&255 == 255 {
				r.poll()
			}
			fl := &field{member: m, owner: c, storage: m.name, ready: m.init == nil}
			if m.typ != "" && m.init == nil {
				fl.value = Value{kind: kindUndefined}
			}
			switch {
			case m.method != nil:
				k := lower(m.name)
				if old := parent.method(k); old != nil && old.access != "private" {
					if old.final || old.static != m.static || m.access == "private" || m.access == "protected" && old.access == "public" {
						fail("Error", "illegal override of %s::%s", old.owner.name, m.name)
					}
				}
				table(&c.methods)[k] = fl
			case m.constant:
				if old := parent.lookup(m.name, true); old != nil && old.final {
					fail("Error", "cannot override final class constant")
				}
				table(&c.consts)[m.name] = fl
			default:
				if c.props[m.name] != nil {
					fail("Error", "duplicate property %s", m.name)
				}
				if m.access == "private" {
					fl.storage = "\x00" + c.name + "\x00" + m.name
				}
				table(&c.props)[m.name] = fl
				if !m.static {
					c.fields = append(c.fields, fl)
				}
			}
		}
		if c.kind == "enum" {
			r.linkEnum(c, d)
		} else if c.interfaces[r.vm.classNamed("unitenum")] {
			fail("Error", "only enums may implement UnitEnum")
		}
		c.checkRequirements(r)
		table(&r.vm.classes)[n] = c

	}
	for _, d := range defs {
		load(d, 0)
	}
}
func (r *run) classByName(name string, f *frame) *class {
	key := strings.TrimPrefix(name, "\\")
	if nameIs(key, "self") || nameIs(key, "parent") || nameIs(key, "static") {
		if f == nil || f.class == nil {
			fail("Error", "%s outside class", lower(key))
		}
		if nameIs(key, "parent") {
			if f.class.parent == nil {
				fail("Error", "class has no parent")
			}
			return f.class.parent
		}
		if nameIs(key, "static") {
			return f.called
		}
		return f.class
	}
	// The lookup cannot retain its key. Fold short names in a local
	// buffer, even when supplied dynamically or through a namespace.
	var buf [64]byte
	if len(key) > len(buf) {
		return r.vm.classNamed(lower(key))
	}
	for i := 0; i < len(key); i++ {
		buf[i] = lowerByte(key[i])
	}
	return r.vm.classNamed(string(buf[:len(key)]))
}
func (r *run) resolve(v Value, f *frame) *class {
	if v.kind == KindObject {
		return v.obj().class
	}
	if v.kind != KindString {
		fail("TypeError", "expected a class name")
	}
	c := r.classByName(v.str(), f)
	if c == nil && r.vm.autoEnabled() {
		raw := strings.TrimPrefix(v.str(), "\\")
		c = r.autoload(raw, lower(raw))
	}
	if c == nil {
		fail("Error", "unknown class %s", v.str())
	}
	return c
}
func (r *run) instance(v Value, name string, f *frame) bool {
	if v.kind == KindClosure {
		return nameIs(name, "closure")
	}
	if v.kind != KindObject {
		return false
	}
	if nameIs(name, "throwable") {
		return v.obj().class.throwable
	}
	return v.obj().class.derives(r.classByName(name, f))
}
func (r *run) allocate(c *class) Value {
	r.alloc(192 + 128*len(c.fields))
	o := newObject(r.vm.id, c, len(c.fields))
	for _, fld := range c.fields {
		r.initialize(fld)
		v := fld.value.share()
		if existing := o.slot(fld.storage); existing != nil {
			*existing = v
		} else {
			o.addSlot(fld.storage, v)
		}
	}
	return Value{kind: KindObject, data: o}
}
func (r *run) newObject(c *class, args arguments, f *frame) Value {
	if c.enum != nil || c.kind == "generator" || c.abstract || c.kind == "interface" || c.kind == "trait" {
		fail("Error", "cannot instantiate %s", c.name)
	}
	obj := r.allocate(c)
	if c.throwable {
		e := Error{Kind: c.name, fromPHP: true}
		if f != nil {
			e.locate(f)
		}
		r.attachThrowable(obj.obj(), e)
	}
	if ctor := c.method("__construct"); ctor != nil {
		checkAccess(ctor, f)
		if ctor.static {
			fail("Error", "constructor cannot be static")
		}
		r.invoke(ctor.method, scope{self: obj, class: ctor.owner, called: c}, args, f, false)
	} else if c.throwable {
		r.initThrowable(obj.obj(), args, f)
	}
	return obj
}
func (r *run) cloneObject(v Value) Value {
	if v.kind != KindObject {
		fail("Error", "clone requires object")
	}
	o := v.obj()
	if o.class.enum != nil || o.gen != nil || o.class.throwable {
		fail("Error", "cannot clone %s", o.class.name)
	}
	r.alloc(192 + 128*len(o.order))
	copyObj := newObject(o.id, o.class, len(o.order))
	for _, slot := range o.order {
		copyObj.addSlot(slot.name, slot.cell.share())
	}
	dst := Value{kind: KindObject, data: copyObj}
	if o.class.method("__clone") != nil {
		r.callMethod(dst, "__clone", arguments{}, r.current)
	}
	return dst
}
func propertyField(o *object, name string, f *frame) *field {
	if parent := parentScope(f); parent != nil && o.class.derives(parent) {
		if m := parent.props[name]; m != nil && m.access == "private" {
			return m
		}
	}
	return o.class.lookup(name, false)
}
func (r *run) property(v Value, name string, f *frame, quiet bool) Value {
	if v.kind != KindObject {
		if quiet || v.kind == KindNull {
			if !quiet {
				r.diagnose(DiagnosticUndefinedProperty)
			}
			return Null()
		}
		fail("Error", "property read on %s", v.kind)
	}
	o := v.obj()
	if len(name) > 0 && name[0] == 0 {
		fail("Error", "invalid property name")
	}
	m := propertyField(o, name, f)
	key := name
	if m != nil {
		key = m.storage
	}
	p := o.slot(key)
	if p == nil || m != nil && !visible(m, f) {
		if quiet && r.hasHook(o, "__isset", name) && !r.hook(o, "__isset", name, f).Bool() {
			return Null()
		}
		if r.hasHook(o, "__get", name) {
			return r.hook(o, "__get", name, f)
		}
		// A magic __isset may have initialized the property.
		p = o.slot(key)
	}
	if m != nil {
		if quiet && !visible(m, f) {
			return Null()
		}
		checkAccess(m, f)
		if m.static {
			fail("Error", "static property accessed on object")
		}
	}
	if p != nil {
		if p.kind == kindUndefined && !quiet {
			fail("Error", "uninitialized property %s::$%s", o.class.name, name)
		}
		return p.read()
	}
	if !quiet {
		r.diagnose(DiagnosticUndefinedProperty)
	}
	return Null()
}
func (r *run) propertyAddress(o *object, name string, f *frame) (*Value, string) {
	if o.class.enum != nil || o.gen != nil {
		fail("Error", "immutable built-in property")
	}
	k, typ := name, ""
	if len(name) > 0 && name[0] == 0 {
		fail("Error", "invalid property name")
	}
	if m := propertyField(o, name, f); m != nil {
		checkAccess(m, f)
		k = m.storage
		typ = m.typ
		if m.static {
			fail("Error", "static property accessed on object")
		}
	}
	if cell := o.slot(k); cell != nil {
		return cell, typ
	}
	if o.class.readonly {
		fail("Error", "dynamic property on readonly class")
	}
	if r.vm.diagnostics != nil && !o.class.derives(builtinClasses["stdclass"]) && propertyField(o, name, f) == nil {
		r.diagnose(DiagnosticDynamicProperty)
	}
	r.alloc(128)
	return o.addSlot(k, Null()), typ
}
func (r *run) unsetProperty(o *object, name string, f *frame) {
	if o.class.enum != nil {
		fail("Error", "cannot unset an enum property")
	}
	if missing(o, name, f) && r.hasHook(o, "__unset", name) {
		r.hook(o, "__unset", name, f)
		return
	}
	k := name
	if m := propertyField(o, name, f); m != nil {
		checkAccess(m, f)
		if m.readonly {
			fail("Error", "cannot unset readonly property")
		}
		k = m.storage
		if m.typ != "" {
			o.unsetSlot(k, true)
			return
		}
	}
	o.unsetSlot(k, false)
}
func (r *run) staticAddress(v Value, name string, f *frame) (*Value, string) {
	c := r.resolve(v, f)
	m := c.lookup(name, false)
	if m == nil || !m.static {
		fail("Error", "undefined static property %s::$%s", c.name, name)
	}
	checkAccess(m, f)
	r.initialize(m)
	return &m.value, m.typ
}
func (r *run) staticValue(v Value, name string, f *frame, quiet bool) Value {
	if quiet {
		m := r.resolve(v, f).lookup(name, false)
		if m == nil || !m.static || !visible(m, f) {
			return Null()
		}
	}
	p, _ := r.staticAddress(v, name, f)
	if p.kind == kindUndefined && !quiet {
		fail("Error", "uninitialized static property %s", name)
	}
	return p.read()
}
func (r *run) classConstant(v Value, name string, f *frame) Value {
	isClass := len(name) == 5 && strings.EqualFold(name, "class")
	if isClass && v.kind == KindString {
		switch lower(v.str()) {
		case "self", "parent", "static":
		default:
			return v
		}
	}
	c := r.resolve(v, f)
	if isClass {
		return String(c.name)
	}
	val, _ := r.resolveConstant(c, name, f)
	return val.share()
}

// Cache only a fixed public name. Enum values belong to the running VM.
func (r *run) resolveConstant(c *class, name string, f *frame) (*Value, bool) {
	m := c.lookup(name, true)
	if m == nil {
		fail("Error", "undefined constant %s::%s", c.name, name)
	}
	checkAccess(m, f)
	if m.enumCase {
		return &r.ensureEnum(m.owner).cases[m.caseIndex].self, m.access == "public"
	}
	r.initialize(m)
	return &m.value, m.access == "public"
}
func (r *run) text(v Value) string {
	if v.kind < KindObject {
		if v.kind == KindArray {
			r.diagnose(DiagnosticArrayToString)
		}
		return v.String()
	}
	if v.kind == KindObject && v.obj().class.method("__tostring") != nil {
		x := r.callMethod(v, "__tostring", arguments{}, r.current)
		if x.kind == KindString {
			return x.str()
		}
	}
	fail("Error", "%s cannot be converted to string", v.ClassName())
	return ""
}
func (r *run) toObject(v Value) Value {
	if v.kind >= KindObject {
		return v
	}
	obj := r.allocate(r.vm.classNamed("stdclass"))
	o := obj.obj()
	if v.kind == KindArray {
		for _, p := range v.arr().items {
			ptr, _ := r.propertyAddress(o, p.Key.String(), nil)
			*ptr = p.Value.read().share()
		}
	} else if v.kind != KindNull {
		ptr, _ := r.propertyAddress(o, "scalar", nil)
		*ptr = v
	}
	return obj
}
func (r *run) toArray(v Value) Value {
	if v.kind == KindArray {
		return v.share()
	}
	if v.kind == KindNull {
		return makeArray(0)
	}
	if v.kind != KindObject {
		return List(v)
	}
	o := v.obj()
	r.entries(len(o.order))
	a := makeArray(len(o.order))
	for _, slot := range o.order {
		k, p := slot.name, slot.cell
		if p.kind != kindUndefined {
			name := k
			if field := o.class.lookup(k, false); field != nil && field.access == "protected" {
				name = "\x00*\x00" + k
			}
			a.arr().put(mustKey(String(name)), p.read().share())
		}
	}
	return a
}

func (r *run) coerce(v Value, typ string, strict bool, f *frame) Value {
	if typ == "" || typ == v.kind.String() || typ == "mixed" {
		return v
	}
	// Class names can be checked directly without allocating a folded
	// copy for every typed call. Leave unions and pseudo-types on the
	// regular path, including special callable and iterable handling.
	if v.kind == KindObject && !r.vm.noFast && !strings.Contains(typ, "|") {
		switch {
		case typ == "self" && f != nil && f.class != nil && f.class == v.obj().class:
			return v
		case nameIs(typ, "callable"), nameIs(typ, "iterable"), nameIs(typ, "true"), nameIs(typ, "false"), nameIs(typ, "void"):
		default:
			if r.instance(v, typ, f) {
				return v
			}
		}
	}
	normalized := lower(typ)
	types := []string{normalized}
	if strings.Contains(normalized, "|") {
		types = strings.Split(normalized, "|")
	}
	for _, t := range types {
		if t == v.kind.String() || t == "mixed" {
			return v
		}
		switch t {
		case "void":
			if v.IsNull() {
				return v
			}
		case "true", "false":
			if v.kind == KindBool && v.Bool() == (t == "true") {
				return v
			}
		case "object":
			if v.kind == KindClosure {
				return v
			}
		case "iterable":
			if v.kind == KindArray || v.kind == KindObject && v.obj().gen != nil {
				return v
			}
		case "callable":
			if r.callable(v) {
				return v
			}
		default:
			if r.instance(v, t, f) {
				return v
			}
		}
	}
	for _, t := range types {
		if t == "float" && v.kind == KindInt {
			return Float(v.Float())
		}
	}
	if !strict && !v.IsNull() && v.kind < KindArray {
		for _, target := range []string{"int", "float", "string", "bool"} {
			for _, t := range types {
				if t != target {
					continue
				}
				switch t {
				case "string":
					return String(v.String())
				case "bool":
					return Bool(v.Bool())
				case "float", "int":
					n := v
					if v.kind == KindString {
						var ok bool
						n, ok = numeric(v.str(), false)
						if !ok {
							continue
						}
					}
					if t == "float" {
						return Float(n.Float())
					}
					if n.kind == KindFloat {
						if n.dbl() >= 0x1p63 || n.dbl() < -0x1p63 || n.dbl() != n.dbl() {
							continue
						}
						if v.kind == KindString && strings.Contains("|"+lower(typ)+"|", "|float|") {
							return n
						}
					}
					return Int(n.Int())
				}
			}
		}
	}
	fail("TypeError", "expected %s, got %s", typ, fmt.Sprint(v.kind))
	return Null()
}

// Resolve defaults on first use. This allows forward class constants while
// keeping all cached values and circular-initializer state local to the VM.
func (r *run) initialize(m *field) {
	if m.ready {
		return
	}
	if m.initializing {
		fail("Error", "circular initializer for %s::%s", m.owner.name, m.name)
	}
	m.initializing = true
	defer func() { m.initializing = false }()
	v := r.invoke(m.init, scope{class: m.owner, called: m.owner}, arguments{}, nil, false)
	if m.typ != "" {
		v = r.coerce(v, m.typ, true, nil)
	}
	m.value = v.share()
	m.ready = true
}
