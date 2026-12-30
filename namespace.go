package php

import (
	"strconv"
	"strings"
)

type importKind uint8

const (
	classImport importKind = iota
	functionImport
	constantImport
)

type namespace struct {
	prefix string
	// An empty target records a local declaration, for conflict checks
	// in either order. The three import tables are independent.
	names [3]map[string]string
}

func (kind importKind) key(name string) string {
	if kind == constantImport {
		return name
	}
	return lower(name)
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
	for p.peek().is("\\") && !p.at(1).is("{") {
		p.take()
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

// Repetition of a long namespace, import prefix or closure label should
// not expand a small source into unbounded compiler work.
func (p *parser) chargeName(n int) {
	if n > 4*maxSource-p.nameBytes {
		limit("expanded names exceed 4 MiB")
	}
	p.nameBytes += n
}

func (p *parser) joinName(prefix, name string) string {
	if len(prefix)+len(name) > 1024 {
		p.err("qualified name too long")
	}
	p.chargeName(len(prefix) + len(name))
	return prefix + name
}

func (p *parser) declared(kind importKind) string {
	name := p.id()
	full := p.joinName(p.ns.prefix, name)
	m := table(&p.ns.names[kind])
	key := kind.key(name)
	if alias := m[key]; alias != "" {
		if kind.key(alias) != kind.key(full) {
			p.err("declaration conflicts with import %s", name)
		}
	} else {
		m[key] = ""
	}
	return full
}

func (p *parser) resolveName(name string) string {
	if strings.HasPrefix(name, "\\") {
		return name[1:]
	}
	first, rest, more := strings.Cut(name, "\\")
	if alias := p.ns.names[classImport][lower(first)]; alias != "" {
		if more {
			return p.joinName(alias+"\\", rest)
		}
		return alias
	}
	if lower(first) == "namespace" && more {
		return p.joinName(p.ns.prefix, rest)
	}
	return p.joinName(p.ns.prefix, name)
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

// Magic constants describe the lexical declaration. Only __CLASS__ in
// a trait depends on the consuming class and stays a runtime lookup.
type magicScope struct {
	class            *classSyntax
	function, method string
}

func (p *parser) methodName() string {
	m := &p.magic
	if m.class == nil || m.function == "" {
		return m.function
	}
	if m.method == "" {
		p.chargeName(len(m.class.name) + 2 + len(m.function))
		m.method = m.class.name + "::" + m.function
	}
	return m.method
}

func (p *parser) enterClosure(line int) {
	parent := p.methodName()
	suffix := ""
	if parent == "" {
		parent = p.fileName
	} else if !strings.HasPrefix(parent, "{closure:") {
		suffix = "()"
	}
	number := strconv.Itoa(line)
	p.chargeName(len(parent) + len(suffix) + len(number) + 11)
	label := "{closure:" + parent + suffix + ":" + number + "}"
	p.magic.function, p.magic.method = label, label
}

func (p *parser) bindName(e *expr, raw string) {
	e.op = "name"
	switch lower(raw) {
	case "self", "parent", "static", "__file__", "__dir__":
		e.name = raw
		return
	case "__class__", "__trait__":
		name := ""
		if c := p.magic.class; c != nil {
			if nameIs(raw, "__class__") && c.kind == "trait" {
				e.name = raw
				return
			}
			if nameIs(raw, "__class__") || c.kind == "trait" {
				name = c.name
			}
		}
		*e = *lit(String(name), e.line)
		return
	case "__function__":
		*e = *lit(String(p.magic.function), e.line)
		return
	case "__method__":
		*e = *lit(String(p.methodName()), e.line)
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
		if alias := p.ns.names[functionImport][lower(raw)]; alias != "" {
			e.name = alias
			return
		}
	} else if alias := p.ns.names[constantImport][raw]; alias != "" {
		e.name = alias
		return
	}
	e.name = p.joinName(p.ns.prefix, raw)
	if p.ns.prefix != "" {
		e.fallback = raw
	}
}

// "function\\X" may itself be a qualified name. Only a separate keyword
// selects a different import table.
func (p *parser) importKind() importKind {
	t, next := p.peek(), p.at(1)
	if next.is("\\") && next.line == t.line && next.col == t.col+len(t.raw) {
		return classImport
	}
	if p.eat("function") {
		return functionImport
	}
	if p.eat("const") {
		return constantImport
	}
	return classImport
}

func importKeyword(name string) bool {
	switch lower(name) {
	case "abstract", "and", "array", "as", "break", "callable", "case", "catch", "class",
		"clone", "const", "continue", "declare", "default", "die", "do", "echo", "else", "elseif",
		"empty", "enddeclare", "endfor", "endforeach", "endif", "endswitch", "endwhile", "eval",
		"exit", "extends", "final", "finally", "fn", "for", "foreach", "function", "global", "goto",
		"if", "implements", "include", "include_once", "instanceof", "insteadof", "interface",
		"isset", "list", "match", "namespace", "new", "or", "print", "private", "protected",
		"public", "readonly", "require", "require_once", "return", "static", "switch", "throw",
		"trait", "try", "unset", "use", "var", "while", "xor", "yield", "__halt_compiler",
		"__class__", "__dir__", "__file__", "__function__", "__line__", "__method__",
		"__namespace__", "__trait__", "__property__":
		return true
	}
	return false
}

func (p *parser) addImport(kind importKind, prefix, name string) {
	if !strings.Contains(name, "\\") && importKeyword(name) {
		p.err("reserved import name %s", name)
	}
	alias := name[strings.LastIndexByte(name, '\\')+1:]
	if p.eat("as") {
		alias = p.id()
	}
	if importKeyword(alias) {
		p.err("reserved import alias %s", alias)
	}
	key := kind.key(alias)
	if kind == classImport {
		switch key {
		case "self", "parent", "bool", "int", "float", "string", "object", "iterable", "mixed", "void", "never", "true", "false", "null":
			p.err("reserved type alias %s", alias)
		}
	}
	full := p.joinName(prefix, name)
	m := table(&p.ns.names[kind])
	if previous, exists := m[key]; exists && (previous != "" || kind.key(p.ns.prefix+alias) != kind.key(full)) {
		p.err("conflicting import %s", alias)
	}
	m[key] = full
}

func (p *parser) importNames() {
	kind := p.importKind()
	first := strings.TrimPrefix(p.qualified(), "\\")
	if p.eat("\\") {
		p.expect("{")
		prefix := first + "\\"
		for {
			member := kind
			if kind == classImport {
				member = p.importKind()
			}
			// Group suffixes are relative and may have subnamespaces.
			p.addImport(member, prefix, p.path(p.id()))
			if !p.eat(",") || p.peek().is("}") {
				break
			}
		}
		p.expect("}")
	} else {
		p.addImport(kind, "", first)
		for p.eat(",") {
			p.addImport(kind, "", strings.TrimPrefix(p.qualified(), "\\"))
		}
	}
	p.expect(";")
}

func (p *parser) setNamespace(prefix string) {
	p.ns = namespace{prefix: prefix}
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
