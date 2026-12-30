package php

// Index only literal tests. Keep arm expressions, errors and lazy
// initialization on the original path. Jumps to the next arm and every
// comparison on the path are charged, even on a table hit.
type literalMatch struct {
	subject, result, join int
	arms                  []int
	tests                 []matchTest
	table                 map[Value]matchBranch
	miss                  matchBranch
}
type matchBranch struct {
	arm  int
	cost int64
}
type matchTest struct {
	key Value
	matchBranch
}

func (*literalMatch) label() string { return "match.literals" }

func matchKey(v Value) bool {
	return v.kind == KindInt || v.kind == KindBool || v.kind == KindNull || v.kind == KindString && len(v.str()) <= 128
}

// The compiler emits (CONST, ===, TRUE)+, JUMP, arm, MOVE, JUMP per arm.
// Cap lookahead and never index a mixed or effectful set of conditions.
func planMatch(code []instruction, start int) *literalMatch {
	if start+7 >= len(code) || code[start+1].op != opBinary || code[start+2].op != opTrue {
		return nil
	}
	m := literalMatch{subject: code[start+1].b, join: -1}
	pc := start
	var cost int64
	for pc+2 < len(code) && pc-start < 256 {
		if code[pc].op != opConst || code[pc+1].op != opBinary || code[pc+2].op != opTrue {
			break
		}
		arm := code[pc+2].a
		for pc+2 < len(code) && code[pc].op == opConst {
			k, b, t := code[pc], code[pc+1], code[pc+2]
			v := k.aux.(Value)
			if !matchKey(v) || k.a == m.subject || b.op != opBinary || b.aux != "===" ||
				b.b != m.subject || b.c != k.a || b.a == m.subject || t.op != opTrue || t.b != b.a || t.a != arm || len(m.tests) >= 64 {
				return nil
			}
			pc += 3
			cost += 3
			m.tests = append(m.tests, matchTest{v, matchBranch{len(m.arms), cost}})
		}
		if pc >= len(code) || arm != pc+1 || code[pc].op != opJump {
			return nil
		}
		next := code[pc].a
		if next < arm+3 || next >= len(code) || code[next-2].op != opMove || code[next-1].op != opJump {
			return nil
		}
		if m.join < 0 {
			m.join = code[next-1].a
			m.result = code[next-2].a
		}
		if m.join <= next || m.join > len(code) || m.join != code[next-1].a || code[next-2].a != m.result {
			return nil
		}
		m.arms = append(m.arms, arm)
		pc = next
		cost++
	}
	if len(m.tests) < 2 || m.join <= pc || pc-start >= 256 ||
		!(code[pc].op == opUnhandled && pc+1 == m.join || code[m.join-1].op == opMove && code[m.join-1].a == m.result) {
		return nil
	}
	m.miss = matchBranch{len(m.arms), cost}
	m.arms = append(m.arms, pc)
	if len(m.tests) > 5 {
		m.table = make(map[Value]matchBranch, len(m.tests))
		for _, c := range m.tests {
			if _, seen := m.table[c.key]; !seen {
				m.table[c.key] = c.matchBranch
			}
		}
		m.tests = nil
	}
	return &m
}

// At least one operand is a scalar match literal. Nonempty strings
// up to seven bytes compare exactly by length and bytes, including NULs.
func matchSame(a, b Value) bool {
	return a.kind == b.kind && a.n == b.n && (a.kind != KindString || a.n != 0 || a.str() == b.str())
}

func (m *literalMatch) find(v Value) matchBranch {
	if m.table != nil {
		if next, ok := m.table[v]; ok {
			return next
		}
	} else {
		for i := range m.tests {
			c := &m.tests[i]
			if matchSame(c.key, v) {
				return c.matchBranch
			}
		}
	}
	return m.miss
}

func (f *frame) dispatchMatch(pc, end int) int {
	m := f.fn.plans[pc-1].(*literalMatch)
	v := f.slots[m.subject]
	if !matchKey(v) || m.join > end {
		return pc
	}
	b := m.find(v)
	// The first CONST has already executed. Keep polling and errors at
	// the original instruction when the budget runs short.
	if !f.r.beforeCheckpoint(b.cost - 1) {
		return pc
	}
	f.r.steps -= b.cost - 1
	return m.arms[b.arm]
}
