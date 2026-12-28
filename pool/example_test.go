package pool_test

import (
	"context"
	"fmt"
	"log"
	"time"

	php "github.com/AliceSync/go-php"
	"github.com/AliceSync/go-php/pool"
)

func ExamplePool_Run() {
	// At startup, compile the rule and bind the same Go function in each VM.
	program, err := php.Compile(`return unit_price($input['sku']) * $input['qty'];`)
	if err != nil {
		log.Fatal(err)
	}
	prices := map[string]int64{"A": 21} // read-only after startup
	workers, err := pool.New(pool.Config{
		Program: program, Size: 4, MaxWaiting: 16,
		Limits: php.Limits{MaxSteps: 10_000, MaxDepth: 16, Timeout: 100 * time.Millisecond},
		Bind: func(vm *php.VM) error {
			return vm.Bind("unit_price", func(sku string) int64 { return prices[sku] })
		},
	})
	if err != nil {
		log.Fatal(err)
	}

	// Each request has its own input and deadline. Copy out plain Go data.
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	input, err := php.FromGo(map[string]any{"sku": "A", "qty": 2})
	if err != nil {
		log.Fatal(err)
	}
	var cents int64
	_, err = workers.Run(ctx, input, func(v php.Value) error {
		if v.Kind() != php.KindInt || v.Int() <= 0 {
			return fmt.Errorf("invalid price")
		}
		cents = v.Int()
		return nil
	})
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(cents)
	// Output: 42
}
