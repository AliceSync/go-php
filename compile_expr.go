package php

import "strings"

func (c *compiler) classExpr(e *expr) int {
	if e.op == "name" {
		return c.literal(String(e.name), e.line)
	}
	return c.expression(e)
}
func assignable(e *expr) bool {
	switch e.op {
	case "var", "->", "staticProp", "index":
		return true
	}
	return false
}
func (c *compiler) location(e *expr) *place {
	if e.op == "var" {
		if e.name == "this" {
			syntax(e.line, 0, "cannot reassign $this")
		}
		return &place{base: c.slot(e.name)}
	}
	if !assignable(e) {
		syntax(e.line, 0, "expression is not writable")
	}
	var chain []*expr
	for e.op == "index" || e.op == "->" {
		chain = append(chain, e)
		e = e.x
		if len(chain) > maxNesting {
			syntax(e.line, 0, "assignment path too long")
		}
	}
	l := &place{}
	switch e.op {
	case "var":
		l.base = c.slot(e.name)
	case "staticProp":
		l.base = c.classExpr(e.x)
		l.path = append(l.path, access{op: "static", name: e.name})
	default:
		if len(chain) == 0 || chain[len(chain)-1].op != "->" || e.op == "?->" {
			syntax(e.line, 0, "cannot write to temporary")
		}
		l.base = c.expression(e)
	}
	for i := len(chain) - 1; i >= 0; i-- {
		x := chain[i]
		a := access{op: x.op, name: x.name, key: -1}
		if x.y != nil {
			a.key = c.expression(x.y)
			if a.op == "->" {
				c.emit(opUnary, x.line, a.key, a.key, 0, "string")
			}
		}
		l.path = append(l.path, a)
	}
	return l
}
func (c *compiler) store(line int, l *place, v int) {
	if len(l.path) == 0 {
		c.emit(opMove, line, l.base, v, 0, nil)
	} else if len(l.path) == 1 && l.path[0].op == "index" && l.path[0].key < 0 {
		c.emit(opAppend, line, l.base, v, 0, nil)
	} else {
		c.emit(opWrite, line, v, 0, 0, l)
	}
}
func (c *compiler) assignTo(e *expr, v int) {
	if e.op == "array" || e.op == "list" {
		c.destructure(e, v, 0)
	} else {
		c.store(e.line, c.location(e), v)
	}
}
func (c *compiler) destructure(e *expr, v, depth int) {
	if depth > maxNesting {
		syntax(e.line, 0, "destructuring too deep")
	}
	for i, a := range e.args {
		if a.value == nil {
			continue
		}
		if a.spread || a.ref {
			syntax(e.line, 0, "spread or reference in destructuring")
		}
		var k int
		if a.key != nil {
			k = c.expression(a.key)
		} else {
			k = c.literal(Int(int64(i)), e.line)
		}
		dst := c.temp()
		c.emit(opIndex, e.line, dst, v, k, nil)
		if a.value.op == "array" || a.value.op == "list" {
			c.destructure(a.value, dst, depth+1)
		} else {
			c.assignTo(a.value, dst)
		}
	}
}
func (c *compiler) readPlace(line int, l *place, quiet bool) int {
	out := c.temp()
	if len(l.path) == 0 {
		c.emit(opLoad, line, out, l.base, 0, nil)
	} else {
		c.emit(opReadPlace, line, out, asInt(quiet), 0, l)
	}
	return out
}
func (c *compiler) assign(e *expr, discard bool) int {
	line := e.line
	if e.x.op == "list" || e.x.op == "array" {
		if e.name != "=" {
			syntax(line, 0, "invalid list assignment")
		}
		v := c.expression(e.y)
		c.assignTo(e.x, v)
		if !discard {
			c.emit(opLoad, line, v, v, 0, nil)
		}
		return v
	}
	l := c.location(e.x)
	switch e.name {
	case "=&":
		rhs := c.location(e.y)
		c.emit(opAlias, line, 0, 0, 0, [2]*place{l, rhs})
	case "=":
		if discard && e.x.op == "var" && e.y.op == "array" && len(e.y.args) == 0 {
			c.emit(opEmptyArray, line, l.base, 0, 0, nil)
			return -1
		}
		v := c.expression(e.y)
		c.store(line, l, v)
		if !discard {
			c.emit(opLoad, line, v, v, 0, nil)
		}
		return v
	case "??=":
		dst := c.readPlace(line, l, true)
		j := c.emit(opNotNull, line, 0, dst, 0, nil)
		v := c.expression(e.y)
		c.store(line, l, v)
		if !discard {
			c.emit(opLoad, line, dst, v, 0, nil)
		}
		c.patch(j)
		return dst
	default:
		v := c.expression(e.y)
		c.emit(opUpdate, line, l.base, v, 0, &updateSite{l, strings.TrimSuffix(e.name, "=")})
	}
	if discard {
		return -1
	}
	return c.readPlace(line, l, false)
}
func (c *compiler) arguments(args []item) []callArg {
	out := make([]callArg, 0, len(args))
	for i, a := range args {
		arg := callArg{spread: a.spread, name: a.name}
		if assignable(a.value) && a.value.name != "this" && simplePath(a.value) {
			arg.ref = c.location(a.value)
			arg.src = c.readPlace(a.value.line, arg.ref, false)
		} else {
			arg.src = c.expression(a.value)
		}
		// A final spread is consumed directly by CALL. Earlier generators
		// must run before evaluating the next argument expression.
		if arg.spread && i+1 < len(args) {
			c.emit(opPrepareUnpack, a.value.line, arg.src, 0, 0, nil)
		}
		out = append(out, arg)
	}
	return out
}
func simplePath(e *expr) bool {
	for e.op == "index" || e.op == "->" {
		if e.op == "index" && e.y == nil {
			return false
		}
		e = e.x
	}
	return e.op == "var" || e.op == "staticProp"
}

// purePath can be read in one operation. Intermediate arrays are borrowed,
// so indexing alone never forces a copy on the next write.
func purePath(e *expr) bool {
	for e.op == "index" || e.op == "->" {
		if e.y == nil && e.op == "index" {
			return false
		}
		if e.y != nil && e.y.op != "lit" && e.y.op != "var" {
			return false
		}
		e = e.x
	}
	return e.op == "var" || e.op == "staticProp"
}
func (c *compiler) expression(e *expr) int { return c.eval(e, false) }
func (c *compiler) eval(e *expr, quiet bool) int {
	c.depth++
	defer func() { c.depth-- }()
	if c.depth > maxNesting*2 {
		syntax(e.line, 0, "expression nesting too deep")
	}
	line := e.line
	switch e.op {
	case "lit":
		return c.literal(e.val, line)
	case "yield", "yieldFrom":
		if c.fn.name == "{main}" || c.fn.name == "{initializer}" {
			syntax(line, 0, "yield outside function")
		}
		c.fn.generator = true
		dst := c.temp()
		key, value := -1, -1
		if e.y != nil {
			key = c.expression(e.y)
		}
		if e.x != nil {
			value = c.expression(e.x)
		}
		if e.op == "yieldFrom" {
			c.emit(opYieldFrom, line, dst, value, 0, nil)
		} else {
			c.emit(opYield, line, dst, key, value, nil)
		}
		return dst
	case "require", "require_once", "require_one", "include", "include_once":
		name := c.expression(e.x)
		dst := c.temp()
		op := opRequire
		if e.op == "include" || e.op == "include_once" {
			op = opInclude
		}
		c.emit(op, line, dst, name, asInt(e.op != "require" && e.op != "include"), nil)
		return dst
	case "name":
		dst := c.temp()
		c.emit(opName, line, dst, 0, 0, [2]string{e.name, e.fallback})
		return dst
	case "var":
		dst := c.temp()
		c.emit(opLoad, line, dst, c.slot(e.name), 0, nil)
		return dst
	case "sequence":
		out := -1
		for i, a := range e.args {
			if i == len(e.args)-1 {
				out = c.expression(a.value)
			} else {
				c.discard(a.value)
			}
		}
		return out
	case "binary":
		return c.binary(e)
	case "assign":
		return c.assign(e, false)
	case "pre", "post":
		l := c.location(e.x)
		dst := c.temp()
		delta := 1
		if e.name == "--" {
			delta = -1
		}
		c.emit(opInc, line, dst, delta, asInt(e.op == "post"), l)
		return dst
	case "unary":
		x := c.expression(e.x)
		dst := c.temp()
		c.emit(opUnary, line, dst, x, 0, e.name)
		return dst
	case "throw":
		x := c.expression(e.x)
		c.emit(opThrow, line, x, 0, 0, nil)
		return x
	case "array":
		dst := c.temp()
		c.emit(opArray, line, dst, len(e.args), 0, nil)
		for _, a := range e.args {
			if a.value == nil {
				syntax(line, 0, "empty array element")
			}
			if a.ref {
				k := -1
				if a.key != nil {
					k = c.expression(a.key)
				}
				c.emit(opAddRef, line, dst, k, 0, c.location(a.value))
				continue
			}
			if a.key != nil {
				k := c.expression(a.key)
				v := c.expression(a.value)
				c.emit(opPut, line, dst, k, v, nil)
			} else {
				v := c.expression(a.value)
				op := opPush
				if a.spread {
					op = opSpread
				}
				c.emit(op, line, dst, v, 0, nil)
			}
		}
		return dst
	case "interpolate":
		dst := c.temp()
		regs := make([]int, len(e.args))
		for i, a := range e.args {
			regs[i] = c.expression(a.value)
		}
		c.emit(opJoin, line, dst, 0, 0, regs)
		return dst
	case "isset", "empty":
		dst := c.temp()
		var end []int
		for i, a := range e.args {
			v := a.value
			if v.op == "->" && simplePath(v) {
				base := c.eval(v.x, true)
				field := access{name: v.name, key: -1}
				if v.y != nil {
					field.key = c.expression(v.y)
				}
				c.emit(opPropTest, line, dst, base, asInt(e.op == "empty"), field)
				if i+1 < len(e.args) {
					end = append(end, c.emit(opFalse, line, 0, dst, 0, nil))
				}
				continue
			}
			x := c.eval(a.value, true)
			if e.op == "empty" {
				c.emit(opUnary, line, dst, x, 0, "!")
			} else {
				c.emit(opIsset, line, dst, x, 0, nil)
				if i+1 < len(e.args) {
					end = append(end, c.emit(opFalse, line, 0, dst, 0, nil))
				}
			}
		}
		for _, j := range end {
			c.patch(j)
		}
		return dst
	case "?:":
		cond := c.expression(e.x)
		dst := c.temp()
		j := c.emit(opFalse, line, 0, cond, 0, nil)
		yes := cond
		if e.y != nil {
			yes = c.expression(e.y)
		}
		c.emit(opMove, line, dst, yes, 0, nil)
		end := c.jump(line)
		c.patch(j)
		no := c.expression(e.z)
		c.emit(opMove, line, dst, no, 0, nil)
		c.patch(end)
		return dst
	case "match":
		return c.match(e)
	case "index", "->", "?->", "::", "staticProp", "call", "new":
		if (e.op == "index" || e.op == "->") && purePath(e) {
			return c.readPlace(line, c.location(e), quiet)
		}
		if e.op == "call" && e.x.op == "name" && len(e.args) == 1 && e.args[0].name == "" && !e.args[0].spread && e.args[0].value.op == "var" {
			switch name := lower(e.x.name); name {
			case "count":
				dst := c.temp()
				c.emit(opCount, line, dst, c.slot(e.args[0].value.name), 0, nil)
				return dst
			case "sort", "rsort":
				// Only the single-variable, zero-flag form may borrow an
				// unshared array. Other forms use ordinary argument evaluation.
				if e.args[0].value.name != "this" {
					dst := c.temp()
					slot := c.slot(e.args[0].value.name)
					site := &callSite{name: name, args: []callArg{{ref: &place{base: slot}}}}
					c.emit(opSort, line, dst, slot, 0, site)
					return dst
				}
			}
		}
		var jumps []int
		dst := c.chain(e, quiet, &jumps)
		if len(jumps) > 0 {
			end := c.jump(line)
			for _, j := range jumps {
				c.patch(j)
			}
			c.emit(opConst, line, dst, 0, 0, Null())
			c.patch(end)
		}
		return dst
	case "closure":
		f := c.compileFunction(e.fn)
		site := &closureSite{fn: f, static: e.fn.static}
		for _, cap := range f.captures {
			site.slots = append(site.slots, c.slot(cap.name))
		}
		dst := c.temp()
		c.emit(opClosure, line, dst, 0, 0, site)
		return dst
	default:
		syntax(line, 0, "unsupported expression %s", e.op)
	}
	return 0
}

func (c *compiler) chain(e *expr, quiet bool, jumps *[]int) int {
	c.depth++
	defer func() { c.depth-- }()
	if c.depth > maxNesting*2 || len(*jumps) > maxNesting {
		syntax(e.line, 0, "null-safe chain too long")
	}
	line := e.line
	dst := c.temp()
	switch e.op {
	case "index":
		if e.y == nil {
			syntax(line, 0, "cannot read []")
		}
		base := c.chain(e.x, quiet, jumps)
		k := c.expression(e.y)
		c.emit(opIndex, line, dst, base, k, quiet)
	case "->", "?->":
		base := c.chain(e.x, quiet, jumps)
		if e.op == "?->" {
			*jumps = append(*jumps, c.emit(opNull, line, 0, base, 0, nil))
		}
		a := access{name: e.name, key: -1}
		if e.y != nil {
			a.key = c.expression(e.y)
		}
		c.emit(opProp, line, dst, base, asInt(quiet), a)
	case "::", "staticProp":
		// Preserve the source spelling of Foo::class. All other literal
		// class lookups are case-insensitive and can be normalized once.
		var base int
		if e.x.op == "name" && (e.op != "::" || lower(e.name) != "class") {
			base = c.literal(String(lower(e.x.name)), e.x.line)
		} else {
			base = c.classExpr(e.x)
		}
		op := opClassConst
		if e.op == "staticProp" {
			op = opStatic
		}
		if e.y != nil {
			syntax(line, 0, "dynamic class constant unsupported")
		}
		c.emit(op, line, dst, base, asInt(quiet), e.name)
	case "call", "new":
		site := &callSite{firstClass: e.firstClass, op: e.op, dynamic: -1, target: -1}
		x := e.x
		switch {
		case e.op == "new":
			site.target = c.classExpr(x)
		case x.op == "name":
			site.name = lower(x.name)
			site.fallback = lower(x.fallback)
		case x.op == "->" || x.op == "?->" || x.op == "::":
			site.op = x.op
			site.name = x.name
			if x.op == "::" {
				site.target = c.classExpr(x.x)
			} else {
				site.target = c.chain(x.x, quiet, jumps)
			}
			if x.op == "?->" {
				*jumps = append(*jumps, c.emit(opNull, line, 0, site.target, 0, nil))
			}
			if x.y != nil {
				site.dynamic = c.expression(x.y)
			}
		default:
			site.op = "dynamic"
			site.target = c.chain(x, quiet, jumps)
		}
		site.args = c.arguments(e.args)
		c.emit(opCall, line, dst, 0, 0, site)
	default:
		return c.eval(e, quiet)
	}
	return dst
}
func (c *compiler) binary(e *expr) int {
	line := e.line
	name := e.name
	a := c.eval(e.x, name == "??")
	dst := c.temp()
	switch name {
	case "??":
		c.emit(opMove, line, dst, a, 0, nil)
		j := c.emit(opNotNull, line, 0, a, 0, nil)
		b := c.expression(e.y)
		c.emit(opMove, line, dst, b, 0, nil)
		c.patch(j)
	case "&&", "and", "||", "or":
		c.emit(opUnary, line, dst, a, 0, "bool")
		op := opFalse
		if name == "||" || name == "or" {
			op = opTrue
		}
		j := c.emit(op, line, 0, dst, 0, nil)
		b := c.expression(e.y)
		c.emit(opUnary, line, dst, b, 0, "bool")
		c.patch(j)
	case "instanceof":
		b := c.classExpr(e.y)
		c.emit(opInstance, line, dst, a, b, nil)
	default:
		b := c.expression(e.y)
		op := opBinary
		switch name {
		case "+":
			op = opAdd
		case "-":
			op = opSub
		case "*":
			op = opMul
		case "<":
			op = opLT
		case "<=":
			op = opLE
		}
		c.emit(op, line, dst, a, b, name)
	}
	return dst
}
func (c *compiler) match(e *expr) int {
	line := e.line
	v := c.expression(e.x)
	dst := c.temp()
	var defaults *expr
	var end []int
	for _, arm := range e.args {
		if arm.key == nil {
			defaults = arm.value
			continue
		}
		var match []int
		for _, a := range arm.key.args {
			k := c.expression(a.value)
			cond := c.temp()
			c.emit(opBinary, line, cond, v, k, "===")
			match = append(match, c.emit(opTrue, line, 0, cond, 0, nil))
		}
		next := c.jump(line)
		for _, j := range match {
			c.patch(j)
		}
		result := c.expression(arm.value)
		c.emit(opMove, line, dst, result, 0, nil)
		end = append(end, c.jump(line))
		c.patch(next)
	}
	if defaults == nil {
		c.emit(opUnhandled, line, 0, 0, 0, nil)
	} else {
		result := c.expression(defaults)
		c.emit(opMove, line, dst, result, 0, nil)
	}
	for _, j := range end {
		c.patch(j)
	}
	return dst
}

// Fuse a simple variable comparison with its conditional jump. The VM
// still charges the cost of two loads, a comparison, and a branch.
func (c *compiler) branchFalse(e *expr, line int) int {
	if e.op == "sequence" && len(e.args) == 1 {
		e = e.args[0].value
	}
	if e.op == "binary" && (e.name == "<" || e.name == "<=") && e.x.op == "var" {
		op := opBranchLT
		if e.name == "<=" {
			op = opBranchLE
		}
		if e.y.op == "lit" && e.y.val.kind == KindInt {
			return c.emit(op, e.line, 0, c.slot(e.x.name), -1, e.y.val.n)
		}
		if e.y.op == "var" {
			return c.emit(op, e.line, 0, c.slot(e.x.name), c.slot(e.y.name), nil)
		}
	}
	if v := c.expression(e); v >= 0 {
		return c.emit(opFalse, line, 0, v, 0, nil)
	}
	return -1
}

func (c *compiler) discard(e *expr) {
	if (e.op == "pre" || e.op == "post") && e.x.op == "var" && e.x.name != "this" {
		delta := 1
		if e.name == "--" {
			delta = -1
		}
		c.emit(opIncSlot, e.line, c.slot(e.x.name), delta, 0, nil)
		return
	}
	if e.op == "assign" && e.name == "+=" && e.x.op == "var" && e.x.name != "this" && e.y.op == "var" {
		c.emit(opAddSlot, e.line, c.slot(e.x.name), c.slot(e.y.name), 0, nil)
	} else if e.op == "assign" {
		c.assign(e, true)
	} else {
		c.expression(e)
	}
}
