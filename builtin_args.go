package php

import "strings"

// PHP's named arguments are case sensitive. Only the documented builtins
// use this binder. Go callbacks continue to have a positional ABI.
func (r *run) namedBuiltin(name string, a arguments) Value {
	// Invoke the known handler directly. Keeping the reordered arguments
	// in this call's stack frame also protects it across nested PHP calls.
	const (
		textArgs = iota
		jsonArgs
		autoloadArgs
		existsArgs
	)
	kind := textArgs
	var keys []string
	var values [4]Value
	required := 1
	switch name {
	case "strlen", "strtolower", "strtoupper":
		keys = []string{"string"}
	case "function_exists":
		kind = existsArgs
		keys = []string{"function"}
	case "mb_strlen":
		keys = []string{"string", "encoding"}
	case "mb_substr":
		keys = []string{"string", "start", "length", "encoding"}
		required = 2
	case "substr":
		keys = []string{"string", "offset", "length"}
		required = 2
	case "strpos":
		keys = []string{"haystack", "needle", "offset"}
		required = 2
	case "str_contains", "str_starts_with", "str_ends_with":
		keys = []string{"haystack", "needle"}
		required = 2
	case "json_encode":
		kind = jsonArgs
		keys = []string{"value", "flags", "depth"}
		values[1] = Int(0)
	case "json_decode":
		kind = jsonArgs
		keys = []string{"json", "associative", "depth", "flags"}
		values[2] = Int(512)
	case "json_validate":
		kind = jsonArgs
		keys = []string{"json", "depth", "flags"}
		values[1] = Int(512)
	case "spl_autoload_register":
		kind = autoloadArgs
		required = 0
		values[1], values[2] = Bool(true), Bool(false)
		keys = []string{"callback", "throw", "prepend"}
	case "spl_autoload_unregister":
		kind = autoloadArgs
		keys = []string{"callback"}
	case "spl_autoload_call":
		kind = autoloadArgs
		keys = []string{"class"}
	case "spl_autoload":
		kind = autoloadArgs
		keys = []string{"class", "file_extensions"}
	case "class_exists", "interface_exists", "trait_exists", "enum_exists":
		kind = autoloadArgs
		values[1] = Bool(true)
		keys = []string{strings.TrimSuffix(name, "_exists"), "autoload"}
	default:
		fail("Error", "named arguments require a PHP function")
	}
	var used [4]bool
	count := 0
	named := false
	for i, v := range a.values {
		j := i
		if a.named(i) {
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
	for i := 0; i < required; i++ {
		if !used[i] {
			fail("ArgumentCountError", "missing argument $%s", keys[i])
		}
	}
	args := arguments{values: values[:count], caller: a.caller}
	switch kind {
	case jsonArgs:
		return jsonBuiltin(r, name, args)
	case autoloadArgs:
		return autoloadBuiltin(r, name, args)
	case existsArgs:
		return basic(r, name, args)
	default:
		return stringBuiltin(r, name, args)
	}
}
