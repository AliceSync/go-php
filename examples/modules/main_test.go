package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"testing"
)

type failedWriter struct{}

func (failedWriter) Write([]byte) (int, error) { return 0, io.ErrClosedPipe }
func TestModuleExample(t *testing.T) {
	m, e := load()
	if e != nil {
		t.Fatal(e)
	}
	var buf bytes.Buffer
	if e = run(context.Background(), m, &buf); e != nil {
		t.Fatal(e)
	}
	if buf.String() != "A-01  120  ready\nB-02  75  hold\n" {
		t.Fatal(buf.String())
	}
	if e = run(context.Background(), m, failedWriter{}); !errors.Is(e, io.ErrClosedPipe) {
		t.Fatal(e)
	}
	c, cancel := context.WithCancel(context.Background())
	cancel()
	if e = run(c, m, &buf); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
}
