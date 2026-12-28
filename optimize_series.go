package php

import "math"

// Reduce an integer arithmetic progression in closed form only if a
// conservative bound proves that *every* partial sum and intermediate
// expression is representable. This includes intervals crossing zero.
// Integer overflow in PHP promotes to float and may never be reassociated.
func progression(r *run, t transform, i, dst *Value, n, cost int64) bool {
	first, last := t.eval(i.n), t.eval(i.n+n-1)
	if first == math.MinInt64 || last == math.MinInt64 || dst.n == math.MinInt64 {
		return false
	}
	maxTerm := max(first, -first, last, -last)
	room := int64(math.MaxInt64) - max(dst.n, -dst.n)
	if n < 4 || maxTerm > room/n {
		return false
	}
	// A context with a deadline, cancellation, or a custom Err implementation
	// still gets checkpoints at the normal instruction granularity.
	stride := n
	if r.mustPoll() {
		stride = max(1, 256/cost)
	}
	for n > 0 {
		batch := min(stride, n)
		ends := t.eval(i.n) + t.eval(i.n+batch-1)
		if batch&1 == 0 {
			dst.n += (batch / 2) * ends
		} else {
			dst.n += batch * (ends / 2)
		}
		i.n += batch
		n -= batch
		r.step(batch * cost)
	}
	return true
}

// For a non-negative linear sequence, the remainder can be advanced
// using one addition and an optional subtraction. Only use it when both
// the progression and every possible partial sum are in range.
func remainderSum(r *run, t transform, i, dst *Value, n, cost int64) bool {
	if t.mod <= 0 || t.mod > math.MaxInt64/2 || t.scale < 0 || dst.n < 0 ||
		t.mod-1 > (math.MaxInt64-dst.n)/n || i.n*t.scale+t.bias < 0 {
		return false
	}
	x, delta := t.eval(i.n), t.scale%t.mod
	// A complete period visits each residue congruent to x modulo gcd
	// exactly once, then returns to x. Its sum is an arithmetic series.
	// Keep normal checkpoint spacing for timeouts and custom contexts.
	if n >= 128 && !r.mustPoll() {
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
				dst.n += (count / 2) * ends
			} else {
				dst.n += count * (ends / 2)
			}
			i.n += count
			n -= count
			r.step(count * cost)
		}
	}
	for n > 0 {
		batch := min(n, int64(32))
		sum := dst.n
		for k := int64(0); k < batch; k++ {
			sum += x
			x += delta
			if x >= t.mod {
				x -= t.mod
			}
		}
		dst.n = sum
		i.n += batch
		n -= batch
		r.step(batch * cost)
	}
	return true
}
