package php

import (
	"context"
	"strings"
)

// MapInts applies a named PHP or registered Go function to each input in
// order, using one VM acquisition, deadline and resource budget. Both the
// argument and result are PHP integers. Output storage is charged at eight
// bytes per item, plus one dispatch step per item in addition to the call.
// An error returns no partial slice. Earlier script/host effects persist.
func (vm *VM) MapInts(ctx context.Context, name string, input []int64) ([]int64, error) {
	var out []int64
	_, err := vm.execute(ctx, func(r *run) Value {
		out = r.mapInts(name, input)
		return Null()
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// MapInts applies a function to a batch using this callback's remaining
// budget. Errors return no partial slice. See VM.MapInts for charges.
func (c *Call) MapInts(name string, input []int64) ([]int64, error) {
	var out []int64
	_, err := c.capture(func(r *run) Value {
		out = r.mapInts(name, input)
		return Null()
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

func (r *run) mapInts(name string, input []int64) []int64 {
	vm := r.vm
	n := lower(strings.TrimPrefix(name, "\\"))
	if !qualifiedName(n) || !vm.hasFunction(n) {
		fail("Error", "undefined function %s()", n)
	}
	if len(input) > vm.limits.MaxArray || len(input) > int(^uint(0)>>1)/8 {
		r.arrayLimit("batch size exceeded", 0, int64(len(input)))
	}
	r.alloc(8 * len(input))
	out := make([]int64, len(input))
	var arg [1]Value
	for i := 0; i < len(input); {
		// Execute the first value on the normal path to establish the
		// frame high-water mark. All impure calls still run individually.
		if i > 0 && !vm.noFast {
			if fn := vm.funcs[n]; fn != nil && fn.leaf != nil && !fn.leaf.self && r.warmFrame(fn) {
				i += r.mapLeaf(fn, input[i:], out[i:])
				if i == len(input) {
					break
				}
			}
		}
		r.step(1)
		if i&255 == 255 {
			r.poll()
		}
		arg[0] = Int(input[i])
		v := mustResult(r.named(n, arguments{values: arg[:]}, nil))
		if v.kind != KindInt {
			fail("TypeError", "%s() returned %s at index %d, expected int", n, v.kind, i)
		}
		out[i] = v.n
		i++
	}
	return out
}

func (r *run) mapLeaf(fn *function, in, out []int64) int {
	t := fn.leaf.constant
	cost := int64(len(fn.code) + 2)
	n := int(min(int64(len(in)), r.steps/cost))
	i := 0
	for i < n {
		end := min(n, i+32)
		j := i
		for j < end {
			x := in[j]
			if !t.safeAt(x) {
				break
			}
			out[j] = t.eval(x)
			j++
		}
		r.step(int64(j-i) * cost)
		if j != end {
			return j
		}
		i = end
	}
	return i
}
