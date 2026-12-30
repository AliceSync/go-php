// Run all builtin examples, or inspect a single function by name.
package main

import (
	"context"
	_ "embed"
	"fmt"
	"io"
	"os"
	"strings"

	php "github.com/AliceSync/go-php"
)

//go:embed orders.php
var orders string

type example struct{ signature, setup, expr, want string }
type group struct {
	title, note string
	rows        []example
}

func (e example) name() string {
	name, _, _ := strings.Cut(e.signature, "(")
	return name
}

func (e example) source() string {
	return strings.TrimSpace(e.setup + " return (" + e.expr + ") === (" + e.want + ");")
}

func (e example) run(ctx context.Context, fast bool) error {
	vm := php.New(php.WithOptimizations(fast))
	got, err := vm.Eval(ctx, e.source())
	if err != nil {
		return fmt.Errorf("%s: %w", e.name(), err)
	}
	if got != php.Bool(true) {
		return fmt.Errorf("%s failed: %s", e.name(), e.source())
	}
	return nil
}

func invoice(ctx context.Context) (string, error) {
	vm := php.New()
	prices := map[string]int64{"A": 125, "B": 80}
	err := vm.Bind("unit_price", func(sku string) (int64, error) {
		p, ok := prices[sku]
		if !ok {
			return 0, php.Throw("InvalidArgumentException", "Unknown SKU", 400, nil)
		}
		return p, nil
	})
	if err != nil {
		return "", err
	}
	lines := []map[string]any{
		{"id": 7, "sku": " a ", "qty": 2},
		{"id": 8, "sku": "C", "qty": 0},
		{"id": 9, "sku": "B", "qty": 3},
	}
	if err = vm.Set("lines", lines); err != nil {
		return "", err
	}
	p, err := php.CompileFile("orders.php", orders)
	if err != nil {
		return "", err
	}
	result, err := vm.Run(ctx, p)
	if err != nil {
		return "", err
	}
	return result.String(), nil
}

func run(ctx context.Context, w io.Writer, args []string) error {
	if len(args) > 1 {
		return fmt.Errorf("usage: builtins [-list|-markdown|function]")
	}
	var name string
	if len(args) > 0 {
		name = strings.ToLower(args[0])
		switch name {
		case "-list":
			_, err := fmt.Fprintln(w, strings.Join(php.BuiltinNames(), "\n"))
			return err
		case "-markdown":
			_, err := io.WriteString(w, manual())
			return err
		}
	}
	n := 0
	for _, g := range catalog {
		for _, e := range g.rows {
			if name != "" && name != e.name() {
				continue
			}
			if err := e.run(ctx, true); err != nil {
				return err
			}
			if name != "" {
				_, err := fmt.Fprintf(w, "%s\n%s\n=> %s\n", e.signature, strings.TrimSpace(e.setup+" "+e.expr+";"), e.want)
				return err
			}
			n++
		}
	}
	if name != "" {
		return fmt.Errorf("unknown builtin %q (use -list)", name)
	}
	body, err := invoice(ctx)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(w, "%d builtin examples passed\norders.php => %s\n", n, body)
	return err
}
func main() {
	if err := run(context.Background(), os.Stdout, os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
