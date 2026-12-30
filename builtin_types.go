package php

import (
	"math"
	"strings"
)

// The decimal form uses PHP's numeric-string conversion. Other bases use
// the initial run of valid digits, without separators or exponents.
func (r *run) parseBaseInt(s string, base int64) int64 {
	if base != 0 && (base < 2 || base > 36) {
		return 0
	}
	const spaces = " \t\r\n\v\f"
	for len(s) > stringWindow && len(strings.TrimLeft(s[:stringWindow], spaces)) == 0 {
		s = s[stringWindow:]
		r.poll()
	}
	s = strings.TrimLeft(s, spaces)
	neg := len(s) > 0 && s[0] == '-'
	if neg || len(s) > 0 && s[0] == '+' {
		s = s[1:]
	}
	if len(s) > 1 && s[0] == '0' {
		switch {
		case (base == 0 || base == 16) && (s[1] == 'x' || s[1] == 'X'):
			base = 16
			s = s[2:]
		case (base == 0 || base == 2) && (s[1] == 'b' || s[1] == 'B'):
			base = 2
			s = s[2:]
		case base == 0:
			base = 8
		}
	}
	if base == 0 {
		base = 10
	}
	var value uint64
	upper := uint64(math.MaxInt64) + uint64(asInt(neg))
	for i := 0; i < len(s); i++ {
		if i&32767 == 32767 {
			r.poll()
		}
		c := s[i]
		var n uint64
		if digit(c) {
			n = uint64(c - '0')
		} else if c|32 >= 'a' && c|32 <= 'z' {
			n = uint64(c|32-'a') + 10
		} else {
			break
		}
		if n >= uint64(base) {
			break
		}
		if value > (upper-n)/uint64(base) {
			value = upper
			break
		}
		value = value*uint64(base) + n
	}
	if neg {
		return -int64(value)
	}
	return int64(value)
}

func implements(v Value, iface string) bool {
	return v.kind == KindObject && v.obj().class.derives(builtinClasses[iface])
}

func (r *run) countValue(v Value, recursive bool, f *frame) Value {
	if v.kind == KindArray {
		if !recursive {
			return Int(int64(v.Len()))
		}
		return Int(r.recursiveCount(v.arr(), nil))
	}
	if !implements(v, "countable") {
		fail("TypeError", "count expects an array or Countable")
	}
	return Int(r.callMethod(v, "count", arguments{}, f).Int())
}

// Track the active path only. Siblings can contain the very same array.
type countPath struct {
	a      *array
	parent *countPath
}

func (r *run) recursiveCount(arr *array, path *countPath) int64 {
	for n := path; n != nil; n = n.parent {
		if n.a == arr {
			r.diagnose(DiagnosticCountRecursion)
			return 0
		}
	}
	r.checkDepth()
	r.enter()
	defer func() { r.depth-- }()
	n := int64(len(arr.items))
	p := countPath{arr, path}
	for i := range arr.items {
		r.step(1)
		v := arr.items[i].Value.read()
		if v.kind == KindArray {
			n += r.recursiveCount(v.arr(), &p)
		}
	}
	return n
}

func (r *run) isCallable(a arguments) Value {
	v := a.values[0]
	syntax := r.boolArg(a, 1)
	write := len(a.values) == 3
	var display string
	var valid bool
	switch v.kind {
	case KindString:
		valid = true
		display = v.str()
	case KindClosure:
		valid = true
		if write {
			display = r.closureName(v.data.(*closure))
		}
	case KindObject:
		valid = r.callable(v)
		if write {
			r.alloc(len(v.ClassName()) + 10)
			display = v.ClassName() + "::__invoke"
		}
	case KindArray:
		display = "Array"
		if v.Len() == 2 {
			x, _ := v.Lookup(Int(0))
			m, _ := v.Lookup(Int(1))
			if m.kind == KindString && (x.kind == KindString || x.kind == KindObject || x.kind == KindClosure) {
				valid = true
				if write {
					s := x.ClassName()
					if x.kind == KindString {
						s = x.str()
					}
					r.alloc(len(s) + 2 + m.Len())
					display = s + "::" + m.str()
				}
			}
		}
	default:
		if write {
			display = v.String()
		}
	}
	if valid && !syntax && v.kind != KindObject {
		valid = r.callable(v)
	}
	if write {
		a.writeResult(r.outputRef(a, 2), String(display))
	}
	return Bool(valid)
}

func init() {
	for _, name := range []string{"method_exists", "property_exists", "is_a"} {
		builtins[name] = objectQuery
	}
}

func objectQuery(r *run, name string, a arguments) Value {
	arity(name, a, 2, 2+asInt(name == "is_a"))
	v := a.values[0]
	target := r.stringArg(a, 1)
	r.byteWork(len(target))
	var c *class
	if name == "is_a" {
		target = strings.TrimPrefix(target, "\\")
		if len(target) > 4096 {
			if len(a.values) == 3 {
				r.boolArg(a, 2)
			}
			return Bool(false)
		}
		allow := len(a.values) == 3 && r.boolArg(a, 2)
		if v.kind == KindClosure {
			return Bool(nameIs(target, "closure"))
		}
		if v.kind != KindObject && (v.kind != KindString || !allow) {
			return Bool(false)
		}
	}
	switch v.kind {
	case KindObject:
		c = v.obj().class
	case KindClosure:
		return Bool(name == "method_exists" && nameIs(target, "__invoke"))
	case KindString:
		raw := strings.TrimPrefix(v.str(), "\\")
		if len(raw) > 4096 {
			return Bool(false)
		}
		key := lower(raw)
		if key == "throwable" || key == "closure" {
			if name == "is_a" {
				return Bool(nameIs(target, key) || key == "throwable" && nameIs(target, "stringable"))
			}
			if name != "method_exists" || len(target) > 4096 {
				return Bool(false)
			}
			if key == "closure" {
				return Bool(nameIs(target, "__invoke"))
			}
			return Bool(!nameIs(target, "__construct") && throwableMethodName(lower(target)))
		}
		c = r.vm.classNamed(key)
		if c == nil {
			c = r.autoload(raw, key)
		}
	default:
		fail("TypeError", "%s expects an object or class name", name)
	}
	if c == nil {
		return Bool(false)
	}
	switch name {
	case "is_a":
		if nameIs(target, "throwable") {
			return Bool(c.throwable)
		}
		return Bool(c.derives(r.vm.classNamed(lower(target))))
	case "method_exists":
		if len(target) > 4096 {
			return Bool(false)
		}
		key := lower(target)
		if c == builtinClasses["unitenum"] && key == "cases" || c == builtinClasses["backedenum"] && (key == "cases" || key == "from" || key == "tryfrom") {
			return Bool(true)
		}
		if c.kind == "generator" && generatorMethodName(key) || c.enumMethod(key) || c.throwable && throwableMethodName(key) {
			return Bool(true)
		}
		m := c.method(key)
		return Bool(m != nil && (v.kind == KindObject || m.owner == c || m.access != "private") || c.requirements[key] != nil)
	default:
		if c.kind == "enum" && (target == "name" || target == "value" && c.enum != nil && c.enum.backing != "") {
			return Bool(true)
		}
		// Throwable metadata lives outside dynamic object slots. Existence
		// checks must not expose exception contents or host causes.
		if c.throwable {
			switch target {
			case "message", "code", "file", "line":
				return Bool(true)
			case "previous", "trace", "string":
				if c.parent == nil {
					return Bool(true)
				}
			}
		}
		if p := c.lookup(target, false); p != nil && (p.owner == c || p.access != "private") {
			return Bool(true)
		}
		return Bool(v.kind == KindObject && v.obj().slot(target) != nil)
	}
}
