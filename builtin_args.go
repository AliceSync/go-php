package php

import (
	"maps"
	"slices"
	"strings"
)

// BuiltinNames returns a sorted, caller-owned snapshot of global PHP functions
// provided by the runtime. VM bindings, declarations, methods and syntax are
// excluded. Check this list before registering host functions on upgrade.
func BuiltinNames() []string {
	return slices.Sorted(maps.Keys(builtins))
}

// Fixed positions only. PHP internal variadics reject unknown named
// arguments. Required parameters precede optional ones, separated by '?'.
// Keep the common positional call path free of signature lookup.
type builtinSignature struct {
	names    []string
	required int
	variadic bool
}

var builtinSignatures = func() map[string]builtinSignature {
	m := make(map[string]builtinSignature)
	add := func(names, s string) {
		before, after, _ := strings.Cut(s, "?")
		variadic := strings.HasSuffix(s, "...")
		keys := strings.Fields(strings.TrimSuffix(before+" "+after, "..."))
		sig := builtinSignature{keys, len(strings.Fields(strings.TrimSuffix(before, "..."))), variadic}
		if len(keys) > 4 {
			panic("builtin signature too long")
		}
		for _, name := range strings.Fields(names) {
			m[name] = sig
		}
	}
	add("strlen strtolower strtoupper", "string")
	add("trim ltrim rtrim", "string ? characters")
	add("explode", "separator string ? limit")
	add("implode", "separator ? array")
	add("str_replace", "search replace subject ? count")
	add("mb_strlen", "string ? encoding")
	add("mb_substr", "string start ? length encoding")
	add("substr", "string offset ? length")
	add("strpos", "haystack needle ? offset")
	add("mb_strpos", "haystack needle ? offset encoding")
	add("mb_strtolower mb_strtoupper", "string ? encoding")
	add("str_contains str_starts_with str_ends_with", "haystack needle")
	add("json_encode", "value ? flags depth")
	add("json_decode", "json ? associative depth flags")
	add("json_validate", "json ? depth flags")
	add("json_last_error json_last_error_msg spl_autoload_functions", "")
	add("spl_autoload_register", "? callback throw prepend")
	add("spl_autoload_unregister", "callback")
	add("spl_autoload_call", "class")
	add("spl_autoload", "class ? file_extensions")
	for _, t := range []string{"class", "interface", "trait", "enum"} {
		add(t+"_exists", t+" ? autoload")
	}
	add("count", "value ? mode")
	add("function_exists", "function")
	add("is_null is_bool is_int is_float is_string is_numeric is_object is_array is_scalar is_countable is_iterable get_debug_type gettype strval boolval floatval", "value")
	add("get_class", "? object")
	add("is_callable", "value ? syntax_only callable_name")
	add("intval", "value ? base")
	add("method_exists", "object_or_class method")
	add("property_exists", "object_or_class property")
	add("is_a", "object_or_class class ? allow_string")
	add("sort rsort asort arsort ksort krsort array_unique", "array ? flags")
	add("natcasesort natsort array_is_list array_key_first array_key_last array_values array_sum array_flip", "array")
	add("usort uasort uksort", "array callback")
	add("array_multisort array_diff array_intersect array_replace", "array ? ...")
	add("array_key_exists", "key array")
	add("array_keys", "array ? filter_value strict")
	add("in_array array_search", "needle haystack ? strict")
	add("array_slice", "array offset ? length preserve_keys")
	add("array_merge", "? ...")
	add("array_column", "array column_key ? index_key")
	add("array_map", "callback array ? ...")
	add("array_filter", "array ? callback mode")
	add("array_reduce", "array callback ? initial")
	add("array_reverse", "array ? preserve_keys")
	add("array_combine", "keys values")
	add("array_chunk", "array length ? preserve_keys")
	add("iterator_count", "iterator")
	add("iterator_to_array", "iterator ? preserve_keys")
	add("abs ceil floor", "num")
	add("round", "num ? precision mode")
	add("number_format", "num ? decimals decimal_separator thousands_separator")
	add("intdiv", "num1 num2")
	add("min max", "value ? ...")
	add("sprintf", "format ? ...")
	return m
}()

// A valid named call has at most four fixed positions. Zero means a
// default. Store the source argument number plus one everywhere else.
type builtinOrder struct {
	pos [4]uint8
	n   uint8
}

// Compile and load must not throw on a call in unreachable code. Invalid
// layouts take the ordinary runtime path, after argument evaluation.
func (sig builtinSignature) order(name string, a arguments, n int, report bool) (builtinOrder, bool) {
	var out builtinOrder
	named := false
	for i := 0; i < n; i++ {
		j := i
		if a.named(i) {
			named = true
			key := a.name(i)
			j = slices.Index(sig.names, key)
			if j < 0 {
				if report {
					if sig.variadic {
						fail("ArgumentCountError", "%s does not accept unknown named parameters", name)
					}
					fail("Error", "unknown named parameter $%s", key)
				}
				return out, false
			}
		} else if named {
			if report {
				fail("Error", "positional argument after named argument")
			}
			return out, false
		}
		if j >= len(sig.names) {
			if report {
				fail("ArgumentCountError", "too many arguments to %s", name)
			}
			return out, false
		}
		if out.pos[j] != 0 {
			if report {
				fail("Error", "duplicate argument $%s", sig.names[j])
			}
			return out, false
		}
		out.pos[j] = uint8(i + 1)
		out.n = max(out.n, uint8(j+1))
	}
	for i := 0; i < max(int(out.n), sig.required); i++ {
		if out.pos[i] == 0 && (i < sig.required || name == "array_keys" && i == 1) {
			if report {
				fail("ArgumentCountError", "missing argument $%s", sig.names[i])
			}
			return out, false
		}
	}
	return out, true
}

func (sig builtinSignature) defaultAt(i int) Value {
	switch sig.names[i] {
	case "offset", "flags", "precision", "decimals":
		return Int(0)
	case "depth":
		return Int(512)
	case "throw":
		return Bool(true)
	case "syntax_only":
		return Bool(false)
	}
	return Null()
}

// Dynamic calls and unpacking still resolve names at runtime. Never
// modify the program's metadata or the caller's borrowed registers.
func (r *run) namedBuiltin(name string, a arguments) Value {
	sig, ok := builtinSignatures[name]
	if !ok || builtins[name] == nil {
		fail("Error", "named arguments require a PHP function")
	}
	order, _ := sig.order(name, a, len(a.values), true)
	args := arguments{values: make([]Value, order.n), caller: a.caller}
	for i, p := range order.pos[:order.n] {
		if p == 0 {
			args.values[i] = sig.defaultAt(i)
			continue
		}
		j := int(p) - 1
		args.values[i] = a.values[j]
		if j < len(a.meta) && (a.meta[j].ref != nil || a.meta[j].iterator) {
			if args.meta == nil {
				args.meta = make([]callArg, order.n)
			}
			args.meta[i].ref = a.meta[j].ref
			args.meta[i].src = a.meta[j].src
			args.meta[i].iterator = a.meta[j].iterator
		}
	}
	return builtins[name](r, name, args)
}

// A plan contains only argument register numbers, immutable writeback
// paths and scalar defaults. Rebuild it from verified code on load.
type builtinWindow struct {
	args     []callArg
	defaults [4]Value
}

func (fn *function) planBuiltin(s *callSite) {
	if s.op != "call" || s.dynamic >= 0 || s.firstClass {
		return
	}
	name := s.name
	if s.fallback != "" {
		name = s.fallback
	}
	b := builtins[name]
	if b == nil {
		return
	}
	named := false
	for _, p := range s.args {
		if p.spread {
			return
		}
		named = named || p.named()
	}
	if named {
		if fn.generator || len(s.args) > 4 || fn.size > 4092 {
			return
		}
		sig := builtinSignatures[name]
		order, ok := sig.order(name, arguments{meta: s.args}, len(s.args), false)
		if !ok {
			return
		}
		w := &builtinWindow{args: make([]callArg, order.n)}
		for i, p := range order.pos[:order.n] {
			if p == 0 {
				w.args[i].src = -1
				w.defaults[i] = sig.defaultAt(i)
			} else {
				from := s.args[p-1]
				w.args[i] = callArg{src: from.src, ref: from.ref}
			}
		}
		s.window = w
		fn.argWidth = max(fn.argWidth, order.n)
	}
	s.builtin = b
}
