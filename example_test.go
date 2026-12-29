package php_test

import (
	"context"
	"fmt"
	"log"

	php "github.com/AliceSync/go-php"
)

// Compile once. Each session has independent globals and Go bindings.
func ExampleCompile() {
	program, err := php.Compile(`return unit_price($input['sku']) * $input['qty'];`)
	if err != nil {
		log.Fatal(err)
	}
	vm := php.New()
	prices := map[string]int64{"A": 21}
	if err := vm.Bind("unit_price", func(sku string) int64 { return prices[sku] }); err != nil {
		log.Fatal(err)
	}
	input, err := php.FromGo(map[string]any{"sku": "A", "qty": 2})
	if err != nil {
		log.Fatal(err)
	}
	if err := vm.SetValue("input", input); err != nil {
		log.Fatal(err)
	}
	result, err := vm.Run(context.Background(), program)
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(result.Int())
	// Output: 42
}
