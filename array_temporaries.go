package php

// A temporary can own a PHP container across a call, a suspension or an
// entire foreach body. Reading every register would also keep old values
// alive after break, exception unwinding or reuse of a scratch slot.
type temporaryRoot struct{ slot, start, end uint32 }

// Track unfinished expressions in the same pass over verified instructions
// for both source and loaded code. Positions are one-based. Only keep a
// range if execution can observe the container between its creation and use.
func (f *function) trackTemporaries(g *compileGuard, defs []uint32, boundary, pc uint32, x *instruction) uint32 {
	hold := func(slot int, through bool) {
		if slot < 0 || defs[slot] == 0 {
			return
		}
		start, end := defs[slot]+1, pc-1
		if through {
			end = pc
		} else if start > boundary {
			return
		}
		f.temporaries = append(f.temporaries, temporaryRoot{uint32(slot), start, end})
	}
	switch x.op {
	case opNext:
		// The jump target is the first instruction outside the loop.
		if uint32(x.a) >= pc {
			f.temporaries = append(f.temporaries, temporaryRoot{uint32(x.b), pc, uint32(x.a)})
		}
	case opPush, opPut, opAddRef, opSpread:
		hold(x.a, x.op == opAddRef || x.op == opSpread)
	case opCall:
		site := x.aux.(*callSite)
		hold(site.target, false)
		for i, arg := range site.args {
			if i&255 == 255 {
				g.poll()
			}
			if at := defs[arg.src]; arg.spread && at > 0 && f.code[at-1].op == opPrepareUnpack {
				table(&f.unpacks)[at] = unpackPlan{site: site, index: i}
			}
			hold(arg.src, false)
		}
	case opAdd, opBinary, opIndex, opProp, opPropTest:
		hold(x.b, false)
	}
	switch x.op {
	case opCall, opInclude, opRequire, opNext, opIter, opYield, opYieldFrom,
		opPrepareUnpack, opSpread, opAddRef, opAlias, opWrite, opUpdate,
		opIndex, opReadPlace, opProp, opPropTest, opStatic, opClassConst:
		boundary = pc
	}
	// Only container-producing instructions need a live starting point.
	// An empty literal cannot hold any referenced member before its first
	// insertion. Member writes extend the lifetime of the original table.
	switch x.op {
	case opPush, opPut, opAddRef, opSpread, opPrepareUnpack, opCall, opLoad,
		opMove, opAdd, opIndex, opReadPlace, opProp, opStatic, opClassConst,
		opInclude, opRequire, opYield, opYieldFrom, opClosure, opUnary, opName:
		defs[x.a] = pc
	default:
		if operandShape[x.op][0] == 't' {
			defs[x.a] = 0
		}
	}
	return boundary
}
