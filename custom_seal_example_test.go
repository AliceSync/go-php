package php_test

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"fmt"
	"log"

	php "github.com/AliceSync/go-php"
)

// The example generates an ephemeral key. A service would resolve each
// approved ID from its own trusted key store and enforce tenant policy.
func ExampleOpcodeCipher() {
	key, err := php.GenerateKey()
	if err != nil {
		log.Fatal(err)
	}
	defer clear(key)
	c := php.OpcodeCipher{
		KeyID: "orders-v3",
		Resolve: func(ctx context.Context, id string) (cipher.AEAD, error) {
			if id != "orders-v3" {
				return nil, php.ErrAuthentication
			}
			block, err := aes.NewCipher(key)
			if err != nil {
				return nil, err
			}
			return cipher.NewGCM(block)
		},
	}

	ctx := context.Background()
	aad := []byte("acme/orders/release-17")
	m, err := php.CompileModules(map[string]string{
		"main.php":  `require_once "rules.php"; return cost(6);`,
		"rules.php": `function cost(int $n):int { return $n*7; }`,
	})
	if err != nil {
		log.Fatal(err)
	}
	box, err := c.SealModules(ctx, m, aad)
	if err != nil {
		log.Fatal(err)
	}
	loaded, err := c.OpenModules(ctx, box, aad)
	if err != nil {
		log.Fatal(err)
	}
	vm := php.New(php.WithModules(loaded))
	result, err := vm.RunFile(ctx, "main.php")
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(result.Int())
	// Output: 42
}
