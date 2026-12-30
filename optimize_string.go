package php

import (
	"strconv"
	"strings"
)

// A counted sequence of .= operations over literal bytes and an integer.
// Keep PHP's cumulative logical allocation bill, but use a single builder
// for the actual buffer. String identity is not observable in PHP.
type stringLoop struct {
	prefix, suffix string
	before, after  bool
}

func planString(code []instruction, src int) *stringLoop {
	end := code[len(code)-1]
	if end.op != opUpdate {
		return nil
	}
	u := end.aux.(*updateSite)
	if u.op != "." || len(u.target.path) != 0 || u.target.base != end.a {
		return nil
	}
	code = code[:len(code)-1]
	if len(code) != 1 && len(code) != 3 && len(code) != 5 {
		return nil
	}
	var q stringLoop
	reg := -1
	if code[0].op == opLoad && code[0].b == src {
		reg = code[0].a
		code = code[1:]
	} else if len(code) >= 3 && code[0].op == opConst && code[1].op == opLoad && code[1].b == src && isConcat(code[2], code[0].a, code[1].a) {
		v := code[0].aux.(Value)
		if v.kind != KindString {
			return nil
		}
		q.before = true
		q.prefix = v.str()
		reg = code[2].a
		code = code[3:]
	} else {
		return nil
	}
	if len(code) == 2 && code[0].op == opConst && isConcat(code[1], reg, code[0].a) {
		v := code[0].aux.(Value)
		if v.kind != KindString {
			return nil
		}
		q.after = true
		q.suffix = v.str()
		reg = code[1].a
		code = code[2:]
	}
	if len(code) != 0 || end.b != reg {
		return nil
	}
	return &q
}
func isConcat(x instruction, left, right int) bool {
	return x.op == opBinary && x.aux == "." && x.b == left && x.c == right
}
func (q *stringLoop) run(r *run, dst, i *Value, n, cost int64) {
	if dst.kind != KindString {
		return
	}
	var b strings.Builder
	var buf [24]byte
	base := dst.str()
	fixed := len(q.prefix) + len(q.suffix)
	// Check before copying the initial value or attempting to preallocate.
	if int64(len(base)+fixed)+1 > r.memory {
		return
	}
	growth := min(n*int64(fixed+4), int64(65536), r.memory-int64(len(base)))
	if len(base) > int(^uint(0)>>1)-int(growth) {
		return
	}
	b.Grow(len(base) + int(growth))
	b.WriteString(base)
	var pending int64
	for k := int64(0); k < n; k++ {
		digits := appendDecimal(buf[:0], i.n)
		add := fixed + len(digits)
		if add > int(^uint(0)>>1)-b.Len() {
			break
		}
		charge := int64(b.Len() + add)
		if q.before {
			charge += int64(len(q.prefix) + len(digits))
		}
		if q.after {
			charge += int64(add)
		}
		if charge > r.memory {
			break
		}
		b.WriteString(q.prefix)
		b.Write(digits)
		b.WriteString(q.suffix)
		r.memory -= charge
		i.n++
		pending += cost
		// Keep state visible if cancellation is observed at this checkpoint.
		if r.steps>>8 != (r.steps-pending)>>8 {
			*dst = String(b.String())
			r.commitLoop(pending)
			pending = 0
		}
	}
	if pending != 0 {
		*dst = String(b.String())
		r.commitLoop(pending)
	}
}

// Append small nonnegative integers without an intermediate formatted
// string. Use strconv for signs and longer values, including MinInt64.
func appendDecimal(dst []byte, n int64) []byte {
	u := uint64(n)
	switch {
	case u < 10:
		return append(dst, '0'+byte(u))
	case u < 100:
		return append(dst, '0'+byte(u/10), '0'+byte(u%10))
	case u < 1000:
		return append(dst, '0'+byte(u/100), '0'+byte(u/10%10), '0'+byte(u%10))
	case u < 10000:
		return append(dst, '0'+byte(u/1000), '0'+byte(u/100%10), '0'+byte(u/10%10), '0'+byte(u%10))
	}
	return strconv.AppendInt(dst, n, 10)
}
