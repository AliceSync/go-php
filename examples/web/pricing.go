package main

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"time"

	php "github.com/AliceSync/go-php"
	"github.com/AliceSync/go-php/pool"
)

//go:embed pricing.php
var ruleSource string

type product struct {
	SKU, Name, Art string
	Price          int64
	key            php.Value
}

func newProduct(sku, name, art string, price int64) product {
	return product{sku, name, art, price, php.String(sku)}
}

// The client can only select products and quantities. Prices are integer cents.
var catalog = [...]product{
	newProduct("K75", "机械键盘", "keyboard", 39900),
	newProduct("M20", "无线鼠标", "mouse", 12900),
	newProduct("H80", "降噪耳机", "headphones", 29900),
}

const maxQuantity = 20

type order struct {
	tier, delivery string
	qty            [len(catalog)]int64
}

type quote struct {
	Subtotal  int64 `json:"subtotal"`
	Member    int64 `json:"member"`
	Promotion int64 `json:"promotion"`
	Shipping  int64 `json:"shipping"`
	Total     int64 `json:"total"`
}

var (
	errOrder  = errors.New("invalid order")
	errResult = errors.New("invalid pricing result")
)

func productIndex(sku string) int {
	for i, p := range catalog {
		if sku == p.SKU {
			return i
		}
	}
	return -1
}

func unitPrice(sku string) int64 {
	if i := productIndex(sku); i >= 0 {
		return catalog[i].Price
	}
	return 0
}

func bindCatalog(vm *php.VM) error {
	return vm.Bind("go_unit_price", unitPrice)
}

// Only fixed catalog and enum strings are shared. A request cannot grow
// this table or leave its own data in it.
func choices(names ...string) map[string]php.Value {
	values := make(map[string]php.Value, len(names))
	for _, name := range names {
		values[name] = php.String(name)
	}
	return values
}

var (
	tiers           = choices("regular", "silver", "gold")
	shippingOptions = choices("standard", "express")
)

// Preserve catalog order even when the JSON object used a different key order.
func (o order) input() (php.Value, int64, error) {
	tier, tierOK := tiers[o.tier]
	delivery, deliveryOK := shippingOptions[o.delivery]
	if !tierOK || !deliveryOK {
		return php.Null(), 0, errOrder
	}
	var rows [len(catalog)]php.Pair
	var subtotal int64
	n := 0
	for i, qty := range o.qty {
		if qty == 0 {
			continue
		}
		if qty < 0 || qty > maxQuantity {
			return php.Null(), 0, errOrder
		}
		p := catalog[i]
		rows[n] = php.Pair{Key: p.key, Value: php.Int(qty)}
		subtotal += p.Price * qty
		n++
	}
	if n == 0 {
		return php.Null(), 0, errOrder
	}
	items, err := php.Array(rows[:n]...)
	if err != nil {
		return php.Null(), 0, err
	}
	v, err := php.Array(
		php.Pair{Key: php.String("items"), Value: items},
		php.Pair{Key: php.String("tier"), Value: tier},
		php.Pair{Key: php.String("delivery"), Value: delivery},
	)
	return v, subtotal, err
}

// Verify the script's contract before any result is returned to the caller.
// Bound each field before arithmetic, including malformed PHP_INT_MAX values.
func readQuote(v php.Value, subtotal int64) (quote, error) {
	if v.Kind() != php.KindArray || v.Len() != 5 {
		return quote{}, errResult
	}
	var q quote
	fields := [...]struct {
		name string
		dest *int64
		max  int64
	}{
		{"subtotal", &q.Subtotal, subtotal}, {"member", &q.Member, subtotal},
		{"promotion", &q.Promotion, subtotal}, {"shipping", &q.Shipping, 2000},
		{"total", &q.Total, subtotal + 2000},
	}
	for _, f := range fields {
		x, ok := v.Lookup(php.String(f.name))
		if !ok || x.Kind() != php.KindInt || x.Int() < 0 || x.Int() > f.max {
			return quote{}, errResult
		}
		*f.dest = x.Int()
	}
	if q.Subtotal != subtotal || q.Member+q.Promotion > subtotal || q.Total != subtotal-q.Member-q.Promotion+q.Shipping {
		return quote{}, errResult
	}
	return q, nil
}

func calculate(ctx context.Context, p *pool.Pool, o order) (quote, pool.Report, error) {
	input, subtotal, err := o.input()
	if err != nil {
		return quote{}, pool.Report{}, err
	}
	var q quote
	report, err := p.Run(ctx, input, func(v php.Value) error {
		var decodeErr error
		q, decodeErr = readQuote(v, subtotal)
		return decodeErr
	})
	if err != nil {
		return quote{}, report, err
	}
	return q, report, nil
}

func pricingConfig(program *php.Program, size, queue int) pool.Config {
	return pool.Config{
		Program: program, Size: size, MaxWaiting: queue, Bind: bindCatalog,
		Limits: php.Limits{
			Timeout: 100 * time.Millisecond, MaxSteps: 10_000, MaxDepth: 16,
			MaxArray: 32, MaxMemory: 256 << 10, MaxOutput: 128,
		},
	}
}

// Only trusted, embedded code is compiled. Exercise the callback and a known
// result before serving. The probe does not affect the live pool's counters.
func newPricing(size, queue int) (*pool.Pool, error) {
	program, err := php.CompileFile("pricing.php", ruleSource)
	if err != nil {
		return nil, err
	}
	probe, err := pool.New(pricingConfig(program, 1, 0))
	if err != nil {
		return nil, err
	}
	got, _, err := calculate(context.Background(), probe, order{
		tier: "silver", delivery: "standard", qty: [len(catalog)]int64{1, 1, 1},
	})
	if err != nil {
		return nil, fmt.Errorf("pricing probe: %w", err)
	}
	if got != (quote{Subtotal: 82700, Member: 4135, Promotion: 5000, Total: 73565}) {
		return nil, errors.New("pricing probe failed")
	}
	return pool.New(pricingConfig(program, size, queue))
}
