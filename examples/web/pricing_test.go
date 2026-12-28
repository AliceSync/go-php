package main

import (
	"context"
	"errors"
	"runtime"
	"testing"

	php "github.com/AliceSync/go-php"
	"github.com/AliceSync/go-php/pool"
)

// Independent integer calculation, including both promotion boundaries.
func expected(o order) quote {
	var q quote
	for i, n := range o.qty {
		q.Subtotal += catalog[i].Price * n
	}
	return expectedSubtotal(o, q.Subtotal)
}

func expectedSubtotal(o order, cents int64) quote {
	q := quote{Subtotal: cents}
	switch o.tier {
	case "gold":
		q.Member = (q.Subtotal + 5) / 10
	case "silver":
		q.Member = (q.Subtotal + 10) / 20
	}
	if q.Subtotal >= 100000 {
		q.Promotion = 12000
	} else if q.Subtotal >= 50000 {
		q.Promotion = 5000
	}
	if o.delivery == "express" {
		q.Shipping = 2000
	} else if q.Subtotal < 29900 {
		q.Shipping = 1200
	}
	q.Total = q.Subtotal - q.Member - q.Promotion + q.Shipping
	return q
}

func forEachOrder(run func(order)) {
	for _, tier := range []string{"regular", "silver", "gold"} {
		for _, delivery := range []string{"standard", "express"} {
			for _, a := range []int64{0, 1, 2, 3, 20} {
				for _, b := range []int64{0, 1, 2, 3, 4, 20} {
					for _, c := range []int64{0, 1, 2, 3, 4, 20} {
						run(order{tier, delivery, [len(catalog)]int64{a, b, c}})
					}
				}
			}
		}
	}
}

func TestPricing(t *testing.T) {
	p, err := newPricing(2, 2)
	if err != nil {
		t.Fatal(err)
	}
	forEachOrder(func(o order) {
		got, r, err := calculate(context.Background(), p, o)
		if o.qty == [len(catalog)]int64{} {
			if !errors.Is(err, errOrder) || r.Slot != 0 {
				t.Fatal("empty order accepted")
			}
			return
		}
		if err != nil || got != expected(o) || r.Slot == 0 || r.Stats.Steps < 1 || r.Stats.OutputBytes != 0 {
			t.Fatalf("%+v: got %+v, want %+v, report %+v, err %v", o, got, expected(o), r, err)
		}
	})
	if s := p.Stats(); s.Completed != 1074 || s.Failed != 0 || s.Rebuilt != 0 {
		t.Fatal(s)
	}
}

func TestPriceBoundaries(t *testing.T) {
	p, err := php.CompileFile("pricing.php", ruleSource)
	if err != nil {
		t.Fatal(err)
	}
	// Custom catalog prices hit half-cent rounding and the exact threshold
	// on each side. Use a single-item cart so the unit price is the subtotal.
	for _, cents := range []int64{1, 4, 5, 6, 9, 10, 11, 29900 - 1, 29900, 29900 + 1, 50000 - 1, 50000, 50000 + 1, 100000 - 1, 100000, 100000 + 1} {
		cfg := pricingConfig(p, 1, 0)
		cfg.Bind = func(vm *php.VM) error {
			return vm.Bind("go_unit_price", func(string) int64 { return cents })
		}
		worker, err := pool.New(cfg)
		if err != nil {
			t.Fatal(err)
		}
		for _, tier := range []string{"regular", "silver", "gold"} {
			for _, delivery := range []string{"standard", "express"} {
				o := order{tier, delivery, [len(catalog)]int64{1}}
				input, _, err := o.input()
				if err != nil {
					t.Fatal(err)
				}
				var got quote
				_, err = worker.Run(context.Background(), input, func(v php.Value) error {
					var e error
					got, e = readQuote(v, cents)
					return e
				})
				if want := expectedSubtotal(o, cents); err != nil || got != want {
					t.Fatalf("%s %s %d: got %+v, want %+v, err %v", tier, delivery, cents, got, want, err)
				}
			}
		}
	}
}

func TestRejectBadResult(t *testing.T) {
	for _, src := range []string{
		"null", "[1,2,3,4,5]",
		"['subtotal'=>12900,'member'=>0,'promotion'=>0,'shipping'=>0,'total'=>'12900']",
		"['subtotal'=>12900,'member'=>0,'promotion'=>0,'shipping'=>0,'total'=>12800]",
		"['subtotal'=>12900,'member'=>0,'promotion'=>-1,'shipping'=>0,'total'=>12901]",
		"['subtotal'=>12900,'member'=>0,'promotion'=>0,'shipping'=>PHP_INT_MAX,'total'=>0]",
		"['subtotal'=>12800,'member'=>0,'promotion'=>0,'shipping'=>0,'total'=>12800]",
		"['subtotal'=>12900,'member'=>12800,'promotion'=>300,'shipping'=>1200,'total'=>1000]",
		"['subtotal'=>12900,'member'=>0,'promotion'=>0,'shipping'=>0,'total'=>12900,'extra'=>1]",
	} {
		v, e := php.New().Eval(context.Background(), "return "+src+";")
		if e != nil {
			t.Fatal(e)
		}
		if _, err := readQuote(v, 12900); !errors.Is(err, errResult) {
			t.Fatal(src)
		}
	}
}

var sampleOrders = []order{
	{"silver", "standard", [len(catalog)]int64{1, 1, 1}},
	{"regular", "express", [len(catalog)]int64{0, 1, 0}},
	{"gold", "express", [len(catalog)]int64{2, 1, 2}},
	{"gold", "standard", [len(catalog)]int64{0, 0, 1}},
}

func BenchmarkQuote(b *testing.B) {
	program, e := php.CompileFile("pricing.php", ruleSource)
	if e != nil {
		b.Fatal(e)
	}
	ctx := context.Background()
	for _, name := range []string{"Fresh", "PoolReset", "Pool"} {
		b.Run(name, func(b *testing.B) {
			cfg := pricingConfig(program, runtime.GOMAXPROCS(0), 16)
			cfg.DiscardBuffers = name == "PoolReset"
			p, err := pool.New(cfg)
			if err != nil {
				b.Fatal(err)
			}
			b.ReportAllocs()
			b.ResetTimer()
			b.RunParallel(func(pb *testing.PB) {
				i := 0
				for pb.Next() {
					o := sampleOrders[i%len(sampleOrders)]
					i++
					var q quote
					var err error
					if name == "Fresh" {
						q, err = oneShot(ctx, cfg, o)
					} else {
						q, _, err = calculate(ctx, p, o)
					}
					if err != nil || q != expected(o) {
						b.Errorf("quote %v %v", q, err)
						return
					}
				}
			})
		})
	}
}

func oneShot(ctx context.Context, cfg pool.Config, o order) (quote, error) {
	v, n, e := o.input()
	if e != nil {
		return quote{}, e
	}
	vm := php.New(php.WithLimits(cfg.Limits))
	if e = bindCatalog(vm); e != nil {
		return quote{}, e
	}
	if e = vm.Set("input", v); e != nil {
		return quote{}, e
	}
	out, e := vm.Run(ctx, cfg.Program)
	if e != nil {
		return quote{}, e
	}
	return readQuote(out, n)
}
