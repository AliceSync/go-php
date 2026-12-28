package main

import (
	"context"
	php "github.com/AliceSync/go-php"
	"testing"
)

func TestExample(t *testing.T) {
	got, err := example(context.Background())
	if err != nil || got != php.Int(67) {
		t.Fatal(got, err)
	}
}
