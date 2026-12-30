package php

import (
	"math"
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
	var block [maxStringRows * maxStringRowSize]byte
	base := dst.str()
	fixed := len(q.prefix) + len(q.suffix)
	// Check before copying the initial value or attempting to preallocate.
	if int64(fixed) >= r.memory-int64(len(base)) {
		return
	}
	// iterations() stops below MaxInt64. For a nonnegative counter the
	// last row bounds every decimal width, including a power-of-ten change.
	width := 4
	if i.n >= 0 {
		width = decimalWidth(uint64(i.n + n - 1))
	}
	growth := min(n*int64(fixed+width), int64(65536), r.memory-int64(len(base)))
	if len(base) > math.MaxInt-int(growth) {
		return
	}
	b.Grow(len(base) + int(growth))
	b.WriteString(base)
	var pending int64
	for n > 0 {
		var count int64
		if i.n >= 0 && fixed < maxStringRowSize && n >= 4 {
			// End on the very same iteration that would have polled.
			laps := ((r.steps-pending)&255)/cost + 1
			count = q.writeRun(&b, r, i.n, min(n, laps), block[:])
		}
		if count == 0 {
			digits := appendDecimal(buf[:0], i.n)
			add := fixed + len(digits)
			if add > math.MaxInt-b.Len() {
				break
			}
			charge := int64(b.Len()+add) + q.intermediate(len(digits))
			if charge > r.memory {
				break
			}
			b.WriteString(q.prefix)
			b.Write(digits)
			b.WriteString(q.suffix)
			r.memory -= charge
			count = 1
		}
		n -= count
		i.n += count
		pending += count * cost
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

// Intermediate concatenations, excluding the final .= on the target.
func (q *stringLoop) intermediate(width int) int64 {
	var charge int64
	if q.before {
		charge += int64(len(q.prefix) + width)
	}
	if q.after {
		charge += int64(len(q.prefix) + width + len(q.suffix))
	}
	return charge
}

const (
	maxStringRowSize = 32
	maxStringRows    = 32
)

// Write short consecutive rows as one block. Before ten only the units
// vary. From ten onwards, stop before the hundreds digit could change.
// A short budget falls back to individual rows to preserve the first
// failing instruction and the last fully committed string.
func (q *stringLoop) writeRun(b *strings.Builder, r *run, start, n int64, block []byte) int64 {
	stop := 100 - start%100
	if start < 10 {
		stop = 10 - start
	}
	count := min(n, stop, maxStringRows)
	if count < 4 {
		return 0
	}
	width := decimalWidth(uint64(start))
	row := len(q.prefix) + width + len(q.suffix)
	// Keep both the arithmetic sum and the new builder length representable.
	if row > maxStringRowSize || int64(b.Len()) > math.MaxInt64/(2*maxStringRows) || int(count)*row > math.MaxInt-b.Len() {
		return 0
	}
	// Sum the growing destination lengths as an arithmetic series.
	bill := count*(int64(b.Len())+q.intermediate(width)) + int64(row)*count*(count+1)/2
	if bill > r.memory {
		return 0
	}

	data := block[:int(count)*row]
	first := append(data[:0], q.prefix...)
	first = appendDecimal(first, start)
	copy(data[len(first):], q.suffix)
	for used := row; used < len(data); used *= 2 {
		copy(data[used:], data[:used])
	}
	end := len(first) - 1
	if width == 1 {
		v := byte(start) + '0'
		for j := end + row; j < len(data); j += row {
			v++
			data[j] = v
		}
	} else {
		v := int(start % 100)
		for j := end + row; j < len(data); j += row {
			v++
			data[j-1] = '0' + byte(v/10)
			data[j] = '0' + byte(v%10)
		}
	}
	b.Write(data)
	r.memory -= bill
	return count
}
