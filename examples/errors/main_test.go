package main

import (
	"bytes"
	"context"
	"errors"
	"testing"
)

func TestQuote(t *testing.T) {
	var b bytes.Buffer
	if err := run(context.Background(), &b); err != nil {
		t.Fatal(err)
	}
	if b.String() != "caught=true type=RuntimeException code=503\nprice=850 source=quote.php:3 cause_matched=true\n" {
		t.Fatal(b.String())
	}
	ctx, stop := context.WithCancel(context.Background())
	stop()
	if err := run(ctx, &b); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestErrorCases(t *testing.T) {
	var b bytes.Buffer
	if err := more(context.Background(), &b); err != nil {
		t.Fatal(err)
	}
	const want = `binding public=Unavailable code=503 private_cause=true
uncaught type=JsonException source=payload.php:2
diagnostic result=invalid warnings=1 promoted=1
hard_stop step_limit=true aborted=true
pool caught=DivisionByZeroError next=25 clean=true
`
	if b.String() != want {
		t.Fatal(b.String())
	}
}
