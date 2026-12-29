package main

import (
	"bytes"
	"context"
	"errors"
	"testing"
)

func TestRuntime(t *testing.T) {
	var b bytes.Buffer
	if err := run(context.Background(), &b); err != nil {
		t.Fatal(err)
	}
	if b.String() != `version=1 source=1 price=225 warnings=0
version=2 source=2 price=240 warnings=0
version=3 source=1 price=225 warnings=0
executions=3 fee_calls=3 fourth=limited
` {
		t.Fatal(b.String())
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := run(ctx, &b); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}
