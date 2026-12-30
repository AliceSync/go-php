package php

import (
	"strconv"
)

type expr struct {
	firstClass bool
	fallback   string
	op, name   string
	line       int
	val        Value
	x, y, z    *expr
	args       []item
	fn         *funcSyntax
	grouped    bool
}
type item struct {
	ref        bool
	key, value *expr
	spread     bool
	name       string
}
type stmt struct {
	op, name    string
	line        int
	x, y, z     *expr
	body, other []*stmt
	list        []*expr
	fn          *funcSyntax
	class       *classSyntax
}
type capture struct {
	name string
	ref  bool
	slot uint32 // compiler-derived destination in the closure, never serialized
}
type param struct {
	name, typ, visibility   string
	variadic, ref, readonly bool
	def                     *expr
}
type funcSyntax struct {
	name, ret     string
	line          int
	params        []param
	captures      []capture
	static, arrow bool
	body          []*stmt
}
type memberSyntax struct {
	enumCase                                    bool
	name, typ, access                           string
	static, constant, final, abstract, readonly bool
	def                                         *expr
	fn                                          *funcSyntax
	line                                        int
}
type classSyntax struct {
	backing                   string
	name, parent              string
	kind                      string
	final, abstract, readonly bool
	interfaces, traits        []string
	members                   []memberSyntax
	line                      int
}
type parser struct {
	guard      *compileGuard
	ns         namespace
	tokens     []token
	pos, depth int
	nameBytes  int
	fileName   string
	magic      magicScope
	strict     bool
}

func (p *parser) at(offset int) token {
	if p.pos+offset >= len(p.tokens) {
		return p.tokens[len(p.tokens)-1]
	}
	return p.tokens[p.pos+offset]
}
func (p *parser) peek() token { return p.at(0) }
func (p *parser) take() token {
	t := p.peek()
	if t.kind == "#end" {
		p.err("unexpected end of input")
	}
	p.pos++
	if p.pos&255 == 0 {
		p.guard.poll()
	}
	return t
}
func (p *parser) eat(kind string) bool {
	if !p.peek().is(kind) {
		return false
	}
	p.take()
	return true
}
func (p *parser) expect(kind string) token {
	if !p.peek().is(kind) {
		p.err("expected %s, got %.60q", kind, p.peek().raw)
	}
	return p.take()
}
func (p *parser) err(format string, args ...any) {
	t := p.peek()
	syntax(t.line, t.col, format, args...)
}
func (p *parser) enter() {
	p.depth++
	if p.depth > maxNesting {
		p.err("nesting too deep")
	}
}
func (p *parser) leave()           { p.depth-- }
func (p *parser) id() string       { return p.expect("#id").raw }
func (p *parser) variable() string { return p.expect("#var").raw[1:] }

func (p *parser) signature(line int, name string, arrow, static, abstract bool) *funcSyntax {
	outer := p.magic
	defer func() { p.magic = outer }()
	if name == "" {
		p.enterClosure(line)
	} else {
		p.magic.function = name
	}
	f := &funcSyntax{name: name, line: line, arrow: arrow, static: static}
	seen := map[string]bool{}
	p.expect("(")
	for !p.eat(")") {
		var arg param
		if p.peek().is("public") || p.peek().is("protected") || p.peek().is("private") {
			if lower(name) != "__construct" {
				p.err("property promotion outside constructor")
			}
			arg.visibility = p.take().word()
			arg.readonly = p.eat("readonly")
		}
		if p.peek().kind == "#id" || p.peek().is("?") || p.peek().is("\\") || p.peek().is("(") {
			arg.typ = p.typeName()
		}
		arg.ref = p.eat("&")
		arg.variadic = p.eat("...")
		if arg.variadic && arg.ref {
			p.err("variadic reference parameters unsupported")
		}
		arg.name = p.variable()
		if seen[arg.name] || arg.name == "this" {
			p.err("invalid or duplicate parameter $%s", arg.name)
		}
		seen[arg.name] = true
		if p.eat("=") {
			if arg.variadic {
				p.err("variadic parameter cannot have a default")
			}
			arg.def = p.expression(0)
		}
		f.params = append(f.params, arg)
		if !p.eat(",") {
			p.expect(")")
			break
		}
		if arg.variadic && !p.peek().is(")") {
			p.err("variadic parameter must be last")
		}
	}
	if name == "" && !arrow && p.eat("use") {
		p.expect("(")
		for !p.eat(")") {
			c := capture{ref: p.eat("&"), name: p.variable()}
			if seen[c.name] || c.name == "this" {
				p.err("invalid closure capture $%s", c.name)
			}
			seen[c.name] = true
			f.captures = append(f.captures, c)
			if !p.eat(",") {
				p.expect(")")
				break
			}
		}
	}
	if p.eat(":") {
		f.ret = p.typeName()
	}
	if abstract {
		p.expect(";")
	} else if arrow {
		p.expect("=>")
		f.body = []*stmt{{op: "return", line: line, x: p.expression(0)}}
	} else {
		f.body = p.block()
	}
	return f
}
func (p *parser) classDecl(line int, kind string, final, abstract, readonly bool) *classSyntax {
	c := &classSyntax{name: p.declared(classImport), line: line, kind: kind, final: final, abstract: abstract, readonly: readonly}
	outer := p.magic
	defer func() { p.magic = outer }()
	p.magic = magicScope{class: c}
	if kind == "enum" {
		c.final = true
		if p.eat(":") {
			c.backing = lower(p.id())
			if c.backing != "int" && c.backing != "string" {
				p.err("enum backing type must be int or string")
			}
		}
	}
	if kind == "class" && p.eat("extends") {
		c.parent = p.className()
	}
	if kind == "interface" && p.eat("extends") || (kind == "class" || kind == "enum") && p.eat("implements") {
		for {
			c.interfaces = append(c.interfaces, p.className())
			if !p.eat(",") {
				break
			}
		}
	}
	p.expect("{")
	names := map[string]bool{}
	for !p.eat("}") {
		if kind == "enum" && p.eat("case") {
			m := memberSyntax{name: p.id(), line: p.peek().line, enumCase: true, constant: true, access: "public", final: true}
			if names["const:"+m.name] {
				p.err("duplicate enum case %s", m.name)
			}
			names["const:"+m.name] = true
			if p.eat("=") {
				if c.backing == "" {
					p.err("unit enum cannot have backing values")
				}
				m.def = p.expression(0)
			} else if c.backing != "" {
				p.err("backed case requires a value")
			}
			p.expect(";")
			c.members = append(c.members, m)
			continue
		}
		if kind != "interface" && p.eat("use") {
			for {
				c.traits = append(c.traits, p.className())
				if !p.eat(",") {
					break
				}
			}
			p.expect(";")
			continue
		}
		m := memberSyntax{line: p.peek().line}
		for {
			switch p.peek().word() {
			case "var", "public", "private", "protected":
				if m.access != "" {
					p.err("conflicting access modifiers")
				}
				m.access = p.take().word()
				if m.access == "var" {
					m.access = "public"
				}
			case "static":
				p.take()
				m.static = true
			case "final":
				p.take()
				m.final = true
			case "readonly":
				p.take()
				m.readonly = true
			case "abstract":
				p.take()
				m.abstract = true
			default:
				goto modsDone
			}
		}
	modsDone:
		if m.access == "" {
			m.access = "public"
		}
		if p.eat("function") {
			m.name = p.id()
			m.abstract = m.abstract || kind == "interface"
			if m.readonly || m.abstract && (m.access == "private" || m.final || kind == "class" && !abstract) || kind == "interface" && m.access != "public" {
				p.err("invalid method modifiers")
			}
			m.fn = p.signature(m.line, m.name, false, m.static, m.abstract)
			n := "method:" + lower(m.name)
			if names[n] {
				p.err("duplicate method %s", m.name)
			}
			names[n] = true
			c.members = append(c.members, m)
			continue
		}
		m.constant = p.eat("const")
		if m.abstract || !m.constant && kind == "interface" {
			p.err("invalid member declaration")
		}
		if !m.constant {
			m.readonly = m.readonly || readonly
		}
		if m.constant && !p.at(1).is("=") {
			m.typ = p.typeName()
		}
		if !m.constant && !p.peek().is("#var") {
			m.typ = p.typeName()
		}
		if m.readonly && (m.typ == "" || m.static || m.constant) {
			p.err("readonly properties must be typed and non-static")
		}
		for {
			m.def = nil
			n := "prop:"
			if m.constant {
				m.name = p.id()
				n = "const:"
			} else {
				m.name = p.variable()
			}
			if names[n+m.name] {
				p.err("duplicate member %s", m.name)
			}
			names[n+m.name] = true
			if p.eat("=") {
				if m.readonly {
					p.err("readonly property cannot have default")
				}
				m.def = p.expression(0)
			} else if m.constant {
				p.err("class constant requires a value")
			}
			c.members = append(c.members, m)
			if !p.eat(",") {
				break
			}
		}
		p.expect(";")
	}
	return c
}
func (p *parser) block() []*stmt { p.expect("{"); b := p.until("}"); p.expect("}"); return b }
func (p *parser) until(stop ...string) []*stmt {
	var out []*stmt
	for {
		for _, s := range stop {
			if p.peek().is(s) {
				return out
			}
		}
		out = append(out, p.statement())
	}
}
func (p *parser) one() []*stmt {
	if p.peek().is("{") {
		p.enter()
		defer p.leave()
		return p.block()
	}
	return []*stmt{p.statement()}
}
func (p *parser) condition() *expr { p.expect("("); e := p.expression(0); p.expect(")"); return e }
func (p *parser) sequence(end string) *expr {
	e := &expr{op: "sequence", line: p.peek().line}
	if !p.peek().is(end) {
		for {
			e.args = append(e.args, item{value: p.expression(0)})
			if !p.eat(",") {
				break
			}
		}
	}
	p.expect(end)
	return e
}
func (p *parser) loopBody(end string) []*stmt {
	if !p.eat(":") {
		return p.one()
	}
	b := p.until(end)
	p.expect(end)
	p.expect(";")
	return b
}
func (p *parser) ifStmt(s *stmt, alt bool) {
	p.enter()
	defer p.leave()
	s.op = "if"
	if s.x == nil {
		s.x = p.condition()
	}
	if alt {
		p.expect(":")
		s.body = p.until("elseif", "else", "endif")
	} else {
		s.body = p.one()
	}
	if p.eat("elseif") {
		next := &stmt{line: p.peek().line}
		p.ifStmt(next, alt)
		s.other = []*stmt{next}
	} else {
		if p.eat("else") {
			if alt {
				p.expect(":")
				s.other = p.until("endif")
			} else {
				s.other = p.one()
			}
		}
		if alt {
			p.expect("endif")
			p.expect(";")
		}
	}
}
func (p *parser) statement() *stmt {
	p.enter()
	defer p.leave()
	t := p.peek()
	s := &stmt{op: t.word(), line: t.line}
	switch s.op {
	case "#html":
		p.take()
		s.op = "echo"
		s.list = []*expr{lit(String(t.raw), t.line)}
		return s
	case ";":
		p.take()
		return s
	case "{":
		s.body = p.block()
		return s
	case "declare":
		p.take()
		p.expect("(")
		p.expect("strict_types")
		p.expect("=")
		n := p.expect("#num")
		if n.raw != "0" && n.raw != "1" {
			p.err("strict_types must be 0 or 1")
		}
		p.strict = n.raw == "1"
		p.expect(")")
	case "function":
		if p.at(1).kind != "#id" {
			goto expression
		}
		p.take()
		// Named functions nested in a method have no enclosing class.
		outer := p.magic
		p.magic = magicScope{}
		s.fn = p.signature(t.line, p.declared(functionImport), false, false, false)
		p.magic = outer
		return s
	case "final", "abstract", "readonly", "class", "trait", "interface":
		final, abstract, ro := false, false, false
		for p.peek().is("final") || p.peek().is("abstract") || p.peek().is("readonly") {
			switch p.take().word() {
			case "final":
				final = true
			case "abstract":
				abstract = true
			case "readonly":
				ro = true
			}
		}
		kind := p.take().word()
		if kind != "class" && (kind != "trait" && kind != "interface" || final || abstract || ro) || abstract && final {
			p.err("invalid class modifiers")
		}
		s.op = "class"
		s.class = p.classDecl(t.line, kind, final, abstract, ro)
		return s
	case "enum":
		p.take()
		s.op = "class"
		s.class = p.classDecl(t.line, "enum", true, false, false)
		return s
	case "namespace", "use", "goto", "__halt_compiler":
		p.err("unsupported declaration or statement %.60q", t.raw)
	case "if":
		p.take()
		s.x = p.condition()
		alt := p.peek().is(":")
		p.ifStmt(s, alt)
		return s
	case "while":
		p.take()
		s.x = p.condition()
		s.body = p.loopBody("endwhile")
		return s
	case "do":
		p.take()
		s.body = p.one()
		p.expect("while")
		s.x = p.condition()
	case "for":
		p.take()
		p.expect("(")
		s.x = p.sequence(";")
		s.y = p.sequence(";")
		s.z = p.sequence(")")
		s.body = p.loopBody("endfor")
		return s
	case "foreach":
		p.take()
		p.expect("(")
		s.x = p.expression(0)
		p.expect("as")
		if p.eat("&") {
			s.name = "ref"
		}
		s.z = p.expression(0)
		if p.eat("=>") {
			if s.name != "" {
				p.err("invalid reference key")
			}
			s.y = s.z
			if p.eat("&") {
				s.name = "ref"
			}
			s.z = p.expression(0)
		}
		p.expect(")")
		s.body = p.loopBody("endforeach")
		return s
	case "switch":
		p.take()
		s.x = p.condition()
		end := "}"
		if p.eat(":") {
			end = "endswitch"
		} else {
			p.expect("{")
		}
		p.eat(";")
		hasDefault := false
		for !p.eat(end) {
			branch := &stmt{line: p.peek().line}
			if p.eat("case") {
				branch.x = p.expression(0)
			} else {
				p.expect("default")
				if hasDefault {
					p.err("multiple defaults")
				}
				hasDefault = true
			}
			if !p.eat(":") {
				p.expect(";")
			}
			branch.body = p.until("case", "default", end)
			s.body = append(s.body, branch)
		}
		if end != "}" {
			p.expect(";")
		}
		return s
	case "try":
		p.take()
		s.body = p.block()
		for p.eat("catch") {
			p.expect("(")
			arm := &stmt{op: "catch", line: p.peek().line, name: p.catchTypes()}
			if p.peek().is("#var") {
				arm.x = p.prefix()
			}
			p.expect(")")
			arm.body = p.block()
			s.other = append(s.other, arm)
		}
		if p.eat("finally") {
			s.other = append(s.other, &stmt{op: "finally", line: p.peek().line, body: p.block()})
		}
		if len(s.other) == 0 {
			p.err("try requires catch or finally")
		}
		return s
	case "break", "continue":
		p.take()
		s.name = "1"
		if !p.peek().is(";") {
			s.name = p.expect("#num").raw
		}
		if n, err := strconv.Atoi(s.name); err != nil || n < 1 {
			p.err("invalid break/continue level")
		}
	case "echo":
		p.take()
		for {
			s.list = append(s.list, p.expression(0))
			if !p.eat(",") {
				break
			}
		}
	case "return":
		p.take()
		if !p.peek().is(";") && !p.peek().is("#end") {
			s.x = p.expression(0)
		}
	case "unset":
		p.take()
		p.expect("(")
		for {
			s.list = append(s.list, p.expression(0))
			if !p.eat(",") || p.peek().is(")") {
				break
			}
		}
		p.expect(")")
	case "global", "static", "const":
		if s.op == "static" && p.at(1).kind != "#var" {
			goto expression
		}
		p.take()
		for {
			e := &expr{line: p.peek().line}
			if s.op == "const" {
				e.name = p.declared(constantImport)
			} else {
				e.name = p.variable()
			}
			if s.op == "const" || s.op == "static" && p.peek().is("=") {
				p.expect("=")
				e.x = p.expression(0)
			}
			s.list = append(s.list, e)
			if !p.eat(",") {
				break
			}
		}
	default:

		goto expression
	}
	if !p.peek().is("#end") {
		p.expect(";")
	}
	return s
expression:
	s.op = "expr"
	s.x = p.expression(0)
	if !p.peek().is("#end") {
		p.expect(";")
	}
	return s
}
