package main

import (
	"bytes"
	"context"
	"errors"
	"testing"

	php "github.com/AliceSync/go-php"
)

func TestShipping(t *testing.T) {
	ctx := context.Background()
	project, err := load(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if s := project.Stats(); s != (php.ProjectStats{Files: 5, Types: 3, PrelinkedTypes: 3}) {
		t.Fatal(s)
	}
	if _, ok := project.ClassFile("ParcelRate"); ok || project.HasFile("plugins/ParcelRate.php") {
		t.Fatal("plugin unexpectedly bundled")
	}
	var out bytes.Buffer
	if err := run(ctx, project, &out); err != nil {
		t.Fatal(err)
	}
	// Minimum fee, regular fee, then the fallback on a reused VM.
	if want := "local 500 cents\nremote 850 cents\noffline 1200 cents\n"; out.String() != want {
		t.Fatalf("got %q, want %q", out.String(), want)
	}
}

func TestAbortBypassesFallback(t *testing.T) {
	ctx := context.Background()
	project, err := load(ctx)
	if err != nil {
		t.Fatal(err)
	}
	vm := php.New(php.WithProject(project), php.WithFS(plugins))
	if err := vm.Set("input", "local"); err != nil {
		t.Fatal(err)
	}
	denied := errors.New("access denied")
	if err := vm.Bind("go_carrier_fee", func(string) (int64, error) {
		return 0, php.Abort(denied)
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := vm.RunFile(ctx, "main.php"); !errors.Is(err, denied) || !errors.Is(err, php.ErrAborted) {
		t.Fatalf("abort was not propagated: %v", err)
	}
}
