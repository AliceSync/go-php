package php

import (
	"bytes"
	"errors"
	"io"
	"os"
	"strings"
	"testing"
)

func TestDisassemble(t *testing.T) {
	if len(mnemonics) != int(opPrepareUnpack)+1 {
		t.Fatal("incomplete instruction table")
	}
	src, err := os.ReadFile("testdata/workloads.php")
	if err != nil {
		t.Fatal(err)
	}
	p, err := Compile(string(src) + `$f=fn()=>"hidden-content";`)
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err = p.Disassemble(&out); err != nil {
		t.Fatal(err)
	}
	t.Log("\n" + out.String())
	for _, word := range []string{"APPEND", "YIELD", "BRANCH_LT", "NEXT", "CLOSURE", "Weight"} {
		if !strings.Contains(out.String(), word) {
			t.Fatal("missing", word)
		}
	}
	if strings.Contains(out.String(), "hidden-content") {
		t.Fatal("literal shown")
	}
	if err = p.Disassemble(badListingWriter{}); !errors.Is(err, io.ErrClosedPipe) {
		t.Fatal(err)
	}
}

type badListingWriter struct{}

func (badListingWriter) Write([]byte) (int, error) { return 0, io.ErrClosedPipe }
