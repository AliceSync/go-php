package php

import "math"

// All n terms must lie between a and b, in either order. Bound every
// partial sum, including when the terms change sign. PHP promotes to
// float at the first overflow, even if the final result would fit.
func canSum(a, b, sum, n int64) bool {
	if n < 4 || a == math.MinInt64 || b == math.MinInt64 || sum == math.MinInt64 {
		return false
	}
	maxTerm := max(a, -a, b, -b)
	room := int64(math.MaxInt64) - max(sum, -sum)
	return maxTerm <= room/n
}

// All operands and the endpoints of the transform have been checked by
// the caller. No PHP code, user callbacks, throws or writes other than
// the induction variable and accumulator are allowed in this sequence.
func (r *run) series(t transform, start int64, dst *Value, n, cost int64, stream bool) (int64, bool) {
	if t.mod == 0 {
		if !canSum(t.eval(start), t.eval(start+n-1), dst.n, n) {
			return 0, false
		}
	} else {
		if t.mod < 0 || t.mod > math.MaxInt64/2 || t.scale < 0 || dst.n < 0 ||
			t.mod-1 > (math.MaxInt64-dst.n)/n || start*t.scale+t.bias < 0 {
			return 0, false
		}
	}
	if r.mustPoll() {
		// Bound any unpaired tail work after a modular sum.
		if t.mod != 0 {
			n = min(n, 1024)
		}
		n = r.checkedLaps(n, cost, stream)
		if n == 0 {
			return 0, true
		}
	}
	if t.mod == 0 {
		ends := t.eval(start) + t.eval(start+n-1)
		if n&1 == 0 {
			dst.n += (n / 2) * ends
		} else {
			dst.n += n * (ends / 2)
		}
	} else {
		dst.n += remainderSum(t, start, n)
	}
	r.steps -= n * cost
	return n, true
}

// The endpoint proof covers each product and addition, including
// negative values. Reduce only nonnegative remainders by recurrence.
func (t transform) appendInts(items []Pair, off, start int64) {
	v := start*t.scale + t.bias
	if t.mod == 0 {
		for i := range items {
			items[i].setInts(off+int64(i), v)
			v += t.scale
		}
		return
	}
	if t.mod > 0 && t.mod <= math.MaxInt64/2 && t.scale >= 0 && v >= 0 {
		v %= t.mod
		d := t.scale % t.mod
		for i := range items {
			items[i].setInts(off+int64(i), v)
			v += d
			if v >= t.mod {
				v -= t.mod
			}
		}
		return
	}
	for i := range items {
		items[i].setInts(off+int64(i), v%t.mod)
		v += t.scale
	}
}

// On interruption the interpreter replays only the interrupted lap.
// It must see exactly the poll results that have already been obtained,
// including a successful branch poll just before a failed native charge.
// Do not deliver a pending error at a back edge before its actual poll.
type pollReplay struct {
	left int
	err  *Error
}

func (r *run) probePoll(number int) bool {
	if e := r.pollFailure(); e != nil || r.pending() {
		r.replay = &pollReplay{number, e}
		return false
	}
	return true
}

// checkedLaps is only for proven, non-throwing integer loops. Each
// lap is shorter than a checkpoint interval. Most steps are opcodes,
// polled on reaching a multiple of 256. Native charges instead poll as
// they cross below it. A branch charges three steps after its opcode.
// Generator laps also start with a one-step native resume.
func (r *run) checkedLaps(n, cost int64, stream bool) int64 {
	branch := cost - 3
	if stream {
		branch = 4 // resume, increment, jump, branch
		if r.steps&255 == 0 && !r.probePoll(1) {
			return 0
		}
	}
	total := n * cost
	at := 1 + ((r.steps - 1) & 255)
	phase, advance := (at-1)%cost, 256%cost
	for ; at <= total; at += 256 {
		pos := phase + 1
		phase += advance
		if phase >= cost {
			phase -= cost
		}
		if pos == branch+3 || stream && pos == 1 {
			continue
		}
		if !r.probePoll(1) || pos == branch && !r.probePoll(2) {
			return (at - 1) / cost
		}
		if stream && pos == cost && at < total && !r.probePoll(1) {
			return at / cost
		}
	}
	return n
}

// For a non-negative linear sequence, the remainder can be advanced
// using one addition and an optional subtraction. Only use it when both
// the progression and every possible partial sum are in range.
func remainderSum(t transform, start, n int64) int64 {
	x, delta := t.eval(start), t.scale%t.mod
	var sum int64
	// A complete period visits each residue congruent to x modulo gcd
	// exactly once, then returns to x. Its sum is an arithmetic series.
	if n >= 128 {
		g := t.mod
		for d := delta; d != 0; {
			g, d = d, g%d
		}
		period := t.mod / g
		if count := n - n%period; count != 0 {
			// Endpoints fit by the modulus bound. Halve the even
			// factor first so every product fits by the sum bound.
			ends := 2*(x%g) + (t.mod - g)
			if count&1 == 0 {
				sum = (count / 2) * ends
			} else {
				sum = count * (ends / 2)
			}
			n -= count
		}
	}
	for ; n > 0; n-- {
		sum += x
		x += delta
		if x >= t.mod {
			x -= t.mod
		}
	}
	return sum
}
