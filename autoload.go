package php

import (
	"fmt"
	"strings"
)

// RequireOnce executes a canonical path in the VM's module set or virtual
// filesystem. It shares the active budget and global scope. It is suitable
// for a Go function registered with spl_autoload_register.
func (c *Call) RequireOnce(name string) (Value, error) {
	return c.capture(func(r *run) Value {
		if !validFile(name) {
			fail("Error", "invalid virtual module name")
		}
		return r.load(nil, name, true)
	})
}

// PSR4 maps namespace prefixes to canonical virtual directories. The
// prefix includes the final backslash. Use "" for a fallback prefix and
// "." for the virtual root. Registration makes a private copy of the map.
func PSR4(prefixes map[string]string) (Option, error) {
	m := make(map[string]string, len(prefixes))
	for prefix, dir := range prefixes {
		if prefix != "" && (!strings.HasSuffix(prefix, "\\") || !qualifiedName(strings.TrimSuffix(prefix, "\\"))) {
			return nil, fmt.Errorf("invalid namespace prefix %q", prefix)
		}
		if dir != "." && !validFile(dir) {
			return nil, fmt.Errorf("invalid virtual directory %q", dir)
		}
		if dir == "." {
			dir = ""
		} else {
			dir += "/"
		}
		m[prefix] = dir
	}
	return func(vm *VM) { vm.prefixes = m }, nil
}

func init() {
	for _, name := range strings.Fields("spl_autoload_register spl_autoload_unregister spl_autoload_functions spl_autoload_call spl_autoload class_exists interface_exists trait_exists enum_exists") {
		builtins[name] = autoloadBuiltin
	}
}

// A queue published to the current traversal is immutable. A callback may
// register/unregister loaders without disturbing an in-flight lookup.
func sameLoader(x, y Value) bool {
	if x.kind == KindArray && x.Len() == 2 {
		a, _ := x.Lookup(Int(0))
		b, _ := x.Lookup(Int(1))
		if a.kind == KindString && b.kind == KindString {
			x = String(a.str() + "::" + b.str())
		}
	}
	if y.kind == KindArray && y.Len() == 2 {
		a, _ := y.Lookup(Int(0))
		b, _ := y.Lookup(Int(1))
		if a.kind == KindString && b.kind == KindString {
			y = String(a.str() + "::" + b.str())
		}
	}
	if x.kind != y.kind {
		return false
	}
	switch x.kind {
	case KindString:
		return lower(strings.TrimPrefix(x.str(), "\\")) == lower(strings.TrimPrefix(y.str(), "\\"))
	case KindArray:
		a, _ := x.Lookup(Int(0))
		b, _ := x.Lookup(Int(1))
		c, _ := y.Lookup(Int(0))
		d, _ := y.Lookup(Int(1))
		return a == c && b.kind == KindString && d.kind == KindString && lower(b.str()) == lower(d.str())
	}
	return x == y
}

func autoloadBuiltin(r *run, name string, a arguments) Value {
	s := a.values
	vm := r.vm
	switch name {
	case "spl_autoload_functions":
		arity(name, a, 0, 0)
		r.entries(len(vm.loaders))
		return List(vm.loaders...)
	case "spl_autoload_register", "spl_autoload_unregister":
		reg := name == "spl_autoload_register"
		cb := String("spl_autoload")
		if reg {
			arity(name, a, 0, 3)
		} else {
			arity(name, a, 1, 1)
		}
		if len(s) > 0 && (!reg || !s[0].IsNull()) {
			cb = s[0]
		}
		if !r.callable(cb) || cb.kind == KindObject && cb.obj().class.method("__invoke").access != "public" {
			fail("TypeError", "%s expects a callable", name)
		}
		// Freeze method arrays. A reference cell in the caller's array
		// must not change the target of an already validated callback.
		if cb.kind == KindArray {
			obj, _ := cb.Lookup(Int(0))
			method, _ := cb.Lookup(Int(1))
			if obj.kind == KindObject {
				field := obj.obj().class.method(lower(method.str()))
				if field != nil && field.access != "public" {
					fail("TypeError", "autoload method must be public")
				}
			}
			r.entries(2)
			cb = List(obj, method)
		}
		index := -1
		for i, v := range vm.loaders {
			r.step(1)
			if sameLoader(v, cb) {
				index = i
				break
			}
		}
		if !reg {
			if index < 0 {
				return Bool(false)
			}
			r.entries(len(vm.loaders) - 1)
			out := make([]Value, 0, len(vm.loaders)-1)
			out = append(out, vm.loaders[:index]...)
			vm.loaders = append(out, vm.loaders[index+1:]...)
			return Bool(true)
		}
		if index >= 0 {
			return Bool(true)
		}
		r.entries(len(vm.loaders) + 1)
		queue := make([]Value, len(vm.loaders)+1)
		if len(s) > 2 && s[2].Bool() {
			queue[0] = cb
			copy(queue[1:], vm.loaders)
		} else {
			copy(queue, vm.loaders)
			queue[len(vm.loaders)] = cb
		}
		vm.loaders = queue
		return Bool(true)
	case "spl_autoload_call":
		arity(name, a, 1, 1)
	default:
		arity(name, a, 1, 2)
	}
	if s[0].kind != KindString {
		fail("TypeError", "%s expects a class name", name)
	}
	raw := strings.TrimPrefix(s[0].str(), "\\")
	if len(raw) > 4096 || !qualifiedName(raw) {
		if strings.HasPrefix(name, "spl_") {
			return Null()
		}
		return Bool(false)
	}
	key := lower(raw)
	if name == "spl_autoload" {
		extensions := ".inc,.php"
		if len(s) > 1 && !s[1].IsNull() {
			if s[1].kind != KindString {
				fail("TypeError", "expected a comma-separated list of extensions")
			}
			extensions = s[1].str()
		}
		// Extensions are suffixes, not paths. Validate the entire list before
		// opening the first candidate, including for already loaded classes.
		if len(extensions) > 4096 || strings.ContainsAny(extensions, "/\\:\x00") {
			fail("ValueError", "invalid autoload extensions")
		}
		if vm.classNamed(key) == nil {
			path := strings.ReplaceAll(key, "\\", "/")
			for {
				ext, rest, more := strings.Cut(extensions, ",")
				if ext != "" {
					r.step(1)
					r.alloc(len(path) + len(ext))
					r.loadModule(nil, path+ext, true, true)
					if vm.classNamed(key) != nil {
						break
					}
				}
				if !more {
					break
				}
				extensions = rest
			}
		}
		return Null()
	}
	cl := vm.classNamed(key)
	if name == "spl_autoload_call" || cl == nil && key != "throwable" && key != "closure" && (len(s) < 2 || s[1].Bool()) {
		cl = r.autoload(raw, key)
	}
	switch name {
	case "spl_autoload_call":
		return Null()
	case "interface_exists":
		return Bool(key == "throwable" || cl != nil && cl.kind == "interface")
	case "trait_exists":
		return Bool(cl != nil && cl.kind == "trait")
	case "enum_exists":
		return Bool(cl != nil && cl.kind == "enum")
	default:
		return Bool(key == "closure" || cl != nil && cl.kind != "trait" && cl.kind != "interface")
	}
}

func (vm *VM) autoEnabled() bool {
	return vm.project != nil || len(vm.loaders) != 0 || len(vm.prefixes) != 0
}

func (r *run) autoload(raw, key string) *class {
	vm := r.vm
	if !vm.autoEnabled() || r.loading[key] || len(raw) > 4096 || !qualifiedName(raw) {
		return nil
	}
	r.checkDepth()
	r.step(1)
	r.poll()
	r.enter()
	table(&r.loading)[key] = true
	defer func() { delete(r.loading, key); r.depth-- }()
	if len(vm.loaders) > 0 {
		r.alloc(32 + len(raw))
		arg := []Value{String(raw)}
		for _, cb := range vm.loaders {
			r.step(1)
			r.callValue(cb, arguments{values: arg}, nil)
			if t := vm.classNamed(key); t != nil || key == "throwable" || key == "closure" {
				return t
			}
		}
	}
	if key == "throwable" || key == "closure" {
		return nil
	}
	if t := vm.classNamed(key); t != nil {
		return t
	}
	if vm.project != nil {
		if file, ok := vm.project.classes[key]; ok {
			r.load(nil, file, true)
			if t := vm.classNamed(key); t != nil {
				return t
			}
		}
	}
	if len(vm.prefixes) > 0 {
		// Probe the most specific prefix first, then its parents.
		for end := strings.LastIndexByte(raw, '\\') + 1; ; {
			if base, ok := vm.prefixes[raw[:end]]; ok {
				r.step(1)
				r.alloc(len(base) + len(raw) - end + 4)
				path := base + strings.ReplaceAll(raw[end:], "\\", "/") + ".php"
				r.loadModule(nil, path, true, true)
				if t := vm.classNamed(key); t != nil {
					return t
				}
			}
			if end == 0 {
				break
			}
			end = strings.LastIndexByte(raw[:end-1], '\\') + 1
		}
	}
	return nil
}

// These builtins accept PHP's named forms, including prepend: true and
// autoload: false. The general host-function ABI stays positional.
func autoloadNamed(name string, a arguments) arguments {
	var keys []string
	values := []Value{Null(), Bool(true), Bool(false)}
	switch name {
	case "spl_autoload_register":
		keys = []string{"callback", "throw", "prepend"}
	case "spl_autoload_unregister":
		keys = []string{"callback"}
	case "spl_autoload_call":
		keys = []string{"class"}
	case "spl_autoload":
		keys = []string{"class", "file_extensions"}
	case "class_exists", "interface_exists", "trait_exists", "enum_exists":
		keys = []string{strings.TrimSuffix(name, "_exists"), "autoload"}
	default:
		fail("Error", "named arguments require a PHP function")
	}
	var used [3]bool
	count := 0
	named := false
	for i, v := range a.values {
		j := i
		if i < len(a.meta) && a.meta[i].name != "" {
			named = true
			key := a.meta[i].name
			for j = 0; j < len(keys) && keys[j] != key; j++ {
			}
			if j == len(keys) {
				fail("Error", "unknown named parameter $%s", key)
			}
		} else if named {
			fail("Error", "positional argument after named argument")
		}
		if j >= len(keys) {
			fail("ArgumentCountError", "too many arguments to %s", name)
		}
		if used[j] {
			fail("Error", "duplicate argument $%s", keys[j])
		}
		used[j] = true
		values[j] = v
		count = max(count, j+1)
	}
	if !used[0] && name != "spl_autoload_register" {
		fail("ArgumentCountError", "missing argument $%s", keys[0])
	}
	return arguments{values: values[:count], caller: a.caller}
}
