package php

import (
	"math"
	"math/bits"
	"strings"
	"unicode/utf8"
)

// Match PHP's flag values, including the two decode-only aliases.
const (
	jsonHexTag = 1 << iota
	jsonHexAmp
	jsonHexApos
	jsonHexQuot
	jsonForceObject
	jsonNumericCheck
	jsonUnescapedSlashes
	jsonPretty
	jsonUnescapedUnicode
	jsonPartial
	jsonKeepFraction
	jsonUnescapedLines
)
const (
	jsonObjectAsArray  = 1
	jsonBigIntAsString = 2
	jsonIgnoreUTF8     = 1 << 20
	jsonSubstituteUTF8 = 1 << 21
	jsonThrow          = 1 << 22
	// Bound the Go traversal stack independently of the caller's depth.
	// This includes outer JSON operations suspended inside jsonSerialize.
	maxJSONNesting = 1024
)

type jsonCode uint8

const (
	jsonOK jsonCode = iota
	jsonDepthError
	jsonMismatch
	jsonControl
	jsonSyntax
	jsonUTF8
	jsonRecursion
	jsonNonFinite
	jsonUnsupported
	jsonProperty
	jsonUTF16
	jsonNonBacked
)

var jsonMessages = [...]string{
	jsonOK:          "No error",
	jsonDepthError:  "Maximum stack depth exceeded",
	jsonMismatch:    "State mismatch (invalid or malformed JSON)",
	jsonControl:     "Control character error, possibly incorrectly encoded",
	jsonSyntax:      "Syntax error",
	jsonUTF8:        "Malformed UTF-8 characters, possibly incorrectly encoded",
	jsonRecursion:   "Recursion detected",
	jsonNonFinite:   "Inf and NaN cannot be JSON encoded",
	jsonUnsupported: "Type is not supported",
	jsonProperty:    "The decoded property name is invalid",
	jsonUTF16:       "Single unpaired UTF-16 surrogate in unicode escape",
	jsonNonBacked:   "Non-backed enums have no default serialization",
}

func init() {
	for _, name := range strings.Fields("json_encode json_decode json_validate json_last_error json_last_error_msg") {
		builtins[name] = jsonBuiltin
	}
	for name, n := range map[string]int64{
		"JSON_HEX_TAG": jsonHexTag, "JSON_HEX_AMP": jsonHexAmp, "JSON_HEX_APOS": jsonHexApos, "JSON_HEX_QUOT": jsonHexQuot,
		"JSON_FORCE_OBJECT": jsonForceObject, "JSON_NUMERIC_CHECK": jsonNumericCheck, "JSON_UNESCAPED_SLASHES": jsonUnescapedSlashes,
		"JSON_PRETTY_PRINT": jsonPretty, "JSON_UNESCAPED_UNICODE": jsonUnescapedUnicode, "JSON_PARTIAL_OUTPUT_ON_ERROR": jsonPartial,
		"JSON_PRESERVE_ZERO_FRACTION": jsonKeepFraction, "JSON_UNESCAPED_LINE_TERMINATORS": jsonUnescapedLines,
		"JSON_OBJECT_AS_ARRAY": jsonObjectAsArray, "JSON_BIGINT_AS_STRING": jsonBigIntAsString, "JSON_INVALID_UTF8_IGNORE": jsonIgnoreUTF8,
		"JSON_INVALID_UTF8_SUBSTITUTE": jsonSubstituteUTF8, "JSON_THROW_ON_ERROR": jsonThrow,
	} {
		builtinConstants[name] = Int(n)
	}
	for i, key := range strings.Fields("NONE DEPTH STATE_MISMATCH CTRL_CHAR SYNTAX UTF8 RECURSION INF_OR_NAN UNSUPPORTED_TYPE INVALID_PROPERTY_NAME UTF16 NON_BACKED_ENUM") {
		builtinConstants["JSON_ERROR_"+key] = Int(int64(i))
	}
}

func jsonBuiltin(r *run, name string, a arguments) Value {
	switch name {
	case "json_last_error", "json_last_error_msg":
		arity(name, a, 0, 0)
		if name == "json_last_error" {
			return Int(int64(r.vm.jsonError))
		}
		return String(jsonMessages[r.vm.jsonError])
	case "json_encode":
		arity(name, a, 1, 3)
		flags := r.intArg(a, 1, 0)
		depth := int32(r.intArg(a, 2, 512))
		return r.jsonEncode(a.values[0], flags, int(depth))
	case "json_validate":
		arity(name, a, 1, 3)
		s := r.stringArg(a, 0)
		depth := r.intArg(a, 1, 512)
		flags := r.intArg(a, 2, 0)
		if flags&^int64(jsonIgnoreUTF8) != 0 {
			fail("ValueError", "json_validate(): Argument #3 ($flags) must be a valid flag (allowed flags: JSON_INVALID_UTF8_IGNORE)")
		}
		return r.jsonRead(s, depth, flags, false, true)
	default:
		arity(name, a, 1, 4)
		s := r.stringArg(a, 0)
		explicit := len(a.values) > 1 && !a.values[1].IsNull()
		assoc := explicit && r.boolArg(a, 1)
		depth := r.intArg(a, 2, 512)
		flags := r.intArg(a, 3, 0)
		if !explicit {
			assoc = flags&jsonObjectAsArray != 0
		}
		return r.jsonRead(s, depth, flags, assoc, false)
	}
}

// In throw mode success and failure leave the previous error intact.
// JSON_PARTIAL_OUTPUT_ON_ERROR takes precedence on encode only.
func (r *run) finishJSON(code jsonCode, throw bool) {
	if !throw {
		r.vm.jsonError = code
		return
	}
	if code != jsonOK {
		panic(&Error{Kind: "JsonException", Message: jsonMessages[code], Code: int64(code)})
	}
}

func (r *run) jsonRead(s string, depth, flags int64, assoc, validate bool) Value {
	throw := flags&jsonThrow != 0
	if !throw {
		r.vm.jsonError = jsonOK
	}
	if len(s) == 0 {
		r.finishJSON(jsonSyntax, throw)
		if validate {
			return Bool(false)
		}
		return Null()
	}
	if depth <= 0 || depth > math.MaxInt32 {
		name, index := "json_decode", 3
		if validate {
			name, index = "json_validate", 2
		}
		if depth <= 0 {
			fail("ValueError", "%s(): Argument #%d ($depth) must be greater than 0", name, index)
		}
		fail("ValueError", "%s(): Argument #%d ($depth) must be less than 2147483647", name, index)
	}
	r.byteWork(len(s))
	p := jsonReader{r: r, s: s, maxDepth: int(depth), flags: flags, assoc: assoc, validate: validate}
	v, code := p.value(0)
	if code == jsonOK && !p.end() {
		code = p.unexpected()
	}
	r.finishJSON(code, throw)
	if validate {
		return Bool(code == jsonOK)
	}
	if code != jsonOK {
		return Null()
	}
	return v
}

// In strings a quote, reverse solidus, control byte or UTF-8 sequence
// always needs attention. The encoder may also escape / and HTML bytes.
const jsonSpecial = 1 << 4
const jsonEscapeLines = 1 << 7

// Single-letter JSON escapes. Zero denotes a byte with no short escape.
var jsonEscape = [256]byte{'"': '"', '\\': '\\', '/': '/', '\b': 'b', '\f': 'f', '\n': 'n', '\r': 'r', '\t': 't'}
var jsonUnescape = func() (t [256]byte) {
	for c, code := range jsonEscape {
		if code != 0 {
			t[code] = byte(c)
		}
	}
	return
}()

var jsonASCII = func() (table [256]byte) {
	for i := range table {
		if i < 0x20 || i >= 0x80 || i == '"' || i == '\\' {
			table[i] = jsonSpecial
		}
	}
	table['/'] = jsonUnescapedSlashes
	table['<'], table['>'] = jsonHexTag, jsonHexTag
	table['&'], table['\''] = jsonHexAmp, jsonHexApos
	return
}()

// A vector probe must make progress. When an escape or invalid sequence
// ends a run early, stay on the scalar scanner until the next poll.
// A close quote in the initial window also rules out a large copy.
const jsonShort = 1 << 5

func vectorWindow(s string, mask byte) bool {
	return mask&jsonShort == 0 && len(s) >= 1024 && strings.IndexByte(s[:1024], '"') < 0
}

func scannedJSON(mask byte, n int) byte {
	// The portable scanner returns the whole matching chunk, whereas
	// AVX2 reports a byte offset. Wait longer before retrying on short,
	// repeatedly escaped spans with the chunk-based path.
	if hasVectorScan && n >= 192 && (n < 1024 || n < 2560 && portableJSONScan()) {
		return mask | jsonShort
	}
	return mask
}

// A non-ASCII run may include ordinary ASCII. Only return a span
// proven valid, never including a quote, control or required escape.
func unicodeJSON(s string, mask byte) int {
	n := min(len(s), 32768)
	fast := hasVectorScan && n >= 1024 && mask&(jsonHexTag|jsonHexAmp|jsonHexApos|jsonShort) == 0
	i := 0
	if n >= 24 && s[0]&0xf0 == 0xe0 && s[3]&0xf0 == 0xe0 {
		i = triplePrefix(s[:n], mask&jsonEscapeLines != 0)
	}
	// A long three-byte prefix is already validated. Look for a
	// separate span of mixed text before copying into vector blocks.
	probe := i + 256
	for i < n {
		if s[i] < utf8.RuneSelf {
			if jsonASCII[s[i]]&mask != 0 {
				break
			}
			i++
		} else {
			width, valid := multibyteWidth(s[i:])
			if !valid || mask&jsonEscapeLines != 0 && s[i] == 0xe2 && s[i+1] == 0x80 && s[i+2]&0xfe == 0xa8 {
				break
			}
			i += width
		}
		if fast && i >= probe {
			if vectorWindow(s[i:n], mask) {
				skip, _ := countUTF8Blocks(s[i:n], mask)
				i += skip
			}
			fast = false
		}
	}
	return i
}

// Inspect eight bytes at a time. In a little-endian word a subtraction
// borrowing between bytes can only set bits after an earlier match.
// We use the first set bit only. High bytes always stop this scanner.
func wordEscapes(x uint64, slash bool) uint64 {
	const ones = 0x0101010101010101
	hits := x | (x - 32*ones) | ((x ^ ('"' * ones)) - ones) | ((x ^ ('\\' * ones)) - ones)
	if slash {
		hits |= (x ^ ('/' * ones)) - ones
	}
	return hits & (128 * ones)
}

func jsonWords(s string, slash bool) int {
	i := 0
	if !slash {
		for len(s)-i >= 32 {
			p := s[i : i+32]
			a, b := wordEscapes(textWord(p), false), wordEscapes(textWord(p[8:]), false)
			c, d := wordEscapes(textWord(p[16:]), false), wordEscapes(textWord(p[24:]), false)
			if a|b|c|d != 0 {
				if a != 0 {
					return i + bits.TrailingZeros64(a)/8
				}
				if b != 0 {
					return i + 8 + bits.TrailingZeros64(b)/8
				}
				if c != 0 {
					return i + 16 + bits.TrailingZeros64(c)/8
				}
				return i + 24 + bits.TrailingZeros64(d)/8
			}
			i += 32
		}
	}
	for len(s)-i >= 16 {
		p := s[i : i+16]
		a, b := wordEscapes(textWord(p), slash), wordEscapes(textWord(p[8:]), slash)
		if a|b != 0 {
			if a != 0 {
				return i + bits.TrailingZeros64(a)/8
			}
			return i + 8 + bits.TrailingZeros64(b)/8
		}
		i += 16
	}
	if len(s)-i >= 8 {
		i += bits.TrailingZeros64(wordEscapes(textWord(s[i:]), slash)) / 8
	}
	return i
}

func plainJSON(s string, mask byte) int {
	n := min(len(s), 32768)
	i := 0
	// Avoid speculative copies for short field names and strings
	// with frequent separators. Only vectorize after a long plain span.
	if n >= 32 && mask&(jsonHexTag|jsonHexAmp|jsonHexApos) == 0 {
		slash := mask&jsonUnescapedSlashes != 0
		limit := min(n&^7, 256)
		i = jsonWords(s[:limit], slash)
		if i < limit {
			return i
		}
		if hasVectorScan && vectorWindow(s[i:n], mask) {
			i += plainJSONBlocks(s[i:n], slash)
		}
		if n-i >= 8 {
			i += jsonWords(s[i:n], slash)
		}
	}
	for i < n && jsonASCII[s[i]]&mask == 0 {
		i++
	}
	return i
}
