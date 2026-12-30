// Command session lets Go drive a PHP object without borrowing a raw VM.
package main

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"os"
	"time"

	php "github.com/AliceSync/go-php"
	"github.com/AliceSync/go-php/pool"
)

//go:embed rules/*.php
var rules embed.FS

var errUnknown = errors.New("unknown product")

func unitPrice(ctx context.Context, sku string) (int64, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	switch sku {
	case "BOOK":
		return 1250, nil
	case "PEN":
		return 130, nil
	}
	return 0, php.Throw("InvalidArgumentException", "Unavailable product", 1002, errUnknown)
}

type item struct {
	sku      string
	quantity int64
}
type charge struct {
	sku   string
	cents int64
}
type invoice struct {
	rows  []charge
	total int64
}

// Keep only Go data. The ledger, line objects and generator all expire
// when the pool resets this session.
func collect(c *php.Call, ledger php.Value, items []item) (out invoice, err error) {
	for _, it := range items {
		line, e := c.NewObject(`Billing\Line`, php.String(it.sku), php.Int(it.quantity))
		if e != nil {
			return invoice{}, e
		}
		if _, e = c.CallMethod(ledger, "add", line); e != nil {
			return invoice{}, e
		}
	}
	stream, err := c.CallMethod(ledger, "invoice")
	if err != nil {
		return invoice{}, err
	}
	defer func() {
		if e := c.CloseGenerator(stream); e != nil && err == nil {
			err = e
		}
	}()
	for {
		sku, cents, ok, e := c.Next(stream)
		if e != nil {
			return invoice{}, e
		}
		if !ok {
			break
		}
		if sku.Kind() != php.KindString || cents.Kind() != php.KindInt || cents.Int() < 0 || len(out.rows) >= len(items) {
			return invoice{}, errors.New("invalid invoice line")
		}
		out.rows = append(out.rows, charge{sku.String(), cents.Int()})
		out.total += cents.Int()
	}
	total, err := c.CallMethod(stream, "getReturn")
	if err != nil {
		return invoice{}, err
	}
	if total != php.Int(out.total) {
		return invoice{}, errors.New("invoice total mismatch")
	}
	return out, nil
}

const partner int64 = 25

func publish(ctx context.Context, live *pool.Deployments) error {
	project, err := php.CompileProject(ctx, rules)
	if err != nil {
		return err
	}
	cfg := pool.Config{
		Project: project, Entry: "rules/start.php", Size: 2, MaxWaiting: 8,
		Limits: php.Limits{Timeout: time.Second, MaxSteps: 50000, MaxDepth: 16, MaxMemory: 2 << 20, MaxArray: 128},
		Bind:   func(vm *php.VM) error { return vm.Bind("unit_price", unitPrice) },
	}
	return live.Publish(ctx, 1, cfg, pool.Probe{
		Input: php.Int(partner),
		Session: func(c *php.Call, ledger php.Value) error {
			got, err := collect(c, ledger, []item{{"PEN", 2}})
			if err != nil {
				return err
			}
			if got.total != 210 {
				return errors.New("pricing probe failed")
			}
			return nil
		},
	})
}

func quote(ctx context.Context, live *pool.Deployments, items []item) (invoice, error) {
	if len(items) == 0 || len(items) > 100 {
		return invoice{}, errors.New("expected 1 to 100 items")
	}
	var result invoice
	_, _, err := live.RunSession(ctx, php.Int(partner), func(c *php.Call, ledger php.Value) error {
		var e error
		result, e = collect(c, ledger, items)
		return e
	})
	if err != nil {
		return invoice{}, err
	}
	return result, nil
}

func run() error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var live pool.Deployments
	if err := publish(ctx, &live); err != nil {
		return err
	}
	bill, err := quote(ctx, &live, []item{{"BOOK", 1}, {"PEN", 2}, {"BOOK", 2}})
	if err != nil {
		return err
	}
	for _, row := range bill.rows {
		fmt.Printf("%s %d\n", row.sku, row.cents)
	}
	fmt.Printf("total %d cents\n", bill.total)
	return nil
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
