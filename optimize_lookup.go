package php

// A nullable array lookup followed by an integer default. The compact
// table is rebuilt from the current array each time. It never crosses a
// call boundary or VM, and the hit bit keeps an actual zero distinct from
// a missing or null entry.
type lookupReduction struct {
	table    int
	borrowed bool
	index    linearExpr
	fallback int64
}

func planLookup(body []instruction, val, end int) *lookupReduction {
	if len(body) < 7 {
		return nil
	}
	tail := body[len(body)-5:]
	last := tail[4]
	if last.op != opUpdate || tail[0].op != opMove || tail[1].op != opNotNull || tail[1].b != tail[0].b || tail[1].a != end-1 ||
		tail[2].op != opConst || tail[3].op != opMove || tail[3].b != tail[2].a || tail[3].a != tail[0].a || last.b != tail[0].a {
		return nil
	}
	u := last.aux.(*updateSite)
	fallback := tail[2].aux.(Value)
	if u.op != "+" || len(u.target.path) != 0 || last.a != u.target.base || fallback.kind != KindInt {
		return nil
	}
	q := lookupReduction{fallback: fallback.n}
	head := body[:len(body)-5]
	get := head[len(head)-1]
	if get.a != tail[0].b {
		return nil
	}
	switch get.op {
	case opIndex:
		if head[0].op != opLoad || get.b != head[0].a || !q.index.match(head[1:len(head)-1], val, get.c) {
			return nil
		}
		q.table = head[0].b
	case opReadPlace:
		p := get.aux.(*place)
		if len(p.path) != 1 || p.path[0].op != "index" || !q.index.match(head[:len(head)-1], val, p.path[0].key) {
			return nil
		}
		q.table = p.base
		q.borrowed = true
	default:
		return nil
	}
	return &q
}
func (q *lookupReduction) run(f *frame, site *iterSite, it, dst, val, key *Value, items []Pair, cost int64) bool {
	r, s := f.r, f.slots
	n := min(int64(len(items))-it.n, r.loopBudget()/cost)
	table := s[q.table].target()
	if n < 8 || table.kind != KindArray || table == dst || table == val || table == key {
		return false
	}
	arr := table.arr()
	var values [128]int64
	var set [128]bool
	if arr.mayHaveRefs() || len(arr.items) > len(values) || int64(len(arr.items)) > n {
		return false
	}
	for i := range arr.items {
		p := &arr.items[i]
		if p.Key.kind != KindInt || uint64(p.Key.n) >= uint64(len(values)) {
			return false
		}
		if p.Value.kind == KindNull {
			continue
		}
		if p.Value.kind != KindInt {
			return false
		}
		values[p.Key.n] = p.Value.n
		set[p.Key.n] = true
	}
	t, ok := q.index.bind(s, val, dst, key)
	if !ok {
		return false
	}
	// Only INDEX loads a shared temporary. READ_PLACE borrows the table.
	if !q.borrowed {
		table.share()
	}
	for n > 0 {
		batch := min(n, int64(32))
		chunk := items[it.n : it.n+batch]
		sum, charge := dst.n, batch*cost
		for i := range chunk {
			x := &chunk[i].Value
			if x.kind != KindInt || !t.safeAt(x.n) {
				return false
			}
			k := t.eval(x.n)
			add := q.fallback
			if uint64(k) < uint64(len(set)) && set[k] {
				add = values[k]
				charge -= 2
			}
			z := sum + add
			if (sum^z)&(add^z) < 0 {
				return false
			}
			sum = z
		}
		dst.n = sum
		commitEach(f, site, it, val, key, &chunk[batch-1], batch)
		n -= batch
		r.commitLoop(charge)
	}
	return it.n == int64(len(items))
}
