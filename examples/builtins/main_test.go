package main

import (
	"bytes"
	"context"
	"os"
	"slices"
	"strings"
	"testing"

	php "github.com/AliceSync/go-php"
)

func TestCatalog(t *testing.T) {
	var names []string
	for _, g := range catalog {
		for _, e := range g.rows {
			names = append(names, e.name())
			t.Run(e.name(), func(t *testing.T) {
				if !strings.Contains(e.source(), e.name()+"(") {
					t.Fatal("example does not call its builtin")
				}
				for _, fast := range []bool{false, true} {
					if err := e.run(context.Background(), fast); err != nil {
						t.Fatal(err)
					}
				}
			})
		}
	}
	slices.Sort(names)
	if !slices.Equal(names, php.BuiltinNames()) {
		t.Fatalf("examples differ from builtin registry: %v", names)
	}
	got, err := os.ReadFile("../../docs/BUILTINS.md")
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != manual() {
		t.Fatal("regenerate docs/BUILTINS.md with go run ./examples/builtins -markdown")
	}
}
func TestCLI(t *testing.T) {
	var b bytes.Buffer
	ctx := context.Background()
	if err := run(ctx, &b, nil); err != nil || !strings.HasSuffix(b.String(), "orders.php => {\"ids\":[7,9],\"cents\":490}\n") {
		t.Fatal(b.String(), err)
	}
	b.Reset()
	if err := run(ctx, &b, []string{"-list"}); err != nil || !slices.Equal(strings.Fields(b.String()), php.BuiltinNames()) {
		t.Fatal(b.String(), err)
	}
	b.Reset()
	if err := run(ctx, &b, []string{"ARRAY_COLUMN"}); err != nil || !strings.HasSuffix(b.String(), "=> [7 => 2]\n") {
		t.Fatal(b.String(), err)
	}
	if err := run(ctx, &b, []string{"phpinfo()"}); err == nil {
		t.Fatal("accepted a noncatalog name")
	}
}
