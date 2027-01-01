package php

// Distinct PHP integers have distinct decimal strings. Bound the proof
// before doing any work, and leave mixed types, reference cells, callbacks
// and large collections to the ordinary, interruptible comparison path.
func integerInputs(inputs []Value) bool {
	if len(inputs) > 256 {
		return false
	}
	left := 1024
	for _, v := range inputs {
		rows := v.arr().items
		left -= len(rows)
		if left < 0 {
			return false
		}
		for i := range rows {
			if rows[i].Value.kind != KindInt {
				return false
			}
		}
	}
	return true
}

// Zero means unseen. For intersection, store the last consecutive input
// in which a value occurred. Repetitions in one input must not advance it.
type intMembership struct {
	base  uint64
	small [256]byte
	other map[int64]byte
}

func (s *intMembership) get(n int64) byte {
	if i := uint64(n) - s.base; i < uint64(len(s.small)) {
		return s.small[i]
	}
	return s.other[n]
}
func (s *intMembership) put(n int64, mark byte) {
	if i := uint64(n) - s.base; i < uint64(len(s.small)) {
		s.small[i] = mark
	} else {
		table(&s.other)[n] = mark
	}
}

func (r *run) integerSet(inputs []Value, intersect bool) Value {
	var seen intMembership
	empty := true
	for i, v := range inputs[1:] {
		r.step(1)
		rows := v.arr().items
		if empty && len(rows) > 0 {
			seen.base = uint64(rows[0].Value.n) &^ 255
		}
		for j := range rows {
			r.step(1)
			n := rows[j].Value.n
			prior := seen.get(n)
			if !intersect || prior == byte(i) {
				if prior == 0 {
					r.alloc(64)
					empty = false
				}
				seen.put(n, byte(i+1))
			}
		}
	}
	if empty && !intersect {
		return inputs[0].share()
	}
	src := inputs[0].arr()
	r.entries(len(src.items))
	out := makeArray(len(src.items))
	for i := range src.items {
		r.step(1)
		p := &src.items[i]
		found := seen.get(p.Value.n)
		if intersect && int(found) == len(inputs)-1 || !intersect && found == 0 {
			out.arr().insert(mustKey(p.Key), p.Key, p.Value)
		}
	}
	if intersect {
		out.arr().keepKeyHistory(src)
	}
	return out
}
