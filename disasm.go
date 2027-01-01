package php

import (
	"fmt"
	"io"
	"sort"

	"github.com/AliceSync/go-php/internal/hostfault"
)

// The order is part of the portable instruction format. Bump the format
// version when changing the numeric meaning or operands of an instruction.
var mnemonics = [...]string{
	"CONST", "READ_PLACE", "ISSET", "NAME", "REQUIRE", "YIELD", "YIELD_FROM", "LOAD", "MOVE",
	"UNARY", "BINARY", "ADD", "SUB", "MUL", "LT", "LE", "COUNT", "ADD_SLOT", "INC_SLOT",
	"BRANCH_LT", "BRANCH_LE", "JUMP", "FALSE", "TRUE", "NOT_NULL", "NULL", "DEFINED",
	"ARRAY", "EMPTY_ARRAY", "APPEND", "SORT", "PUSH", "PUT", "SPREAD", "INDEX", "PROP", "PROP_TEST",
	"STATIC", "CLASS_CONST", "WRITE", "UPDATE", "INC", "UNSET", "ALIAS", "ADD_REF", "CALL",
	"CLOSURE", "INSTANCE", "ECHO", "RETURN", "ITER", "NEXT", "GLOBAL", "STATIC_LOCAL", "DEFINE",
	"DECLARE", "CHECK", "PROMOTE", "THROW", "UNHANDLED", "TRY", "JOIN", "INCLUDE", "DECLARE_TYPE", "PREPARE_UNPACK",
}

func (o opcode) String() string {
	if int(o) >= len(mnemonics) {
		return "INVALID"
	}
	return mnemonics[o]
}

func (m *Modules) names() []string {
	names := make([]string, 0, len(m.files))
	for n := range m.files {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}

// Disassemble writes a deterministic instruction listing. It does not run
// any code. Literal contents are omitted, but symbols, paths and control
// flow are visible. Treat this output as sensitive.
func (m *Modules) Disassemble(w io.Writer) error {
	if m == nil || w == nil {
		return fmt.Errorf("nil modules or writer")
	}
	for _, n := range m.names() {
		if err := m.files[n].Disassemble(w); err != nil {
			return err
		}
	}
	return nil
}

// Disassemble writes the baseline bytecode. PC is relative to the current
// function, A/B/C are the raw operands, and line is the PHP source line.
func (p *Program) Disassemble(w io.Writer) error {
	if p.IsZero() || w == nil {
		return fmt.Errorf("nil program or writer")
	}
	d := listing{w: listingWriter{w}}
	d.write("file %q\n", p.main.file)
	if p.classesPlan != nil {
		d.write("  [class.prelinked]\n")
	}
	d.function(p.main)
	for _, f := range p.funcs {
		d.function(f)
	}
	for _, c := range p.classes {
		d.class(c)
	}
	return d.err
}

// Writers belong to the host. A short write cannot produce a usable
// listing even if the writer omitted the required error.
type listingWriter struct{ io.Writer }

func (w listingWriter) Write(p []byte) (n int, err error) {
	defer func() {
		if x := recover(); x != nil {
			n, err = 0, hostPanic("OutputError", "listing writer panic", x)
		}
	}()
	n, err = w.Writer.Write(p)
	if n != len(p) && err == nil {
		err = io.ErrShortWrite
	}
	return n, hostfault.Checked(err)
}

type listing struct {
	w   io.Writer
	err error
}

func (d *listing) write(s string, args ...any) {
	if d.err == nil {
		_, d.err = fmt.Fprintf(d.w, s, args...)
	}
}
func (d *listing) class(c *classDef) {
	d.write("%s %q\n", c.kind, c.name)
	for _, m := range c.members {
		d.write(" member %q\n", m.name)
		if m.method != nil {
			d.function(m.method)
		}
		if m.init != nil {
			d.function(m.init)
		}
	}
}
func (d *listing) function(f *function) {
	d.write(" function %q slots=%d args=%d generator=%t\n", f.name, f.size, len(f.params), f.generator)
	if f.recursive {
		d.write("  [int.recursive]\n")
	}
	if f.order != nil && f.order.fields != nil {
		d.write("  [fields.comparator]\n")
	} else if f.order != nil && f.order.row != nil {
		d.write("  [row.comparator]\n")
	} else if f.order != nil {
		d.write("  [int.comparator]\n")
	}
	if f.collectionTest != nil {
		d.write("  [collection.predicate]\n")
	}
	if f.record != nil {
		d.write("  [row.return]\n")
	}
	if f.mutation != nil {
		d.write("  [int.mutation]\n")
	}
	if f.localNumbers {
		d.write("  [int.local]\n")
	}
	if f.formula != nil {
		d.write("  [int.formula]\n")
	}
	if f.leaf != nil {
		d.write("  [int.return]\n")
	}
	if f.paths != nil {
		d.write("  [int.paths]\n")
	}
	d.write("    pc   line  opcode             A      B      C  detail\n")
	for pc, x := range f.code {
		if d.err != nil {
			return
		}
		d.write("%6d %6d  %-12s %6d %6d %6d", pc, x.line, x.op, x.a, x.b, x.c)
		switch y := x.aux.(type) {
		case Value:
			d.write("  %s", y.Kind())
		case int64:
			d.write("  immediate int")
		case string:
			d.write("  %q", y)
		case [2]string:
			d.write("  %q", y[0])
		case *callSite:
			d.write("  %q %q argc=%d", y.op, y.name, len(y.args))
			if y.fixedFormat != nil {
				d.write("  [text.sprintf]")
			}
			if y.viewOps != 0 {
				d.write("  [array.sum-view]")
			}
			switch y.pair {
			case pairFormatLength:
				d.write("  [text.sprintf-length]")
			case pairNumberLength:
				d.write("  [text.number-length]")
			case pairNumberFormat:
				d.write("  [text.number-format]")
			case pairTrimLength:
				d.write("  [text.trim-length]")
			case pairTrimSplit:
				d.write("  [text.trim-split]")
			case pairSplitJoin:
				d.write("  [text.split-join]")
			case pairSplitJoinFormat:
				d.write("  [text.split-join-format]")
			case pairSplitJoinLength:
				d.write("  [text.split-join-length]")
			case pairSum:
				d.write("  [array.sum-input]")
			case pairValues:
				d.write("  [array.values-input]")
			}
		case *iterSite:
			d.write("  key=%d value=%d ref=%t", y.key, y.val, y.byRef)
		case *place:
			d.write("  base=%d path=%d", y.base, len(y.path))
		case *updateSite:
			d.write("  %q base=%d path=%d", y.op, y.target.base, len(y.target.path))
		case *tryBlock:
			d.write("  body=[%d,%d) end=%d", y.body.lo, y.body.hi, y.end)
		case *closureSite:
			d.write("  captures=%d", len(y.slots))
		case []int:
			d.write("  %v", y)
		}
		switch x.read {
		case readLocalArray:
			d.write("  [array.local-read]")
		case readField:
			d.write("  [index.literal]")
		case readNested:
			d.write("  [index.nested]")
		case readConstant:
			d.write("  [class.literal]")
		case readList, readKeyed:
			if x.tuple == 0 {
				d.write("  [array.literal]")
			}
		}
		if x.tuple != 0 {
			if x.op == opNext {
				d.write("  [foreach.unpack]")
			} else {
				d.write("  [yield.tuple]")
			}
		}
		if x.concat != 0 {
			d.write("  [concat.append]")
		}
		if q := f.plans[pc]; q != nil {
			d.write("  [%s]", q.label())
		}
		d.write("\n")
	}
	for _, x := range f.code {
		switch y := x.aux.(type) {
		case *classDef:
			d.class(y)
		case *function:
			d.function(y)
		case *closureSite:
			d.function(y.fn)
		}
	}
}
