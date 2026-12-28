package php

import "strconv"

func (c *compiler) block(stmts []*stmt) {
	for _, s := range stmts {
		c.statement(s)
	}
}
func (c *compiler) startLoop() { c.loops = append(c.loops, &loop{}) }
func (c *compiler) endLoop(next int) {
	i := len(c.loops) - 1
	l := c.loops[i]
	c.loops = c.loops[:i]
	for _, j := range l.breaks {
		c.patch(j)
	}
	for _, j := range l.continues {
		c.fn.code[j].a = next
	}
}
func (c *compiler) statement(s *stmt) {
	start := c.live
	defer func() { c.live = start }()
	line := s.line
	switch s.op {
	case ";":
	case "{":
		c.block(s.body)
	case "expr":
		c.discard(s.x)
	case "echo":
		for _, e := range s.list {
			v := c.expression(e)
			c.emit(opEcho, e.line, v, 0, 0, nil)
		}
	case "return":
		v := -1
		if s.x != nil {
			v = c.expression(s.x)
		}
		c.emit(opReturn, line, v, 0, 0, nil)
	case "if":
		no := c.branchFalse(s.x, line)
		c.block(s.body)
		if len(s.other) > 0 {
			end := c.jump(line)
			c.patch(no)
			c.block(s.other)
			c.patch(end)
		} else {
			c.patch(no)
		}
	case "break", "continue":
		level, _ := strconv.Atoi(s.name)
		if level > len(c.loops) {
			syntax(line, 0, "%s outside loop", s.op)
		}
		target := c.loops[len(c.loops)-level]
		j := c.jump(line)
		if s.op == "break" {
			target.breaks = append(target.breaks, j)
		} else {
			target.continues = append(target.continues, j)
		}
	case "while", "do", "for":
		c.startLoop()
		cond := s.x
		if s.op == "for" {
			c.expression(s.x)
			cond = s.y
		}
		head := c.pc()
		exit := -1
		if s.op != "do" {
			exit = c.branchFalse(cond, line)
		}
		c.block(s.body)
		next := c.pc()
		if s.op == "for" {
			for _, arg := range s.z.args {
				c.discard(arg.value)
			}
		}
		if s.op == "do" {
			v := c.expression(cond)
			c.emit(opTrue, line, head, v, 0, nil)
		} else {
			c.emit(opJump, line, head, 0, 0, nil)
		}
		if exit >= 0 {
			c.patch(exit)
		}
		c.endLoop(next)
	case "foreach":
		site := &iterSite{key: -1, byRef: s.name == "ref"}
		v := -1
		if site.byRef {
			if s.z.op != "var" || s.z.name == "this" {
				syntax(line, 0, "foreach by reference needs a variable")
			}
			// A temporary array is itself a writable container. Keep it in
			// a live register for the duration of the reference traversal.
			base := s.x
			for base.op == "index" {
				base = base.x
			}
			if assignable(base) {
				site.source = c.location(s.x)
			} else {
				site.source = &place{base: c.expression(s.x)}
			}
			site.val = c.slot(s.z.name)
		} else {
			v = c.expression(s.x)
			site.val = c.temp()
		}
		if s.y != nil {
			site.key = c.temp()
		}
		it := c.temp()
		c.emit(opIter, line, it, v, 0, site)
		c.startLoop()
		head := c.emit(opNext, line, 0, it, 0, site)
		if s.y != nil {
			c.assignTo(s.y, site.key)
		}
		if !site.byRef {
			c.assignTo(s.z, site.val)
		}
		c.block(s.body)
		c.emit(opJump, line, head, 0, 0, nil)
		c.patch(head)
		c.endLoop(head)
		c.emit(opConst, line, it, 0, 0, Null())
	case "switch":
		c.startLoop()
		v := c.expression(s.x)
		jumps := make([]int, len(s.body))
		for i, arm := range s.body {
			if arm.x == nil {
				continue
			}
			k := c.expression(arm.x)
			check := c.temp()
			c.emit(opBinary, arm.line, check, v, k, "==")
			jumps[i] = c.emit(opTrue, arm.line, 0, check, 0, nil)
		}
		fallback := c.jump(line)
		for i, arm := range s.body {
			if arm.x == nil {
				c.patch(fallback)
				fallback = -1
			} else {
				c.patch(jumps[i])
			}
			c.block(arm.body)
		}
		if fallback >= 0 {
			c.patch(fallback)
		}
		c.endLoop(c.pc())
	case "global", "static", "const":
		for _, e := range s.list {
			switch s.op {
			case "global":
				if e.name == "this" {
					syntax(line, 0, "cannot global $this")
				}
				c.emit(opGlobal, line, c.slot(e.name), 0, 0, e.name)
			case "static":
				if e.name == "this" {
					syntax(line, 0, "invalid static $this")
				}
				slot := c.slot(e.name)
				j := c.emit(opStaticLocal, line, 0, slot, 0, nil)
				if e.x != nil {
					v := c.expression(e.x)
					c.emit(opMove, line, slot, v, 0, nil)
				}
				c.patch(j)
			case "const":
				v := c.expression(e.x)
				c.emit(opDefine, line, v, 0, 0, e.name)
			}
		}
	case "function":
		c.emit(opDeclare, line, 0, 0, 0, c.compileFunction(s.fn))
	case "class":
		c.emit(opDeclare, line, 0, 0, 0, c.compileClass(s.class))
	case "unset":
		for _, e := range s.list {
			l := c.location(e)
			c.emit(opUnset, line, 0, 0, 0, l)
		}
	case "try":
		t := &tryBlock{}
		c.emit(opTry, line, 0, 0, 0, t)
		// A jump to the end of a protected range must be distinguishable
		// from fallthrough into a catch/finally. Reserve a final no-op.
		region := func(body []*stmt) span {
			lo := c.pc()
			c.block(body)
			c.emit(opJump, line, c.pc()+1, 0, 0, nil)
			return span{lo, c.pc()}
		}
		t.body = region(s.body)
		for _, arm := range s.other {
			if arm.op == "finally" {
				t.finally = region(arm.body)
				continue
			}
			h := handler{typ: arm.name, dest: -1}
			if arm.x != nil {
				if arm.x.name == "this" {
					syntax(line, 0, "invalid catch variable")
				}
				h.dest = c.slot(arm.x.name)
			}
			h.span = region(arm.body)
			t.catches = append(t.catches, h)
		}
		t.end = c.pc()
	default:
		syntax(line, 0, "unsupported statement %s", s.op)
	}
}
