package main

import (
	"context"
	"strings"
	"testing"
)

func TestEmbedding(t *testing.T) {
	var out strings.Builder
	if err := run(context.Background(), &out); err != nil {
		t.Fatal(err)
	}
	if out.String() != "小林 / 53\n小余 / 53\n" {
		t.Fatal(out.String())
	}
}
