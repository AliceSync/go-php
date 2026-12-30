package php

import (
	"fmt"
	"strings"
)

type class struct {
	enum                             *enumInfo
	kind                             string
	readonly, abstract, inlineFields bool
	interfaces                       map[*class]bool
	requirements                     map[string]*member
	members                          []*member
	name                             string
	parent                           *class
	final, throwable                 bool
	methods, props, consts           map[string]*field
	fields                           []*field
}

// A field belongs to its immutable class, possibly shared across VMs.
// Values, initializer guards and writable static cells live on the VM.
type field struct {
	caseIndex uint32 // index into the owning enum, never a session value
	*member
	owner   *class
	storage string
}

type fieldState struct {
	value               Value
	ready, initializing bool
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
func builtinInterface(name string, methods map[string]int) *class {
	c := &class{name: name, kind: "interface", requirements: make(map[string]*member, len(methods))}
	for fn, n := range methods {
		c.requirements[lower(fn)] = &member{name: fn, access: "public", abstract: true, method: &function{name: fn, params: make([]parameter, n)}}
	}
	return c
}

var builtinClasses = func() map[string]*class {
	classes := make(map[string]*class, 18)
	traversable := &class{name: "Traversable", kind: "interface"}
	iterator := builtinInterface("Iterator", map[string]int{"current": 0, "key": 0, "next": 0, "rewind": 0, "valid": 0})
	aggregate := builtinInterface("IteratorAggregate", map[string]int{"getIterator": 0})
	iterator.interfaces = map[*class]bool{traversable: true}
	aggregate.interfaces = map[*class]bool{traversable: true}
	classes["iteratoraggregate"] = aggregate
	classes["stringable"] = builtinInterface("Stringable", map[string]int{"__toString": 0})
	classes["countable"] = builtinInterface("Countable", map[string]int{"count": 0})
	classes["arrayaccess"] = builtinInterface("ArrayAccess", map[string]int{"offsetExists": 1, "offsetGet": 1, "offsetSet": 2, "offsetUnset": 1})
	classes["traversable"] = traversable
	classes["iterator"] = iterator
	classes["generator"] = &class{name: "Generator", kind: "generator", final: true, interfaces: map[*class]bool{iterator: true, traversable: true}}
	unit := &class{name: "UnitEnum", kind: "interface"}
	classes["unitenum"] = unit
	classes["roundingmode"] = roundingModeClass(unit)
	classes["backedenum"] = &class{name: "BackedEnum", kind: "interface", interfaces: map[*class]bool{unit: true}}
	classes["stdclass"] = &class{name: "stdClass"}
	classes["jsonserializable"] = &class{name: "JsonSerializable", kind: "interface", requirements: map[string]*member{
		"jsonserialize": {name: "jsonSerialize", access: "public", abstract: true, method: &function{name: "jsonSerialize"}},
	}}
	for _, spec := range [][2]string{
		{"Exception", ""}, {"JsonException", "exception"}, {"Error", ""}, {"TypeError", "error"}, {"ArgumentCountError", "typeerror"},
		{"ValueError", "error"}, {"ArithmeticError", "error"}, {"DivisionByZeroError", "arithmeticerror"},
		{"UnhandledMatchError", "error"}, {"RuntimeException", "exception"}, {"LogicException", "exception"},
		{"InvalidArgumentException", "logicexception"}, {"OutOfBoundsException", "runtimeexception"},
		{"CompileError", "error"}, {"ParseError", "compileerror"},
		{"HostError", "runtimeexception"}, {"OutputError", "runtimeexception"},
	} {
		c := &class{name: spec[0], parent: classes[spec[1]], throwable: true}
		if c.parent == nil {
			c.interfaces = map[*class]bool{classes["stringable"]: true}
		}
		classes[lower(spec[0])] = c
	}
	return classes
}()

// declaredClass excludes built-in types. A VM uses either the first
// read-only table or a mutable table containing all installed types.
func (vm *VM) declaredClass(name string) *class {
	if p := vm.initialClasses; p != nil {
		if p.single != nil {
			if p.singleKey == name {
				return p.single
			}
			return nil
		}
		return p.types[name]
	}
	return vm.classes[name]
}

// The first linked group is a read-only view. Move its descriptors to
// private storage before installing another group or a dynamic declaration.
// Mutable static fields, enum cases and object state are always VM-local.
func (vm *VM) writableClasses() map[string]*class {
	all := table(&vm.classes)
	if p := vm.initialClasses; p != nil {
		p.copyTo(all)
		vm.initialClasses = nil
	}
	return all
}

func (vm *VM) classNamed(name string) *class {
	if c := vm.declaredClass(name); c != nil {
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
			fl := &field{member: m, owner: c, storage: m.name}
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
		if m := c.methods["__tostring"]; m != nil && m.access == "public" && !m.static {
			table(&c.interfaces)[builtinClasses["stringable"]] = true
		}
		if c.kind != "interface" && c.derives(builtinClasses["traversable"]) {
			iter, agg := c.derives(builtinClasses["iterator"]), c.derives(builtinClasses["iteratoraggregate"])
			if iter == agg {
				fail("Error", "%s must implement exactly one of Iterator and IteratorAggregate", c.name)
			}
		}
		c.checkRequirements(r)
		c.inlineFields = canInlineFields(c.fields)
		r.vm.writableClasses()[n] = c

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
	if c.inlineFields && !r.vm.noFast {
		return Value{kind: KindObject, data: newInlineObject(r.vm.id, c)}
	}
	o := newObject(r.vm.id, c, len(c.fields))
	for _, fld := range c.fields {
		var v Value
		if fld.init != nil {
			v = r.fieldValue(fld).share()
		} else if fld.typ != "" {
			v = Value{kind: kindUndefined}
		}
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
	if p == nil || unsetCell(p) || m != nil && !visible(m, f) {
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
			if m != nil && m.typ != "" {
				fail("Error", "uninitialized property %s::$%s", o.class.name, name)
			}
			r.diagnose(DiagnosticUndefinedProperty)
		}
		return p.read()
	}
	if !quiet {
		r.diagnose(DiagnosticUndefinedProperty)
	}
	return Null()
}
func (r *run) propertyAddress(o *object, name string, f *frame) (*Value, *field) {
	if o.class.enum != nil || o.gen != nil {
		fail("Error", "immutable built-in property")
	}
	k := name
	var typed *field
	if len(name) > 0 && name[0] == 0 {
		fail("Error", "invalid property name")
	}
	if m := propertyField(o, name, f); m != nil {
		checkAccess(m, f)
		k = m.storage
		if m.typ != "" {
			typed = m
		}
		if m.static {
			fail("Error", "static property accessed on object")
		}
	}
	if cell := o.slot(k); cell != nil {
		return cell, typed
	}
	if o.class.readonly {
		fail("Error", "dynamic property on readonly class")
	}
	if r.vm.diagnostics != nil && !o.class.derives(builtinClasses["stdclass"]) && propertyField(o, name, f) == nil {
		r.diagnose(DiagnosticDynamicProperty)
	}
	r.alloc(128)
	return o.addSlot(k, Null()), typed
}
func (r *run) unsetProperty(o *object, name string, f *frame) {
	if o.class.enum != nil {
		fail("Error", "cannot unset an enum property")
	}
	if missing(o, name, f) && r.hasHook(o, "__unset", name) {
		r.hook(o, "__unset", name, f)
		return
	}
	if m := propertyField(o, name, f); m != nil {
		checkAccess(m, f)
		if m.readonly {
			fail("Error", "cannot unset readonly property")
		}
		o.unsetSlot(m.storage, true)
		return
	}
	o.unsetSlot(name, false)
}
func (r *run) staticAddress(v Value, name string, f *frame) (*Value, *field) {
	c := r.resolve(v, f)
	m := c.lookup(name, false)
	if m == nil || !m.static {
		fail("Error", "undefined static property %s::$%s", c.name, name)
	}
	checkAccess(m, f)
	p := r.fieldValue(m)
	if m.typ == "" {
		return p, nil
	}
	return p, m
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
	return r.fieldValue(m), m.access == "public"
}
func (v Value) stringable() bool {
	return v.kind == KindObject && (v.obj().class.throwable || v.obj().class.method("__tostring") != nil)
}
func (r *run) text(v Value) string {
	if v.kind < KindObject {
		if v.kind == KindArray {
			r.diagnose(DiagnosticArrayToString)
		}
		return v.String()
	}
	if v.stringable() {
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

// Type names on a property refer to its declaring scope, even for
// assignments made by unrelated callers or through an inherited property.
func (r *run) coerceField(v Value, m *field, strict bool) Value {
	if m.typ == v.kind.String() || m.typ == "mixed" {
		return v
	}
	return r.coerce(v, m.typ, strict, &frame{scope: scope{class: m.owner, called: m.owner}})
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
			if r.satisfies(v, typ, f) {
				return v
			}
		}
	}
	var allowInt, allowFloat, allowString, allowBool bool
	for rest, more := typ, true; more; {
		var t string
		t, rest, more = strings.Cut(rest, "|")
		if t == v.kind.String() || t == "mixed" {
			return v
		}
		switch t {
		case "int":
			allowInt = true
		case "float":
			allowFloat = true
		case "string":
			allowString = true
		case "bool":
			allowBool = true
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
			if v.kind == KindArray || implements(v, "traversable") {
				return v
			}
		case "callable":
			if r.callable(v) {
				return v
			}
		default:
			if r.satisfies(v, t, f) {
				return v
			}
		}
	}
	if allowFloat && v.kind == KindInt {
		return Float(v.Float())
	}
	if !strict && allowString && v.stringable() {
		return String(r.text(v))
	}
	if !strict && !v.IsNull() && v.kind < KindArray {
		if allowInt || allowFloat {
			n, ok := v, true
			if v.kind == KindString {
				n, ok = numeric(v.str(), false)
			}
			if ok {
				if allowInt && n.kind != KindFloat {
					return Int(n.Int())
				}
				if allowInt && !(allowFloat && v.kind == KindString) && n.dbl() >= -0x1p63 && n.dbl() < 0x1p63 {
					if r.vm.diagnostics != nil && float64(n.Int()) != n.dbl() {
						r.diagnose(DiagnosticLossyConversion)
					}
					return Int(n.Int())
				}
				if allowFloat {
					return Float(n.Float())
				}
			}
		}
		if allowString {
			return String(v.String())
		}
		if allowBool {
			return Bool(v.Bool())
		}
	}
	fail("TypeError", "expected %s, got %s", typ, fmt.Sprint(v.kind))
	return Null()
}

// Resolve defaults on first use. A shared inherited field has one cell per
// session. Trait composition creates a different field for each consumer.
// The cell must stay at a stable address across map growth and nested calls.
func (r *run) fieldValue(m *field) *Value {
	s := r.vm.fieldValues[m]
	if s == nil {
		s = r.vm.newFieldState()
		table(&r.vm.fieldValues)[m] = s
		if m.init == nil {
			// Uninitialized static property. Instance properties with no
			// initializer take the allocation-free path in allocate.
			if m.typ != "" {
				s.value = Value{kind: kindUndefined}
			}
			s.ready = true
		}
	}
	if !s.ready {
		r.initialize(m, s)
	}
	return &s.value
}

func (r *run) initialize(m *field, s *fieldState) {
	if s.initializing {
		fail("Error", "circular initializer for %s::%s", m.owner.name, m.name)
	}
	s.initializing = true
	defer func() { s.initializing = false }()
	v := r.invoke(m.init, scope{class: m.owner, called: m.owner}, arguments{}, nil, false)
	if m.typ != "" {
		v = r.coerceField(v, m, true)
	}
	s.value = v.share()
	s.ready = true
}

// A PHP reference is promoted to a separate Value by reference(). Neither
// that Value nor the object or array data itself is pooled here. Only blank
// field cells are reusable, and the same cold charges apply on the next link.
func (vm *VM) newFieldState() *fieldState {
	if vm.cleared != nil && len(vm.cleared.fields) > 0 {
		n := len(vm.cleared.fields)
		s := vm.cleared.fields[n-1]
		vm.cleared.fields[n-1] = nil
		vm.cleared.fields = vm.cleared.fields[:n-1]
		return s
	}
	return new(fieldState)
}

func (vm *VM) resetFields() {
	if vm.cleared == nil {
		vm.fieldValues = nil
		return
	}
	maxFields := 16
	if vm.project != nil {
		maxFields = 256
	}
	if len(vm.fieldValues) > maxFields {
		vm.cleared.fields = nil
		vm.fieldValues = nil
		return
	}
	if len(vm.fieldValues) == 0 {
		return
	}
	if n := len(vm.fieldValues) + len(vm.cleared.fields); cap(vm.cleared.fields) < n {
		free := make([]*fieldState, len(vm.cleared.fields), n)
		copy(free, vm.cleared.fields)
		vm.cleared.fields = free
	}
	for _, s := range vm.fieldValues {
		*s = fieldState{}
		vm.cleared.fields = append(vm.cleared.fields, s)
	}
	clear(vm.fieldValues)
}
