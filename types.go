package php

import "strings"

// Type names are stored in the declaration and CHECK instruction. Keep
// compound types flat, with fully resolved class names and no whitespace.
// A reference marker belongs to the parameter, e.g. A&B &$value.
const maxTypeName = 1024

func (p *parser) intersectionNext() bool {
	return p.peek().is("&") && (p.at(1).kind == "#id" || p.at(1).is("\\"))
}

func (p *parser) typeName() string {
	nullable := p.eat("?")
	grouped := p.eat("(")
	first := p.typeAtom()
	if nullable {
		if grouped || p.intersectionNext() || p.peek().is("|") || first == "mixed" || first == "never" || first == "void" || first == "null" {
			p.err("invalid nullable type")
		}
		if len(first)+len("|null") > maxTypeName {
			p.err("type name too long")
		}
		return first + "|null"
	}
	if !grouped && !p.intersectionNext() && !p.peek().is("|") {
		return first
	}
	var out strings.Builder
	union := false
	for {
		if grouped {
			out.WriteByte('(')
		}
		out.WriteString(first)
		intersection := p.intersectionNext()
		for p.intersectionNext() {
			p.take()
			out.WriteByte('&')
			out.WriteString(p.typeAtom())
			if out.Len() > maxTypeName {
				p.err("type name too long")
			}
		}
		if grouped {
			p.expect(")")
			out.WriteByte(')')
		}
		if out.Len() > maxTypeName {
			p.err("type name too long")
		}
		if grouped && !intersection || !grouped && intersection && (p.peek().is("|") || union) {
			p.err("only intersections in unions need parentheses")
		}
		if !p.eat("|") {
			break
		}
		union = true
		grouped = p.eat("(")
		out.WriteByte('|')
		first = p.typeAtom()
	}
	typ := out.String()
	p.validateCompound(typ)
	p.chargeName(len(typ))
	return typ
}

// PHP still accepts a null default on a non-null parameter. Keep the
// implied union unambiguous and avoid repeatedly adding null on reload.
func implicitNullable(typ string) string {
	for t := range strings.SplitSeq(typ, "|") {
		if t == "null" {
			return typ
		}
	}
	if strings.Contains(typ, "&") && !strings.Contains(typ, "|") {
		return "(" + typ + ")|null"
	}
	return typ + "|null"
}

func (p *parser) catchTypes() string {
	typ := p.typeName()
	if strings.ContainsAny(typ, "&()") {
		p.err("catch expects names separated by |")
	}
	return typ
}

func classAtom(name string) bool {
	switch name {
	case "bool", "int", "float", "string", "array", "object", "iterable", "callable", "mixed", "void", "never", "true", "false", "null", "static":
		return false
	}
	return true
}

func (p *parser) validateCompound(typ string) {
	// Redundancy checks are lexical. Do not autoload classes or infer
	// relationships between interfaces while compiling a module.
	alternatives := strings.Split(lower(typ), "|")
	sets := make([][]string, 0, len(alternatives))
	var object, class, boolean, literal, iterable, seq bool
	for _, alt := range alternatives {
		if strings.HasPrefix(alt, "(") {
			if len(alternatives) == 1 {
				p.err("parenthesized intersection requires a union")
			}
			alt = alt[1 : len(alt)-1]
		}
		parts := strings.Split(alt, "&")
		for i, name := range parts {
			switch name {
			case "mixed", "never", "void":
				p.err("%s must be a standalone type", name)
			case "object":
				object = true
			case "bool":
				boolean = true
			case "false", "true":
				if literal {
					p.err("redundant boolean type")
				}
				literal = true
			case "iterable":
				iterable = true
			case "array", "traversable":
				seq = true
			case "static":
				class = true
			}
			if classAtom(name) {
				class = true
			} else if len(parts) > 1 {
				p.err("intersection requires class or interface names")
			}
			if name == "self" || name == "parent" {
				c := p.magic.class
				if c == nil || name == "parent" && c.parent == "" && c.kind != "trait" || c.kind == "trait" && len(parts) > 1 {
					p.err("invalid %s type", name)
				}
				if c.kind != "trait" {
					if name == "self" {
						parts[i] = lower(c.name)
					} else {
						parts[i] = lower(c.parent)
					}
				}
			}
			for _, other := range parts[:i] {
				if other == parts[i] {
					p.err("duplicate intersection member")
				}
			}
		}
		for _, other := range sets {
			if subsetType(parts, other) || subsetType(other, parts) {
				p.err("redundant union member")
			}
		}
		sets = append(sets, parts)
	}
	if boolean && literal || object && class || iterable && seq {
		p.err("redundant union member")
	}
}

func subsetType(a, b []string) bool {
	if len(a) > len(b) {
		return false
	}
next:
	for _, s := range a {
		for _, t := range b {
			if s == t {
				continue next
			}
		}
		return false
	}
	return true
}

// Match named types without allocating a slice for every typed call.
func (r *run) satisfies(v Value, term string, f *frame) bool {
	if v.kind != KindObject && v.kind != KindClosure {
		return false
	}
	if len(term) > 2 && term[0] == '(' && term[len(term)-1] == ')' {
		term = term[1 : len(term)-1]
	}
	for {
		name, rest, more := strings.Cut(term, "&")
		if !r.instance(v, name, f) {
			return false
		}
		if !more {
			return true
		}
		term = rest
	}
}
