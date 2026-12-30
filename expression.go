package php

import "strings"

// Larger numbers bind more tightly. PHP 8 concatenation binds below shifts.
var precedence = map[string]int{
	"or": 1, "xor": 2, "and": 3,
	"=": 5, "+=": 5, "-=": 5, "*=": 5, "/=": 5, "%=": 5, "**=": 5, ".=": 5, "&=": 5, "|=": 5, "^=": 5, "<<=": 5, ">>=": 5, "??=": 5,
	"?": 6, "??": 7, "||": 8, "&&": 9, "|": 10, "^": 11, "&": 12,
	"==": 13, "!=": 13, "<>": 13, "===": 13, "!==": 13, "<=>": 13,
	"<": 14, ">": 14, "<=": 14, ">=": 14,
	".": 15, "<<": 16, ">>": 16, "+": 17, "-": 17, "*": 18, "/": 18, "%": 18,
	"instanceof": 20, "**": 22,
}

func lit(v Value, line int) *expr { return &expr{op: "lit", line: line, val: v} }
func (p *parser) expression(minPrec int) *expr {
	p.enter()
	defer p.leave()
	left := p.prefix()
	for chain := 0; ; chain++ {
		if chain > maxNesting {
			p.err("expression too complex")
		}
		t := p.peek()
		op := t.word()
		e := &expr{line: t.line, x: left}
		switch op {
		case "(":
			e.op = "call"
			if p.at(1).is("...") && p.at(2).is(")") {
				p.pos += 3
				e.firstClass = true
			} else {
				e.args = p.args()
			}
		case "[":
			p.take()
			e.op = "index"
			if !p.eat("]") {
				e.y = p.expression(0)
				p.expect("]")
			}
		case "->", "?->", "::":
			p.take()
			e.op = op
			if p.eat("{") {
				e.y = p.expression(0)
				p.expect("}")
			} else if p.peek().is("#var") {
				if op == "::" && !p.at(1).is("(") {
					e.op = "staticProp"
					e.name = p.variable()
				} else {
					e.y = p.prefix()
				}
			} else {
				e.name = p.id()
			}
		case "++", "--":
			p.take()
			e.op = "post"
			e.name = op
		default:
			prec := precedence[op]
			if prec == 0 || prec < minPrec {
				return left
			}
			if !left.grouped && ((prec == 13 || prec == 14) && left.op == "binary" && precedence[left.name] == prec || prec == 6 && left.op == "?:" && left.y != nil && !p.at(1).is(":")) {
				p.err("unparenthesized nested operator %s", op)
			}
			p.take()
			if prec == 5 {
				e.op = "assign"
				e.name = op
				if op == "=" && p.eat("&") {
					e.name = "=&"
				}
				e.y = p.expression(prec)
			} else if op == "?" {
				e.op = "?:"
				if !p.eat(":") {
					e.y = p.expression(0)
					p.expect(":")
				}
				e.z = p.expression(prec + 1)
			} else {
				e.op = "binary"
				e.name = op
				if op != "**" && op != "??" {
					prec++
				}
				e.y = p.expression(prec)
			}
		}
		left = e
	}
}
func (p *parser) args() []item {
	p.expect("(")
	var args []item
	named, unpacked := false, false
	for !p.eat(")") {
		a := item{spread: p.eat("...")}
		if !a.spread && p.peek().is("#id") && p.at(1).is(":") {
			a.name = p.id()
			p.take()
			named = true
		} else if named {
			p.err("positional argument after named argument")
		} else if a.spread {
			unpacked = true
		} else if unpacked {
			p.err("positional argument after unpacking")
		}
		a.value = p.expression(0)
		args = append(args, a)
		if !p.eat(",") {
			p.expect(")")
			break
		}
	}
	return args
}
func (p *parser) arrayExpr(e *expr, end string) *expr {
	for !p.eat(end) {
		if p.eat(",") {
			e.args = append(e.args, item{})
			continue
		}
		a := item{spread: p.eat("...")}
		a.ref = !a.spread && p.eat("&")
		a.value = p.expression(0)
		if p.eat("=>") {
			if a.spread || a.ref {
				p.err("invalid array key")
			}
			a.key = a.value
			a.ref = p.eat("&")
			a.value = p.expression(0)
		}
		e.args = append(e.args, a)
		if !p.eat(",") {
			p.expect(end)
			break
		}
	}
	return e
}
func (p *parser) prefix() *expr {
	t := p.take()
	e := &expr{line: t.line, op: t.word()}
	switch e.op {
	case "#num":
		return lit(literalNumber(t), t.line)
	case "#str", "#double", "#raw":
		return p.interpolate(t)
	case "#var":
		e.op = "var"
		e.name = t.raw[1:]
	case "null":
		return lit(Null(), t.line)
	case "true", "false":
		return lit(Bool(e.op == "true"), t.line)
	case "__line__":
		return lit(Int(int64(t.line)), t.line)
	case "(":
		if p.at(1).is(")") {
			switch p.peek().word() {
			case "int", "integer", "bool", "boolean", "float", "double", "real", "string", "binary", "array", "object":
				e.op = "unary"
				e.name = p.take().word()
				p.expect(")")
				e.x = p.expression(21)
				return e
			}
		}
		e = p.expression(0)
		p.expect(")")
		e.grouped = true
	case "[":
		e.op = "array"
		return p.arrayExpr(e, "]")
	case "array", "list":
		p.expect("(")
		return p.arrayExpr(e, ")")
	case "new":
		if p.peek().is("#var") {
			e.x = p.prefix()
		} else {
			e.x = &expr{op: "name", line: t.line, name: p.className()}
		}
		if p.peek().is("(") {
			e.args = p.args()
		}
	case "!", "+", "-", "~", "clone", "print":
		prec := 21
		if e.op == "!" {
			prec = 19
		} else if e.op == "print" {
			prec = 4
		} else if e.op == "clone" {
			prec = 23
		}
		e.name = e.op
		e.op = "unary"
		e.x = p.expression(prec)
	case "++", "--":
		e.name = e.op
		e.op = "pre"
		e.x = p.expression(21)
	case "throw":
		e.x = p.expression(4)
	case "empty", "isset":
		e.args = p.args()
		if len(e.args) == 0 || e.op == "empty" && len(e.args) != 1 {
			p.err("invalid argument count for %s", e.op)
		}
	case "match":
		e.x = p.condition()
		p.expect("{")
		hasDefault := false
		for !p.eat("}") {
			a := item{}
			if p.eat("default") {
				if hasDefault {
					p.err("duplicate default")
				}
				hasDefault = true
				p.eat(",")
			} else {
				a.key = &expr{op: "sequence", line: p.peek().line}
				for {
					a.key.args = append(a.key.args, item{value: p.expression(0)})
					if !p.eat(",") || p.peek().is("=>") {
						break
					}
				}
			}
			p.expect("=>")
			a.value = p.expression(0)
			e.args = append(e.args, a)
			if !p.eat(",") {
				p.expect("}")
				break
			}
		}
	case "static", "function", "fn":
		static := e.op == "static"
		if static {
			if !p.peek().is("function") && !p.peek().is("fn") {
				e.op = "name"
				e.name = "static"
				return e
			}
			t = p.take()
			e.op = t.word()
		}
		e.fn = p.signature(t.line, "", e.op == "fn", static, false)
		e.op = "closure"
	case "require", "require_once", "require_one", "include", "include_once":
		e.x = p.expression(0)
	case "yield":
		if p.eat("from") {
			e.op = "yieldFrom"
			e.x = p.expression(4)
			break
		}
		switch p.peek().kind {
		case ";", ",", ")", "]", "#end":
			return e
		}
		e.x = p.expression(4)
		if p.eat("=>") {
			e.y = e.x
			e.x = p.expression(4)
		}
	case "eval", "die", "exit", "__halt_compiler":
		syntax(t.line, t.col, "%s disabled or unsupported", t.raw)
	case "\\":
		p.bindName(e, "\\"+p.path(p.id()))
	default:
		if t.kind != "#id" {
			syntax(t.line, t.col, "unexpected token %.60q", t.raw)
		}
		p.bindName(e, p.path(t.raw))
	}
	return e
}
func (p *parser) interpolate(t token) *expr {
	s := t.raw
	if t.kind == "#raw" || !strings.ContainsAny(s, "\\$") {
		return lit(String(s), t.line)
	}
	single := t.kind == "#str"
	var buf strings.Builder
	result := &expr{op: "interpolate", line: t.line}
	flush := func() {
		if buf.Len() > 0 {
			result.args = append(result.args, item{value: lit(String(buf.String()), t.line)})
			buf.Reset()
		}
	}
	for i := 0; i < len(s); {
		if s[i] == '\\' {
			part, n := decodeEscape(s[i:], single, t)
			buf.WriteString(part)
			i += n
			continue
		}
		if !single && strings.HasPrefix(s[i:], "{$") {
			end := endBrace(s, i)
			if end < 0 {
				syntax(t.line, t.col, "unclosed interpolation")
			}
			q := *p
			q.tokens, q.pos = lex(p.guard, s[i+1:end], false, t.line), 0
			x := q.expression(0)
			p.nameBytes = q.nameBytes
			if !q.peek().is("#end") {
				q.err("invalid interpolation")
			}
			flush()
			result.args = append(result.args, item{value: x})
			i = end + 1
			continue
		}
		if !single && s[i] == '$' && i+1 < len(s) && nameStart(s[i+1]) {
			i++
			start := i
			for i < len(s) && namePart(s[i]) {
				i++
			}
			x := &expr{op: "var", name: s[start:i], line: t.line}
			if strings.HasPrefix(s[i:], "->") && i+2 < len(s) && nameStart(s[i+2]) {
				i += 2
				start = i
				for i < len(s) && namePart(s[i]) {
					i++
				}
				x = &expr{op: "->", name: s[start:i], line: t.line, x: x}
			} else if i < len(s) && s[i] == '[' {
				end := strings.IndexByte(s[i:], ']')
				if end < 2 {
					syntax(t.line, t.col, "invalid interpolated index")
				}
				sub := s[i+1 : i+end]
				k := lit(String(sub), t.line)
				if sub[0] == '$' {
					if !validName(sub[1:]) {
						syntax(t.line, t.col, "invalid interpolated variable")
					}
					k = &expr{op: "var", line: t.line, name: sub[1:]}
				}
				x = &expr{op: "index", line: t.line, x: x, y: k}
				i += end + 1
			}
			flush()
			result.args = append(result.args, item{value: x})
			continue
		}
		buf.WriteByte(s[i])
		i++
	}
	if len(result.args) == 0 {
		return lit(String(buf.String()), t.line)
	}
	flush()
	return result
}
