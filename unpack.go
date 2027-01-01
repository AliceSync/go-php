package php

import (
	"slices"
	"strings"
)

func (r *run) finishUnpack(v Value, inputs []Value) Value {
	defer r.releaseInputs(r.holdInputs(inputs))
	return r.prepareUnpack(v)
}

// For f(...$a, ...g()) PHP sends the arguments of $a before running g.
// A value parameter gets its current value. A reference parameter gets
// the original cell, even if g later deletes that offset or replaces $a.
type unpackPlan struct {
	site  *callSite
	index int
}

type unpackSignature struct {
	fn      *function
	builtin string
}

func (f *frame) prepareArguments(v Value, plan unpackPlan) Value {
	r := f.r
	if v.kind != KindArray || plan.site == nil {
		return r.prepareUnpack(v)
	}
	sig := f.unpackSignature(plan.site)
	// A Go binding controls its own writeback with Call.SetArg.
	if sig.fn == nil && sig.builtin == "" {
		return v
	}
	start := 0
	for _, prev := range plan.site.args[:plan.index] {
		r.step(1)
		if prev.spread {
			start += f.slots[prev.src].Len()
		} else {
			start++
		}
	}
	src := v.arr()
	var out Value
	var args, writable *array
	for i, p := range src.items {
		r.step(1)
		ref := sig.byReference(start+i, p.Key)
		if args == nil {
			// A plain array is already a snapshot. Only a reference in
			// the input or the signature requires a new argument table.
			if !ref && p.Value.kind != kindRef {
				continue
			}
			r.entries(len(src.items))
			out = makeArray(len(src.items))
			args = out.arr()
			args.items = args.items[:len(src.items)]
			for j, q := range src.items[:i] {
				if j&255 == 255 {
					r.poll()
				}
				args.items[j] = Pair{q.Key, q.Value.share()}
			}
		}
		value := p.Value.read().share()
		if ref {
			if writable == nil {
				where := &v
				arg := plan.site.args[plan.index]
				if arg.ref != nil && len(arg.ref.path) == 0 && f.slots[arg.ref.base].read() == v {
					where = &f.slots[arg.ref.base]
				}
				writable = r.writable(where)
			}
			value = reference(&writable.items[i].Value)
			writable.id, args.id = r.vm.id, r.vm.id
		}
		args.items[i] = Pair{p.Key, value}
	}
	if args == nil {
		return v
	}
	args.keepKeyHistory(src)
	args.reindex()
	return out
}

func (sig unpackSignature) byReference(pos int, key Value) bool {
	if sig.fn != nil {
		if key.kind == KindString {
			pos = sig.fn.parameterIndex(key.str())
		}
		return uint(pos) < uint(len(sig.fn.params)) && sig.fn.params[pos].ref
	}
	if key.kind == KindString {
		pos = slices.Index(builtinSignatures[sig.builtin].names, key.str())
	}
	switch sig.builtin {
	case "is_callable":
		return pos == 2
	case "str_replace":
		return pos == 3
	case "sort", "rsort", "asort", "arsort", "ksort", "krsort", "natsort", "natcasesort", "usort", "uasort", "uksort":
		return pos == 0
	case "array_multisort":
		return true
	}
	return false
}

// Inspect only available signatures. Resolution that needs a user hook or
// autoload stays with CALL, so preparing a spread never runs the target.
func (f *frame) unpackSignature(site *callSite) unpackSignature {
	r := f.r
	name := site.name
	op := site.op
	var target Value
	if site.target >= 0 {
		target = f.slots[site.target]
	}
	if site.dynamic >= 0 {
		v := f.slots[site.dynamic]
		if v.kind != KindString {
			return unpackSignature{}
		}
		name = v.str()
	}
	if op == "dynamic" {
		if target.kind == KindClosure {
			cl := target.data.(*closure)
			if cl.target.IsNull() {
				return unpackSignature{fn: cl.fn}
			}
			target = cl.target
		}
		switch target.kind {
		case KindString:
			raw := strings.TrimPrefix(target.str(), "\\")
			if c, m, ok := strings.Cut(raw, "::"); ok {
				target, name, op = String(c), m, "::"
			} else {
				op, name = "call", r.callbackKey(raw)
			}
		case KindObject:
			name, op = "__invoke", "->"
		case KindArray:
			obj, _ := target.Lookup(Int(0))
			method, _ := target.Lookup(Int(1))
			if method.kind != KindString {
				return unpackSignature{}
			}
			target, name, op = obj, method.str(), "->"
			if obj.kind == KindString {
				op = "::"
			}
		default:
			return unpackSignature{}
		}
	}
	if op == "call" {
		if site.fallback != "" && r.vm.funcs[name] == nil && r.vm.native[name] == nil {
			name = site.fallback
		}
		if fn := r.vm.funcs[name]; fn != nil {
			return unpackSignature{fn: fn}
		}
		if r.vm.native[name] == nil && builtins[name] != nil {
			return unpackSignature{builtin: name}
		}
		return unpackSignature{}
	}
	if op == "new" {
		name = "__construct"
	}
	name = r.callbackKey(name)
	var method *field
	if target.kind == KindObject {
		method = instanceMethod(target.obj().class, name, f)
	} else if target.kind == KindString && (op == "::" || op == "new") {
		if c := r.classByName(target.str(), f); c != nil {
			method = c.method(name)
		}
	}
	if method != nil && visible(method, f) {
		return unpackSignature{fn: method.method}
	}
	return unpackSignature{}
}
