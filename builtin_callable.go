package php

import (
	"strconv"
	"strings"
)

// Derive the lexical name on demand, without keeping an enclosing frame
// or its bytecode alive. A site inside a trait needs the lexical class,
// even when invoked on an instance of a different class.
type closureLocation struct {
	name, class string
	line        int
	parent      *closureLocation
}

func (fn *function) closureLocation() *closureLocation {
	if fn.location == nil {
		fn.location = &closureLocation{name: fn.name, line: fn.line}
	}
	return fn.location
}

func (r *run) writeClosureName(b *strings.Builder, loc *closureLocation, file string) {
	if loc == nil || loc.name == "{main}" || loc.name == "{initializer}" {
		r.writeText(b, file)
		return
	}
	if loc.name != "" {
		if loc.class != "" {
			r.writeText(b, loc.class)
			r.writeText(b, "::")
		}
		r.writeText(b, loc.name)
		r.writeText(b, "()")
		return
	}
	// Bounded by compiler nesting or the image reader's depth limit.
	r.step(1)
	r.writeText(b, "{closure:")
	r.writeClosureName(b, loc.parent, file)
	r.writeText(b, ":"+strconv.Itoa(loc.line)+"}")
}

func (r *run) closureName(cl *closure) string {
	v := cl.target
	if v.IsNull() {
		var out strings.Builder
		r.writeClosureName(&out, cl.fn.location, cl.fn.file)
		return out.String()
	}
	var receiver Value
	var raw string
	switch v.kind {
	case KindString:
		name := strings.TrimPrefix(v.str(), "\\")
		class, m, method := strings.Cut(name, "::")
		if !method {
			key := r.callbackKey(name)
			if fn := r.vm.funcs[key]; fn != nil {
				return fn.name
			}
			return key
		}
		receiver, raw = String(class), m
	case KindArray:
		receiver, _ = v.Lookup(Int(0))
		m, _ := v.Lookup(Int(1))
		if m.kind != KindString {
			return "Closure::__invoke"
		}
		raw = m.str()
	case KindObject:
		receiver, raw = v, "__invoke"
	default:
		return "Closure::__invoke"
	}
	key := r.callbackKey(raw)
	var c *class
	if receiver.kind == KindObject {
		c = receiver.obj().class
	} else if receiver.kind == KindString {
		c = r.vm.classNamed(r.callbackKey(strings.TrimPrefix(receiver.str(), "\\")))
	}
	if c == nil {
		return "Closure::__invoke"
	}
	owner := c.name
	bound := &frame{scope: cl.scope}
	if m := instanceMethod(c, key, bound); m != nil && visible(m, bound) {
		owner, raw = m.owner.name, m.name
	} else if c.throwable && throwableMethodName(key) {
		owner = "Exception"
		if c.derives(builtinClasses["error"]) {
			owner = "Error"
		}
		raw = internalMethodName(key)
	} else if c.enumMethod(key) || c.kind == "generator" && generatorMethodName(key) {
		raw = internalMethodName(key)
	}
	r.alloc(len(owner) + len(raw) + 2)
	return owner + "::" + raw
}

func internalMethodName(key string) string {
	switch key {
	case "__tostring":
		return "__toString"
	case "getmessage":
		return "getMessage"
	case "getcode":
		return "getCode"
	case "getfile":
		return "getFile"
	case "getline":
		return "getLine"
	case "getprevious":
		return "getPrevious"
	case "gettrace":
		return "getTrace"
	case "gettraceasstring":
		return "getTraceAsString"
	case "tryfrom":
		return "tryFrom"
	case "getreturn":
		return "getReturn"
	}
	return key
}
