package php

import "strings"

type namespace struct {
	prefix                        string
	aliases, functions, constants map[string]string
}

func qualifiedName(s string) bool {
	for {
		part, rest, more := strings.Cut(s, "\\")
		if !validName(part) {
			return false
		}
		if !more {
			return true
		}
		s = rest
	}
}
func (p *parser) path(first string) string {
	var s strings.Builder
	s.WriteString(first)
	for p.eat("\\") {
		s.WriteByte('\\')
		s.WriteString(p.id())
	}
	if s.Len() > 1024 {
		p.err("qualified name too long")
	}
	return s.String()
}
func (p *parser) qualified() string {
	root := p.eat("\\")
	name := p.path(p.id())
	if root {
		return "\\" + name
	}
	return name
}
func (p *parser) declared() string { return p.ns.prefix + p.id() }
func (p *parser) resolveName(name string) string {
	if strings.HasPrefix(name, "\\") {
		return name[1:]
	}
	first, rest, more := strings.Cut(name, "\\")
	if alias, ok := p.ns.aliases[lower(first)]; ok {
		if more {
			return alias + "\\" + rest
		}
		return alias
	}
	if lower(first) == "namespace" && more {
		return p.ns.prefix + rest
	}
	return p.ns.prefix + name
}
func (p *parser) className() string {
	n := p.qualified()
	switch lower(n) {
	case "self", "static", "parent":
		return n
	}
	return p.resolveName(n)
}
func (p *parser) typeAtom() string {
	switch p.peek().word() {
	case "bool", "int", "float", "string", "array", "object", "iterable", "callable", "mixed", "void", "never", "true", "false", "null":
		return p.take().word()
	}
	return p.className()
}
func (p *parser) bindName(e *expr, raw string) {
	e.op = "name"
	switch lower(raw) {
	case "self", "parent", "static", "__function__", "__class__", "__method__", "__file__", "__dir__":
		e.name = raw
		return
	case "__namespace__":
		*e = *lit(String(strings.TrimSuffix(p.ns.prefix, "\\")), e.line)
		return
	}
	if p.peek().is("::") || p.pos > 1 && p.tokens[p.pos-2].is("instanceof") || strings.Contains(raw, "\\") {
		e.name = p.resolveName(raw)
		return
	}
	if p.peek().is("(") {
		if alias, ok := p.ns.functions[lower(raw)]; ok {
			e.name = alias
			return
		}
	} else if alias, ok := p.ns.constants[raw]; ok {
		e.name = alias
		return
	}
	e.name = p.ns.prefix + raw
	if p.ns.prefix != "" {
		e.fallback = raw
	}
}
func (p *parser) importNames() {
	m := p.ns.aliases
	sensitive := false
	if p.eat("function") {
		m = p.ns.functions
	} else if p.eat("const") {
		m = p.ns.constants
		sensitive = true
	}
	for {
		n := strings.TrimPrefix(p.qualified(), "\\")
		alias := n[strings.LastIndexByte(n, '\\')+1:]
		if p.eat("as") {
			alias = p.id()
		}
		if !sensitive {
			alias = lower(alias)
		}
		if _, ok := m[alias]; ok {
			p.err("duplicate import %s", alias)
		}
		m[alias] = n
		if !p.eat(",") {
			break
		}
	}
	p.expect(";")
}
func (p *parser) setNamespace(prefix string) {
	p.ns = namespace{prefix: prefix, aliases: map[string]string{}, functions: map[string]string{}, constants: map[string]string{}}
}
func (p *parser) file() []*stmt {
	p.setNamespace("")
	var body []*stmt
	bracket := false
	for !p.peek().is("#end") {
		if bracket && p.eat("}") {
			bracket = false
			p.setNamespace("")
			continue
		}
		if p.eat("namespace") {
			if bracket {
				p.err("nested namespace")
			}
			prefix := ""
			if !p.peek().is("{") {
				prefix = p.path(p.id()) + "\\"
			}
			p.setNamespace(prefix)
			bracket = p.eat("{")
			if !bracket {
				p.expect(";")
			}
			continue
		}
		if p.eat("use") {
			p.importNames()
			continue
		}
		body = append(body, p.statement())
	}
	if bracket {
		p.err("unclosed namespace")
	}
	return body
}
