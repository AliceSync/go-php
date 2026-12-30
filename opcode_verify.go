package php

// Operand schemas cover every baseline instruction. 't' is a temporary,
// 'v' a variable, 'r' either register, '?' a temporary or -1 and 'V' a variable or -1. 'j' is a
// jump target (the end of the function is a valid exit). Unused fields
// must be zero, including flags reserved for future versions.
var operandShape = [...]string{
	opConst: "t00", opReadPlace: "tb0", opIsset: "tt0", opName: "t00", opRequire: "ttb",
	opYield: "t??", opYieldFrom: "tt0", opLoad: "tr0", opMove: "rt0", opUnary: "tt0",
	opBinary: "ttt", opAdd: "ttt", opSub: "ttt", opMul: "ttt", opLT: "ttt", opLE: "ttt",
	opCount: "tv0", opAddSlot: "vv0", opIncSlot: "vd0", opBranchLT: "jvV", opBranchLE: "jvV",
	opJump: "j00", opFalse: "jt0", opTrue: "jt0", opNotNull: "jt0", opNull: "jt0", opDefined: "jv0",
	opArray: "tn0", opEmptyArray: "v00", opAppend: "vt0", opSort: "tv0", opPush: "tt0",
	opPut: "ttt", opSpread: "tt0", opIndex: "ttt", opProp: "ttb", opPropTest: "ttb",
	opStatic: "ttb", opClassConst: "ttb", opWrite: "t00", opUpdate: "rt0", opInc: "tdb",
	opUnset: "000", opAlias: "000", opAddRef: "t?0", opCall: "t00", opClosure: "t00",
	opInstance: "ttt", opEcho: "t00", opReturn: "?00", opIter: "t?0", opNext: "jt0",
	opGlobal: "v00", opStaticLocal: "jv0", opDefine: "t00", opDeclare: "000", opCheck: "vb0",
	opPromote: "v00", opThrow: "t00", opUnhandled: "000", opTry: "000", opJoin: "t00", opInclude: "ttb", opDeclareType: "000", opPrepareUnpack: "t00",
}

func checkInstruction(f *function, pc int, x *instruction, vars []imageSlot, role fnRole) {
	requireImage(int(x.op) < len(operandShape), "unknown opcode")
	shape := operandShape[x.op]
	requireImage(len(shape) == 3, "missing operand schema")
	for i, n := range [3]int{x.a, x.b, x.c} {
		ok := false
		switch shape[i] {
		case '0':
			ok = n == 0
		case 't':
			ok = validReg(f, n) && vars[n] == imageTemporary
		case 'v':
			ok = validReg(f, n) && vars[n] != imageTemporary
		case 'r':
			ok = validReg(f, n)
		case '?':
			ok = n == -1 || validReg(f, n) && vars[n] == imageTemporary
		case 'V':
			ok = n == -1 || validReg(f, n) && vars[n] != imageTemporary
		case 'b':
			ok = n == 0 || n == 1
		case 'j':
			ok = n >= 0 && n <= len(f.code)
			if f.generator {
				ok = ok && (pc < f.bodyStart && n <= f.bodyStart || pc >= f.bodyStart && n >= f.bodyStart)
			}
		case 'd':
			ok = n == 1 || n == -1
		case 'n':
			ok = n >= 0 && n <= maxTokens && n <= len(f.code)-pc
		}
		requireImage(ok, "invalid instruction operand")
	}
	switch x.op {
	case opDeclareType:
		requireImage(role == mainRole, "late declaration outside main")
	case opYield, opYieldFrom:
		requireImage(f.generator && pc >= f.bodyStart, "yield outside generator body")
	case opBranchLT, opBranchLE:
		requireImage(x.a > pc, "invalid comparison branch")
	case opReadPlace, opWrite:
		requireImage(len(x.aux.(*place).path) > 0, "empty access path")
	case opProp, opPropTest:
		field := x.aux.(access)
		requireImage(field.op == "" && (field.name != "" || field.key >= 0), "invalid member")
	case opBinary:
		op := x.aux.(string)
		switch op {
		case "xor", "==", "!=", "<>", "===", "!==", "<=>", ">", ">=", ".", "<<", ">>", "**", "/", "%", "|", "^", "&":
		default:
			invalid("invalid binary operator")
		}
	case opUnary:
		switch x.aux.(string) {
		case "!", "+", "-", "~", "int", "integer", "float", "double", "real", "string", "binary", "bool", "boolean", "array", "object", "print", "clone":
		default:
			invalid("invalid unary operator")
		}
	case opUpdate:
		site := x.aux.(*updateSite)
		requireImage(site.target.base == x.a && (len(site.target.path) > 0 || vars[x.a] != imageTemporary), "invalid update target")
		switch site.op {
		case "+", "-", "*", "/", "%", "**", ".", "&", "|", "^", "<<", ">>":
		default:
			invalid("invalid update operator")
		}
	case opCall:
		s := x.aux.(*callSite)
		requireImage(!s.firstClass || len(s.args) == 0, "invalid callable arguments")
		requireImage(s.dynamic == -1 || validReg(f, s.dynamic) && vars[s.dynamic] == imageTemporary, "invalid dynamic name")
		switch s.op {
		case "call":
			requireImage(s.name != "" && s.target == -1 && s.dynamic == -1, "invalid named call")
		case "new", "dynamic":
			requireImage(validReg(f, s.target) && vars[s.target] == imageTemporary && s.dynamic == -1, "invalid call target")
		case "->", "?->", "::":
			requireImage(validReg(f, s.target) && vars[s.target] == imageTemporary && (s.dynamic >= 0 || s.name != ""), "invalid method target")
		default:
			invalid("invalid call kind")
		}
		for _, a := range s.args {
			requireImage(vars[a.src] == imageTemporary, "invalid argument source")
		}
	case opIter, opNext:
		it := x.aux.(*iterSite)
		requireImage(it.key == -1 || validReg(f, it.key) && vars[it.key] == imageTemporary, "invalid iterator key")
		requireImage(it.byRef == (vars[it.val] != imageTemporary) && it.key != it.val, "invalid iterator value")
		if x.op == opIter {
			requireImage(it.byRef == (x.b == -1) && x.a != it.val && x.a != it.key, "invalid iterator")
		}
	case opGlobal, opPromote:
		slot, ok := f.vars[x.aux.(string)]
		requireImage(ok && slot == x.a, "invalid variable binding")
		if x.op == opPromote {
			requireImage(pc < f.bodyStart && lower(f.name) == "__construct", "unexpected promotion")
		}
	case opCheck:
		requireImage(pc < f.bodyStart, "unexpected parameter check")
	case opTry:
		requireImage(pc >= f.bodyStart, "unexpected handler")
	}
	if role == initRole {
		// A member initializer must not smuggle host calls or new declarations
		// into the class-linking phase.
		switch x.op {
		case opConst, opName, opLoad, opMove, opUnary, opBinary, opAdd, opSub, opMul, opLT, opLE, opJump, opFalse, opTrue,
			opNotNull, opNull, opArray, opPush, opPut, opSpread, opIndex, opClassConst, opReturn, opInstance:
		default:
			invalid("invalid initializer")
		}
	}
}

func checkRegions(f *function) {
	for pc, x := range f.code {
		switch x.op {
		case opTry:
			t := x.aux.(*tryBlock)
			next := pc + 1
			check := func(s span) {
				requireImage(s.lo == next && s.hi > s.lo && s.hi <= len(f.code), "invalid exception span")
				tail := f.code[s.hi-1]
				requireImage(tail.op == opJump && tail.a == s.hi, "invalid exception boundary")
				next = s.hi
			}
			check(t.body)
			for _, h := range t.catches {
				requireImage(h.dest == -1 || validReg(f, h.dest), "invalid exception target")
				check(h.span)
			}
			if t.finally != (span{}) {
				check(t.finally)
			}
			requireImage(t.end == next, "invalid exception exit")
		case opIter:
			requireImage(pc+1 < len(f.code) && f.code[pc+1].op == opNext, "iterator without next")
		case opNext:
			requireImage(pc > 0 && f.code[pc-1].op == opIter && f.code[pc-1].a == x.b && x.a > pc+1 && x.a < len(f.code), "invalid foreach")
			a, b := f.code[pc-1].aux.(*iterSite), x.aux.(*iterSite)
			requireImage(a.key == b.key && a.val == b.val && a.byRef == b.byRef, "inconsistent foreach")
			close := f.code[x.a]
			back := f.code[x.a-1]
			requireImage(close.op == opConst && close.a == x.b && close.aux.(Value).IsNull() && back.op == opJump && back.a == pc, "invalid foreach boundary")
		}
	}
}
