// This example uses an ephemeral key. For offline builds, keep the same
// 32-byte key in a secret manager at packaging time and at deployment.
package main

import (
	"context"
	"fmt"
	"os"

	php "github.com/AliceSync/go-php"
)

func example(ctx context.Context) (php.Value, error) {
	key, err := php.GenerateKey()
	if err != nil {
		return php.Null(), err
	}
	defer clear(key)
	aad := []byte("catalog/pricing/v3")
	modules, err := php.CompileModules(map[string]string{
		"main.php": `require_once 'lib.php'; return price(10);`,
		"lib.php":  `function price(int $n):int {return discount($n*7);}`,
	})
	if err != nil {
		return php.Null(), err
	}
	box, err := modules.Seal(key, aad)
	if err != nil {
		return php.Null(), err
	}

	// Open once at startup. All sessions can share the immutable modules.
	shared, err := php.OpenModulesContext(ctx, key, box, aad)
	if err != nil {
		return php.Null(), err
	}
	vm := php.New(php.WithModules(shared), php.WithLimits(php.Limits{MaxSteps: 50000}))
	if err := vm.Bind("discount", func(n int64) int64 { return n - 3 }); err != nil {
		return php.Null(), err
	}
	return vm.RunFile(ctx, "main.php")
}
func main() {
	v, err := example(context.Background())
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	fmt.Println(v.Int())
}
