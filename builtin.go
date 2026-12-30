package php

import (
	"math"
	"strings"
)

var builtinConstants = map[string]Value{
	"COUNT_NORMAL": Int(0), "COUNT_RECURSIVE": Int(1), "ARRAY_FILTER_USE_BOTH": Int(1), "ARRAY_FILTER_USE_KEY": Int(2),
	"SORT_ASC": Int(4), "SORT_DESC": Int(3), "SORT_REGULAR": Int(0), "SORT_NUMERIC": Int(1), "SORT_STRING": Int(2), "SORT_LOCALE_STRING": Int(5), "SORT_NATURAL": Int(6), "SORT_FLAG_CASE": Int(8),
	"PHP_INT_MIN": Int(math.MinInt64), "PHP_INT_MAX": Int(math.MaxInt64), "PHP_INT_SIZE": Int(8),
	"PHP_FLOAT_MAX": Float(math.MaxFloat64), "PHP_EOL": String("\n"), "INF": Float(math.Inf(1)), "NAN": Float(math.NaN()),
}

type builtin func(*run, string, arguments) Value

var builtins = map[string]builtin{}

func init() {
	builtins["array_multisort"] = multiSort
	for _, name := range strings.Fields("sort rsort asort arsort ksort krsort natsort natcasesort usort uasort uksort") {
		builtins[name] = sortArray
	}
	for _, name := range strings.Fields("count gettype get_debug_type get_class is_array is_null is_bool is_int is_float is_string is_numeric is_object is_callable function_exists array_keys array_values array_is_list array_key_exists in_array array_search is_scalar is_iterable is_countable intval floatval boolval strval") {
		builtins[name] = basic
	}
}
func arity(name string, a arguments, lo, hi int) {
	if n := len(a.values); n < lo || n > hi {
		fail("ArgumentCountError", "%s expects %d..%d arguments, got %d", name, lo, hi, n)
	}
}
func basic(r *run, name string, a arguments) Value {
	switch name {
	case "in_array", "array_search":
		arity(name, a, 2, 3)
	case "count", "intval":
		arity(name, a, 1, 2)
	case "array_keys", "is_callable":
		arity(name, a, 1, 3)
	case "get_class":
		arity(name, a, 0, 1)
		if len(a.values) == 0 {
			if a.caller == nil || a.caller.class == nil {
				fail("Error", "get_class() outside of a class")
			}
			return String(a.caller.class.name)
		}
	case "array_key_exists":
		arity(name, a, 2, 2)
	default:
		arity(name, a, 1, 1)
	}
	v := a.values[0]
	switch name {
	case "intval":
		base := r.intArg(a, 1, 10)
		r.stringWork(v)
		if base != 10 && v.kind == KindString {
			return Int(r.parseBaseInt(v.str(), base))
		}
		return Int(v.Int())
	case "floatval":
		return Float(v.Float())
	case "boolval":
		return Bool(v.Bool())
	case "strval":
		return String(r.text(v))
	case "gettype":
		return String([]string{"NULL", "boolean", "integer", "double", "string", "array", "object", "object"}[v.kind])
	case "get_debug_type":
		if v.kind >= KindObject {
			return String(v.ClassName())
		}
		return String(v.kind.String())
	case "get_class":
		if v.kind < KindObject {
			fail("TypeError", "expected object")
		}
		return String(v.ClassName())
	case "is_scalar":
		return Bool(v.kind >= KindBool && v.kind <= KindString)
	case "is_countable":
		return Bool(v.kind == KindArray || implements(v, "countable"))
	case "is_iterable":
		return Bool(v.kind == KindArray || implements(v, "traversable"))
	case "is_array":
		return Bool(v.kind == KindArray)
	case "is_null":
		return Bool(v.IsNull())
	case "is_bool":
		return Bool(v.kind == KindBool)
	case "is_int":
		return Bool(v.kind == KindInt)
	case "is_float":
		return Bool(v.kind == KindFloat)
	case "is_string":
		return Bool(v.kind == KindString)
	case "is_object":
		return Bool(v.kind >= KindObject)
	case "is_callable":
		if len(a.values) == 1 {
			return Bool(r.callable(v))
		}
		return r.isCallable(a)
	case "function_exists":
		return Bool(r.functionExists(strings.TrimPrefix(r.stringArg(a, 0), "\\")))
	case "is_numeric":
		r.stringWork(v)
		if v.kind == KindString {
			_, ok := numeric(v.str(), false)
			return Bool(ok)
		}
		return Bool(v.kind == KindInt || v.kind == KindFloat)
	case "count":
		mode := r.intArg(a, 1, 0)
		if mode != 0 && mode != 1 {
			fail("ValueError", "count(): invalid mode")
		}
		return r.countValue(v, mode != 0, a.caller)
	case "array_key_exists", "in_array", "array_search":
		arr := a.values[1]
		if arr.kind != KindArray {
			fail("TypeError", "second argument must be array")
		}
		if name == "array_key_exists" {
			_, ok := arr.arr().find(mustKey(v))
			return Bool(ok)
		}
		strict := len(a.values) > 2 && r.boolArg(a, 2)
		for _, p := range arr.arr().items {
			r.step(1)
			if r.compare(v, p.Value.read(), strict, 0) == 0 {
				if name == "array_search" {
					return p.Key
				}
				return Bool(true)
			}
		}
		return Bool(false)
	}
	if v.kind != KindArray {
		fail("TypeError", "%s requires an array", name)
	}
	switch name {
	case "array_keys":
		if len(a.values) > 1 {
			strict := len(a.values) > 2 && r.boolArg(a, 2)
			r.entries(0)
			dst := makeArray(0)
			for _, p := range v.arr().items {
				r.step(1)
				if r.compare(p.Value.read(), a.values[1], strict, 0) == 0 {
					r.newEntry(dst.arr())
					dst.arr().append(p.Key)
				}
			}
			return dst
		}
	case "array_is_list":
		return Bool(v.arr().packed())
	}
	r.entries(v.Len())
	r.step(int64(v.Len()))
	// PHP keeps packed array_values() on the same copy-on-write storage
	// during a live reference traversal. A later separation observes
	// which element is still borrowed then. Unpacking always copies now.
	if a := v.arr(); name == "array_values" && a.byRef && a.packed() && a.next == int64(len(a.items)) {
		return v.share()
	}
	result := makeList(v.Len())
	dst := result.arr()
	for i := range v.arr().items {
		if i&1023 == 1023 {
			r.poll()
		}
		p := &v.arr().items[i]
		elem := p.Key
		if name != "array_keys" {
			elem = p.Value.copyMember()
			if elem.kind == kindRef {
				dst.id = r.vm.id
			}
		}
		dst.items[i] = Pair{Int(int64(i)), elem}
	}
	return result
}
