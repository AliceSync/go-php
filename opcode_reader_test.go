package php

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"strings"
	"testing"
)

func TestOpcodeShortValues(t *testing.T) {
	var d imageReader
	for i := int64(-65); i <= 64; i++ {
		d.buf = binary.AppendVarint(nil, i)
		if got := d.integer(); got != i || len(d.buf) != 0 {
			t.Fatalf("decoded %d as %d, %d bytes left", i, got, len(d.buf))
		}
	}
	// Same first/last byte and length. Neither a symbol cache hit nor a
	// collision can change what the reader returns or bills.
	for _, name := range []string{"abc", "abc", "axc", "abc"} {
		before := d.cost
		d.buf = append(binary.AppendVarint(nil, int64(len(name))), name...)
		if got := d.str(); got != name || d.cost-before != len(name) {
			t.Fatalf("decoded %q as %q, billed %d", name, got, d.cost-before)
		}
	}
}

func TestOpcodeLocalLayouts(t *testing.T) {
	// Exercise a repeated layout, the same names in different slots, a
	// colliding name with a different slot zero, and a large frame.
	var src strings.Builder
	src.WriteString(`
		function a($abc,$z){return $abc-$z;}
		function b($abc,$z){return $abc-$z;}
		function c($z,$abc){return $abc-$z;}
		function d($axc,$z){return $axc-$z;}
		function large(){`)
	for i := 0; i < 80; i++ {
		fmt.Fprintf(&src, "$v%d=%d;", i, i)
	}
	src.WriteString(`return $v79;}
		return [a(3,1),b(4,2),c(7,1),d(2,6),large()] === [2,2,-6,-4,79];`)
	p, err := Compile(src.String())
	if err != nil {
		t.Fatal(err)
	}
	b, err := p.MarshalBinary()
	if err != nil {
		t.Fatal(err)
	}
	got, err := LoadProgram(b)
	if err != nil {
		t.Fatal(err)
	}
	if raw, err := got.MarshalBinary(); err != nil || !bytes.Equal(b, raw) {
		t.Fatal("changed variable metadata", err)
	}
	if v, err := New().Run(nil, got); err != nil || v != Bool(true) {
		t.Fatal(v, err)
	}
}

func TestOpcodeRejectsDuplicateSlots(t *testing.T) {
	for _, fault := range []string{"variable", "parameter", "capture", "temporary"} {
		t.Run(fault, func(t *testing.T) {
			p, err := Compile(`
				function a($x,$y){return $x+$y;}
				function b($x,$y){return $x+$y;}
				$x=2;$y=3;return function($n) use ($x,$y){return $n+$x+$y;};`)
			if err != nil {
				t.Fatal(err)
			}
			f := p.funcs[1]
			switch fault {
			case "variable":
				f.vars["y"] = f.vars["x"]
			case "parameter":
				f.params[1] = f.params[0]
			case "capture":
				for _, ins := range p.main.code {
					if ins.op == opClosure {
						site := ins.aux.(*closureSite)
						site.fn.captures[1] = site.fn.captures[0]
						site.slots[1] = site.slots[0]
					}
				}
			case "temporary":
				f.code = []instruction{{op: opReturn, a: f.params[0].slot, line: 1}}
			}
			b, err := p.MarshalBinary()
			if err != nil {
				t.Fatal(err)
			}
			if decoded, err := LoadProgram(b); decoded != nil || !errors.Is(err, ErrOpcode) {
				t.Fatalf("accepted invalid %s slot: %v", fault, err)
			}
		})
	}
}
