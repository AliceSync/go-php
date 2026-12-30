package php

import "math"

// A guard reads one or two integer variables, with the same short-circuit
// and branch costs as the original bytecode. It never evaluates the body.
type intTest struct {
	slot  int
	kind  testKind
	bound int64
}

type intGuard struct {
	first, second intTest
	either        bool
	short         int64
}

func (g *intGuard) take(a, b int64) (bool, int64) {
	first := g.first.kind.take(a, g.first.bound)
	if g.second.kind == always {
		return first, 0
	}
	if first == g.either {
		return first, g.short
	}
	return g.second.kind.take(b, g.second.bound), 0
}

// A comparison may include a negated literal. Do not fold PHP_INT_MIN
// through unary negation because the result is a floating-point value.
func readIntTest(code []instruction) (test intTest, n int, result int) {
	if len(code) < 3 || code[0].op != opLoad || code[1].op != opConst || code[0].a == code[1].a {
		return
	}
	v := code[1].aux.(Value)
	if v.kind != KindInt {
		return
	}
	i, right := 2, code[1].a
	if code[2].op == opUnary {
		if len(code) < 4 || code[2].aux != "-" || code[2].b != right || code[2].a == code[0].a || v.n == math.MinInt64 {
			return
		}
		v.n = -v.n
		i, right = 3, code[2].a
	}
	x := code[i]
	if x.b != code[0].a || x.c != right || comparisonKind(x) == always {
		return
	}
	return intTest{code[0].b, comparisonKind(x), v.n}, i + 1, x.a
}

func parseGuard(code []instruction, pc int) (g intGuard, width, target int) {
	var i, result int
	g.first, i, result = readIntTest(code)
	if i == 0 || i >= len(code) {
		return
	}
	if code[i].op == opFalse && code[i].b == result {
		return g, i + 1, code[i].a
	}
	if i+2 >= len(code) || code[i].op != opUnary || code[i].aux != "bool" || code[i].b != result {
		return
	}
	test, branch := code[i], code[i+1]
	if branch.b != test.a || (branch.op != opFalse && branch.op != opTrue) {
		return
	}
	g.either = branch.op == opTrue
	begin := i + 2
	g.second, i, result = readIntTest(code[begin:])
	end := begin + i
	if i == 0 || end+1 >= len(code) || code[end].op != opUnary || code[end].aux != "bool" ||
		code[end].a != test.a || code[end].b != result || branch.a != pc+end+1 ||
		code[end+1].op != opFalse || code[end+1].b != test.a {
		return
	}
	g.short = int64(i + 1)
	return g, end + 2, code[end+1].a
}

// Scan an initial run of items that take only the addition path. The first
// guarded item (possibly a throw, break or callback) must be handled entirely
// by the original dispatcher, including the current key and handler state.
type guardedSum struct {
	guard          intGuard
	key, item, sum int
	cost           int64
}

func (*guardedSum) label() string { return "foreach.guarded-sum" }

func planGuardedSum(loop []instruction, pc int) *guardedSum {
	site := loop[0].aux.(*iterSite)
	if site.byRef || len(loop) < 9 {
		return nil
	}
	i, k := 1, -1
	if site.key >= 0 {
		if loop[i].op != opMove || loop[i].b != site.key {
			return nil
		}
		k = loop[i].a
		i++
	}
	start, last := loop[i], loop[len(loop)-2]
	if start.op != opMove || start.b != site.val || last.op != opAddSlot || last.b != start.a ||
		k == start.a || last.a == start.a || last.a == k {
		return nil
	}
	i++
	g, n, to := parseGuard(loop[i:], pc+i)
	if n == 0 || to != pc+len(loop)-2 || i+n >= len(loop)-2 ||
		g.first.slot != k && g.first.slot != start.a ||
		g.second.kind != always && g.second.slot != k && g.second.slot != start.a {
		return nil
	}
	return &guardedSum{g, k, start.a, last.a, int64(i + n + 2)}
}

func (q *guardedSum) run(f *frame, site *iterSite, it *Value) bool {
	a, ok := it.data.(*array)
	if !ok || a.mayHaveRefs() {
		return false
	}
	r := f.r
	n := min(int64(len(a.items))-it.n, r.loopBudget()/q.cost)
	if n < 4 {
		return false
	}
	s, v := f.slots[q.sum].target(), f.slots[q.item].target()
	var k *Value
	if q.key >= 0 {
		k = f.slots[q.key].target()
	}
	if s.kind != KindInt || s == v || s == k || v == k {
		return false
	}
	width := min(int64(32), 256/q.cost)
	for n > 0 {
		size := min(n, width)
		chunk := a.items[it.n : it.n+size]
		sum, bill, done := s.n, int64(0), int64(0)
		for i := range chunk {
			x := &chunk[i]
			if x.Value.kind != KindInt || k != nil && x.Key.kind != KindInt {
				break
			}
			left, right := x.Value.n, x.Value.n
			if q.guard.first.slot == q.key {
				left = x.Key.n
			}
			if q.guard.second.slot == q.key {
				right = x.Key.n
			}
			stop, short := q.guard.take(left, right)
			z := sum + x.Value.n
			if stop || (z^sum)&(z^x.Value.n) < 0 {
				break
			}
			sum = z
			bill += q.cost - short
			done++
		}
		if done == 0 {
			return false
		}
		s.n = sum
		commitEach(f, site, it, v, k, &chunk[done-1], done)
		r.commitLoop(bill)
		if done != size {
			return false
		}
		n -= done
	}
	return it.n == int64(len(a.items))
}
