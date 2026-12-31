package php

import (
	"math"
	"strings"
)

func init() {
	for _, name := range []string{"trim", "ltrim", "rtrim", "explode", "implode", "str_replace"} {
		builtins[name] = textBuiltin
	}
}

func textBuiltin(r *run, name string, a arguments) Value {
	switch name {
	case "explode":
		arity(name, a, 2, 3)
		sep, s := r.stringArg(a, 0), r.stringArg(a, 1)
		n := r.intArg(a, 2, math.MaxInt64)
		if sep == "" {
			fail("ValueError", "explode(): separator cannot be empty")
		}
		return r.explode(s, sep, n)
	case "implode":
		arity(name, a, 1, 2)
		if len(a.values) == 1 {
			return r.implode("", arrayArg(a, 0))
		}
		return r.implode(r.stringArg(a, 0), arrayArg(a, 1))
	case "str_replace":
		arity(name, a, 3, 4)
		return r.replace(a)
	}
	arity(name, a, 1, 2)
	s := r.stringArg(a, 0)
	chars := &trimWhitespace
	if len(a.values) > 1 {
		custom := r.characterMask(r.stringArg(a, 1))
		chars = &custom
	}
	lo, hi := r.trimBounds(s, chars, name != "rtrim", name != "ltrim")
	if lo == 0 && hi == len(s) && a.values[0].kind == KindString {
		return a.values[0]
	}
	return r.substring(s, lo, hi)
}

// The default mask does not include form feed. It is immutable after init.
var trimWhitespace = [256]bool{' ': true, '\t': true, '\n': true, '\r': true, 0: true, '\v': true}

// PHP character masks are byte sets with inclusive x..y ranges.
func (r *run) characterMask(mask string) (chars [256]bool) {
	r.byteWork(len(mask))
	for i := 0; i < len(mask); i++ {
		if i&4095 == 4095 {
			r.poll()
		}
		c := mask[i]
		if i+3 < len(mask) && mask[i+1] == '.' && mask[i+2] == '.' && c <= mask[i+3] {
			end := int(mask[i+3])
			if end-int(c) >= 32 {
				r.step(1)
			}
			for j := int(c); j <= end; j++ {
				chars[j] = true
			}
			i += 3
		} else {
			if c == '.' && i+1 < len(mask) && mask[i+1] == '.' {
				r.diagnose(DiagnosticTrimRange)
				i++
			}
			chars[c] = true
		}
	}
	return chars
}

func (r *run) trimBounds(s string, chars *[256]bool, left, right bool) (int, int) {
	lo, hi := 0, len(s)
	if left {
		for lo < hi && chars[s[lo]] {
			lo++
			if lo%stringWindow == 0 {
				r.byteWork(stringWindow)
				r.poll()
			}
		}
	}
	if right {
		for hi > lo && chars[s[hi-1]] {
			hi--
			if (len(s)-hi)%stringWindow == 0 {
				r.byteWork(stringWindow)
				r.poll()
			}
		}
	}
	r.byteWork(lo%stringWindow + (len(s)-hi)%stringWindow)
	return lo, hi
}

// Count non-overlapping matches without allocating a list of offsets.
// This bounds the result before Split/Replace can amplify input size.
func (r *run) occurrences(s, sep string, stop int64) int {
	n := 0
	r.byteWork(len(s))
	// At most 1023 matches, below the first per-match checkpoint.
	if len(sep) == 1 && len(s) < 1024 && stop > 0 {
		return int(min(int64(strings.Count(s, sep)), stop))
	}
	for int64(n) < stop && len(s) >= len(sep) {
		i := r.indexString(s, sep)
		if i < 0 {
			break
		}
		n++
		if n&1023 == 0 {
			r.step(8)
			r.poll()
		}
		s = s[i+len(sep):]
	}
	return n
}

func (r *run) explode(s, sep string, n int64) Value {
	if n == 0 {
		n = 1
	}
	take := int64(math.MaxInt64)
	if n > 0 {
		take = n - 1
	}
	parts := int64(r.occurrences(s, sep, take)) + 1
	if n < 0 {
		parts = max(int64(0), parts+n)
	}
	if parts > int64(r.vm.limits.MaxArray) {
		r.arrayLimit("array size exceeded", 0, parts)
	}
	r.entries(int(parts))
	r.step(parts)
	out := makeList(int(parts))
	for i := range out.arr().items {
		if i&1023 == 1023 {
			r.poll()
		}
		k := len(s)
		if i+1 < int(parts) || n < 0 {
			k = r.indexString(s, sep)
		}
		out.arr().items[i] = Pair{Int(int64(i)), r.substring(s, 0, k)}
		if k < len(s) {
			s = s[k+len(sep):]
		}
	}
	return out
}

func (r *run) writeText(b *strings.Builder, s string) {
	r.byteWork(len(s))
	r.alloc(len(s))
	if len(s) > math.MaxInt-b.Len() {
		limit("string too large")
	}
	r.writeCharged(b, s)
}

// The size has already been charged, but copying a large unchanged span
// or replacement must still respect cooperative cancellation.
func (r *run) writeCharged(b *strings.Builder, s string) {
	if len(s) > stringWindow && r.mustPoll() {
		for len(s) > stringWindow {
			b.WriteString(s[:stringWindow])
			s = s[stringWindow:]
			r.poll()
		}
	}
	b.WriteString(s)
}

func (r *run) implode(sep string, src *array) Value {
	if len(src.items) == 0 {
		return String("")
	}
	if len(src.items) == 1 {
		v := src.items[0].Value.read()
		if v.kind == KindString {
			return v
		}
		return String(r.text(v))
	}
	if len(src.items) <= 512 && !r.vm.noFast {
		if v, ok := r.joinStrings(sep, src.items); ok {
			return v
		}
	}
	var b strings.Builder
	for i, p := range src.items {
		r.step(1)
		if i > 0 {
			r.writeText(&b, sep)
		}
		r.writeText(&b, r.text(p.Value.read()))
	}
	return String(b.String())
}

// Inspect only a bounded number of plain strings. Value conversions and
// references can run user code or change later entries and must stay in order.
func (r *run) joinStrings(sep string, items []Pair) (Value, bool) {
	if len(sep) > stringWindow/(len(items)-1) {
		return Null(), false
	}
	n := len(sep) * (len(items) - 1)
	var words [16]string
	if len(items) > len(words) {
		// Bound speculation and avoid a second slice of string headers
		// for larger lists. Keep the original order of cancellation and
		// memory checks when a deadline could fall inside the operation.
		if len(sep) >= 1024 {
			return Null(), false
		}
		for i := range items {
			v := &items[i].Value
			if v.kind != KindString || v.Len() >= 1024 || v.Len() > stringWindow-n {
				return Null(), false
			}
			n += v.Len()
		}
		if int64(n) > r.memory {
			return Null(), false
		}
		bulk := int(r.steps&255) > len(items)
		if bulk {
			r.steps -= int64(len(items))
			r.memory -= int64(n)
		}
		var b strings.Builder
		b.Grow(n)
		for i := range items {
			if !bulk {
				r.step(1)
			}
			if i > 0 {
				if !bulk {
					r.alloc(len(sep))
				}
				b.WriteString(sep)
			}
			s := items[i].Value.str()
			if !bulk {
				r.alloc(len(s))
			}
			b.WriteString(s)
		}
		return String(b.String()), true
	}
	for i := range items {
		v := &items[i].Value
		if v.kind != KindString {
			return Null(), false
		}
		s := v.str()
		if len(s) > stringWindow-n {
			return Null(), false
		}
		words[i] = s
		n += len(s)
	}
	for i, s := range words[:len(items)] {
		r.step(1)
		if i > 0 {
			r.byteWork(len(sep))
			r.alloc(len(sep))
		}
		r.byteWork(len(s))
		r.alloc(len(s))
	}
	return String(strings.Join(words[:len(items)], sep)), true
}

func (r *run) replaceAll(s, from, to string) (string, int) {
	if from == "" || len(from) > len(s) {
		return s, 0
	}
	n := r.occurrences(s, from, math.MaxInt64)
	if n == 0 || from == to {
		return s, n
	}
	size := len(s) - n*len(from)
	if len(to) > (math.MaxInt-size)/n {
		limit("string too large")
	}
	size += n * len(to)
	r.alloc(size)
	r.byteWork(size)
	// The non-interruptible standard-library path is bounded.
	if max(len(s), size) <= stringWindow {
		return strings.Replace(s, from, to, n), n
	}
	var b strings.Builder
	b.Grow(size)
	written := 0
	for i := 0; i < n; i++ {
		j := r.indexString(s, from)
		if j < 0 {
			break
		}
		r.writeCharged(&b, s[:j])
		r.writeCharged(&b, to)
		s = s[j+len(from):]
		if b.Len()-written >= stringWindow || i&1023 == 1023 {
			r.poll()
			written = b.Len()
		}
	}
	r.writeCharged(&b, s)
	return b.String(), n
}

func (r *run) replace(a arguments) Value {
	var output *place
	if len(a.values) > 3 {
		output = r.outputRef(a, 3)
	}
	old, newVal, subject := a.values[0], a.values[1], a.values[2]
	var needle, replacement string
	if old.kind != KindArray {
		needle = r.stringArg(a, 0)
	}
	if newVal.kind != KindArray {
		replacement = r.stringArg(a, 1)
	} else if old.kind != KindArray {
		fail("TypeError", "str_replace(): replacement must be a string for string search")
	}
	var count int64
	change := func(s string) Value {
		if old.kind != KindArray {
			result, n := r.replaceAll(s, needle, replacement)
			count += int64(n)
			return String(result)
		}
		for i, p := range old.arr().items {
			r.step(1)
			if len(s) == 0 {
				break
			}
			from := r.text(p.Value.read())
			to := replacement
			if newVal.kind == KindArray {
				if i < len(newVal.arr().items) {
					to = r.text(newVal.arr().items[i].Value.read())
				} else {
					to = ""
				}
			}
			var n int
			s, n = r.replaceAll(s, from, to)
			count += int64(n)
		}
		return String(s)
	}
	var result Value
	if subject.kind == KindArray {
		r.entries(subject.Len())
		result = makeArray(subject.Len())
		for _, p := range subject.arr().items {
			r.step(1)
			v := change(r.text(p.Value.read()))
			result.arr().insert(mustKey(p.Key), p.Key, v)
		}
	} else {
		result = change(r.stringArg(a, 2))
	}
	if output != nil {
		a.caller.write(output, Int(count))
	}
	return result
}
