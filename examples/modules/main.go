// Command modules embeds a closed set of PHP source files and consumes
// a lazy generator. No filesystem lookup occurs while PHP is executing.
package main

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"io"
	"os"
	"time"

	php "github.com/AliceSync/go-php"
)

//go:embed scripts/*.php
var scripts embed.FS

func load() (*php.Modules, error) {
	return php.CompileFS(scripts, "scripts/main.php", "scripts/rules.php")
}

// Use a separate VM for every independent request. The module set can be
// compiled once at startup and shared by all workers.
func run(ctx context.Context, m *php.Modules, out io.Writer) (err error) {
	vm := php.New(php.WithModules(m), php.WithLimits(php.Limits{
		Timeout: 250 * time.Millisecond, MaxSteps: 20000, MaxDepth: 32,
		MaxMemory: 2 << 20, MaxArray: 4096, MaxOutput: 4096,
	}))
	if err = vm.Bind("go_amount", func(price, qty int64) int64 { return price * qty }); err != nil {
		return err
	}
	orders := []map[string]any{
		{"id": "A-01", "price": 60, "qty": 2},
		{"id": "B-02", "price": 25, "qty": 3},
	}
	if err = vm.Set("orders", orders); err != nil {
		return err
	}
	stream, err := vm.RunFile(ctx, "scripts/main.php")
	if err != nil {
		return err
	}
	// Closing handles early returns, including output errors. The request's
	// deadline also applies to cleanup. A canceled request may skip finally.
	defer func() { err = errors.Join(err, vm.CloseGenerator(ctx, stream)) }()
	for {
		id, row, ok, e := vm.Next(ctx, stream)
		if e != nil {
			return e
		}
		if !ok {
			break
		}
		amount, hasAmount := row.Lookup(php.Int(0))
		status, hasStatus := row.Lookup(php.Int(1))
		if !hasAmount || !hasStatus {
			return errors.New("invalid order result")
		}
		label, e := vm.GetProperty(ctx, status, "value")
		if e != nil {
			return e
		}
		if _, e = fmt.Fprintf(out, "%s  %d  %s\n", id.String(), amount.Int(), label.String()); e != nil {
			return e
		}
	}
	n, err := vm.CallMethod(ctx, stream, "getReturn")
	if err != nil {
		return err
	}
	if n.Int() != int64(len(orders)) {
		return fmt.Errorf("unexpected order count %v", n)
	}
	return nil
}
func main() {
	modules, err := load()
	if err == nil {
		// The shared parent context limits the entire multi-call stream.
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		err = run(ctx, modules, os.Stdout)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
