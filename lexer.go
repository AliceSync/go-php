package php

import (
	"math"
	"strconv"
	"strings"
	"unicode/utf8"
)

const (
	maxSource  = 1 << 20
	maxTokens  = 120000
	maxNesting = 256
)

type token struct {
	kind, raw string
	line, col int
}

func (t token) is(s string) bool {
	return t.kind == s || t.kind == "#id" && nameIs(t.raw, s)
}
func (t token) word() string {
	if t.kind == "#id" {
		return lower(t.raw)
	}
	return t.kind
}

// PHP names fold ASCII letters only. Unicode case folding can alias
// distinct byte strings (notably non-ASCII identifiers).
func lowerByte(c byte) byte {
	if c >= 'A' && c <= 'Z' {
		return c + 32
	}
	return c
}
func nameIs(s, folded string) bool {
	if len(s) != len(folded) {
		return false
	}
	for i := 0; i < len(s); i++ {
		if lowerByte(s[i]) != folded[i] {
			return false
		}
	}
	return true
}
func lower(s string) string {
	for i := 0; i < len(s); i++ {
		if s[i] >= 'A' && s[i] <= 'Z' {
			b := []byte(s)
			for j := i; j < len(b); j++ {
				b[j] = lowerByte(b[j])
			}
			return string(b)
		}
	}
	return s
}
func nameStart(c byte) bool {
	return c == '_' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= 128
}
func namePart(c byte) bool { return nameStart(c) || digit(c) }
func validName(s string) bool {
	if len(s) == 0 || !nameStart(s[0]) {
		return false
	}
	for i := 1; i < len(s); i++ {
		if !namePart(s[i]) {
			return false
		}
	}
	return true
}

type lexer struct {
	guard        *compileGuard
	s            string
	i, line, bol int
	html         bool
	out          []token
}

func (l *lexer) advance(n int) {
	end := l.i + n
	if l.guard != nil && end>>12 != l.i>>12 {
		l.guard.poll()
	}
	for ; l.i < end; l.i++ {
		if l.s[l.i] == '\n' {
			l.line++
			l.bol = l.i + 1
		}
	}
}
func (l *lexer) emit(t token) {
	if len(l.out)&255 == 0 {
		l.guard.poll()
	}
	if len(l.out) >= maxTokens {
		limit("too many tokens")
	}
	l.out = append(l.out, t)
}
func (l *lexer) template() {
	s := l.s
	start := l.i
	line := l.line
	for l.i < len(s) {
		rest := s[l.i:]
		short := strings.HasPrefix(rest, "<?=")
		long := len(rest) >= 5 && strings.EqualFold(rest[:5], "<?php") && (len(rest) == 5 || space(rest[5]))
		if short || long {
			if l.i > start {
				l.emit(token{"#html", s[start:l.i], line, 1})
			}
			if short {
				l.emit(token{"#id", "echo", l.line, 1})
				l.advance(3)
			} else {
				l.advance(5)
			}
			l.html = false
			return
		}
		l.advance(1)
	}
	if l.i > start {
		l.emit(token{"#html", s[start:], line, 1})
	}
}

var multiOps = []string{"===", "!==", "<=>", "**=", "<<=", ">>=", "??=", "...", "?->", "==", "!=", "<>", "<=", ">=", "=>", "++", "--", "**", "&&", "||", "<<", ">>", "??", "->", "::", "+=", "-=", "*=", "/=", "%=", ".=", "&=", "|=", "^="}

func lex(g *compileGuard, s string, html bool, line int) []token {
	l := lexer{guard: g, s: s, html: html, line: line}
	for l.i < len(s) {
		if l.html {
			l.template()
			continue
		}
		i := l.i
		t := token{line: l.line, col: i - l.bol + 1}
		c := s[i]
		rest := s[i:]
		switch {
		case space(c):
			l.advance(1)
			continue
		case strings.HasPrefix(rest, "?>"):
			t.kind = ";"
			l.advance(2)
			l.html = true
			if strings.HasPrefix(s[l.i:], "\r\n") {
				l.advance(2)
			} else if strings.HasPrefix(s[l.i:], "\n") {
				l.advance(1)
			}
		case strings.HasPrefix(rest, "#["):
			syntax(t.line, t.col, "attributes are unsupported")
		case c == '#' || strings.HasPrefix(rest, "//"):
			for l.i < len(s) && s[l.i] != '\n' && !strings.HasPrefix(s[l.i:], "?>") {
				l.advance(1)
			}
			continue
		case strings.HasPrefix(rest, "/*"):
			n := strings.Index(rest[2:], "*/")
			if n < 0 {
				syntax(t.line, t.col, "unclosed comment")
			}
			l.advance(n + 4)
			continue
		case nameStart(c) || c == '$' && i+1 < len(s) && nameStart(s[i+1]):
			t.kind = "#id"
			if c == '$' {
				t.kind = "#var"
			}
			l.i++
			for l.i < len(s) && namePart(s[l.i]) {
				l.i++
			}
		case digit(c) || c == '.' && len(rest) > 1 && digit(rest[1]):
			t.kind = "#num"
			l.number()
		case c == '\'' || c == '"':
			t.kind = "#str"
			if c == '"' {
				t.kind = "#double"
			}
			l.advance(1)
			for l.i < len(s) && s[l.i] != c {
				if s[l.i] == '\\' && l.i+1 < len(s) {
					l.advance(2)
					continue
				}
				if c == '"' && strings.HasPrefix(s[l.i:], "{$") {
					end := endBrace(s, l.i)
					if end < 0 {
						syntax(t.line, t.col, "unclosed interpolation")
					}
					l.advance(end - l.i + 1)
					continue
				}
				l.advance(1)
			}
			if l.i == len(s) {
				syntax(t.line, t.col, "unterminated string")
			}
			t.raw = s[i+1 : l.i]
			l.advance(1)
			l.emit(t)
			continue
		case strings.HasPrefix(rest, "<<<"):
			l.heredoc(&t)
			l.emit(t)
			continue
		case c == 96:
			syntax(t.line, t.col, "shell execution is disabled")
		default:
			for _, op := range multiOps {
				if strings.HasPrefix(rest, op) {
					t.kind = op
					break
				}
			}
			if t.kind == "" {
				if !strings.ContainsRune("+-*/%=&|^~!?:.,()[]{};<>\\$", rune(c)) {
					syntax(t.line, t.col, "unexpected character %q", c)
				}
				t.kind = s[i : i+1]
			}
			l.i += len(t.kind)
		}
		t.raw = s[i:l.i]
		l.emit(t)
	}
	l.emit(token{"#end", "end of input", l.line, l.i - l.bol + 1})
	return l.out
}

func endBrace(s string, start int) int {
	depth := 0
	var quote byte
	for i := start; i < len(s); i++ {
		c := s[i]
		if c == '\\' {
			i++
			continue
		}
		if quote != 0 {
			if c == quote {
				quote = 0
			}
			continue
		}
		switch c {
		case '\'', '"':
			quote = c
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return i
			}
		}
	}
	return -1
}
func (l *lexer) heredoc(t *token) {
	start := l.i + 3
	n := strings.IndexByte(l.s[start:], '\n')
	if n < 0 {
		syntax(t.line, t.col, "invalid heredoc header")
	}
	name := strings.TrimSpace(l.s[start : start+n])
	t.kind = "#double"
	if len(name) >= 2 && (name[0] == '\'' || name[0] == '"') && name[len(name)-1] == name[0] {
		if name[0] == '\'' {
			t.kind = "#raw"
		}
		name = name[1 : len(name)-1]
	}
	if !validName(name) {
		syntax(t.line, t.col, "invalid heredoc label")
	}
	l.advance(n + 4)
	start = l.i
	for l.i < len(l.s) {
		rest := l.s[l.i:]
		trim := strings.TrimLeft(rest, " \t")
		if strings.HasPrefix(trim, name) && (len(trim) == len(name) || !namePart(trim[len(name)])) {
			indent := rest[:len(rest)-len(trim)]
			content := strings.TrimSuffix(strings.TrimSuffix(l.s[start:l.i], "\n"), "\r")
			if indent != "" {
				lines := strings.Split(content, "\n")
				for j, s := range lines {
					if !strings.HasPrefix(s, indent) && strings.TrimSpace(s) != "" {
						syntax(t.line, t.col, "invalid heredoc indentation")
					}
					lines[j] = strings.TrimPrefix(s, indent)
				}
				content = strings.Join(lines, "\n")
			}
			t.raw = content
			l.advance(len(indent) + len(name))
			return
		}
		n = strings.IndexByte(rest, '\n')
		if n < 0 {
			break
		}
		l.advance(n + 1)
	}
	syntax(t.line, t.col, "unterminated heredoc")
}
func (l *lexer) number() {
	s := l.s
	if s[l.i] == '0' && l.i+1 < len(s) && strings.ContainsRune("xXoObB", rune(s[l.i+1])) {
		l.i += 2
		for l.i < len(s) && namePart(s[l.i]) {
			l.i++
		}
		return
	}
	scan := func() {
		for l.i < len(s) && (digit(s[l.i]) || s[l.i] == '_') {
			l.i++
		}
	}
	scan()
	if l.i < len(s) && s[l.i] == '.' {
		l.i++
		scan()
	}
	if l.i < len(s) && (s[l.i] == 'e' || s[l.i] == 'E') {
		l.i++
		if l.i < len(s) && (s[l.i] == '+' || s[l.i] == '-') {
			l.i++
		}
		scan()
	}
}
func literalNumber(t token) Value {
	raw := t.raw
	base := 10
	if len(raw) > 1 && raw[0] == '0' {
		switch raw[1] {
		case 'x', 'X':
			base = 16
			raw = raw[2:]
		case 'b', 'B':
			base = 2
			raw = raw[2:]
		case 'o', 'O':
			base = 8
			raw = raw[2:]
		default:
			if !strings.ContainsAny(raw, ".eE") {
				base = 8
			}
		}
	}
	if base == 10 && strings.ContainsAny(raw, ".Ee") {
		n, err := strconv.ParseFloat(raw, 64)
		if err != nil && !math.IsInf(n, 0) {
			syntax(t.line, t.col, "invalid float")
		}
		if len(raw) > decimalDigits {
			n = longDecimal(strings.ReplaceAll(raw, "_", ""))
		}
		return Float(n)
	}
	if raw == "" || raw[0] == '_' || raw[len(raw)-1] == '_' || strings.Contains(raw, "__") {
		syntax(t.line, t.col, "invalid number")
	}
	raw = strings.ReplaceAll(raw, "_", "")
	if n, err := strconv.ParseInt(raw, base, 64); err == nil {
		return Int(n)
	}
	var f float64
	for i := 0; i < len(raw); i++ {
		d := hexDigit(raw[i])
		if d >= base {
			syntax(t.line, t.col, "invalid base-%d number", base)
		}
		f = f*float64(base) + float64(d)
	}
	if base == 10 {
		f, _ = strconv.ParseFloat(raw, 64)
	}
	return Float(f)
}
func hexDigit(c byte) int {
	if digit(c) {
		return int(c - '0')
	}
	if c|32 >= 'a' && c|32 <= 'f' {
		return int(c|32-'a') + 10
	}
	return 16
}
func decodeEscape(s string, single bool, t token) (string, int) {
	if len(s) < 2 {
		return "\\", 1
	}
	c := s[1]
	if c == '\\' || single && c == '\'' {
		return string(c), 2
	}
	if !single {
		switch c {
		case '"', '$':
			return string(c), 2
		case 'n':
			return "\n", 2
		case 'r':
			return "\r", 2
		case 't':
			return "\t", 2
		case 'f':
			return "\f", 2
		case 'v':
			return "\v", 2
		case 'e':
			return "\x1b", 2
		case 'x', 'X':
			i, b := 2, 0
			for i < len(s) && i < 4 && hexDigit(s[i]) < 16 {
				b = b*16 + hexDigit(s[i])
				i++
			}
			if i > 2 {
				return string([]byte{byte(b)}), i
			}
		case 'u':
			if strings.HasPrefix(s, "\\u{") {
				end := strings.IndexByte(s, '}')
				if end < 0 {
					syntax(t.line, t.col, "missing } in Unicode escape")
				}
				u, e := strconv.ParseUint(s[3:end], 16, 32)
				if e != nil || !utf8.ValidRune(rune(u)) {
					syntax(t.line, t.col, "invalid Unicode escape")
				}
				return string(rune(u)), end + 1
			}
		default:
			if c >= '0' && c <= '7' {
				i, b := 1, 0
				for i < len(s) && i < 4 && hexDigit(s[i]) < 8 {
					b = b*8 + hexDigit(s[i])
					i++
				}
				return string([]byte{byte(b)}), i
			}
		}
	}
	return s[:2], 2
}
