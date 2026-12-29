// Command project runs a precompiled shipping app with a separate trusted PHP plugin.
package main

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"embed"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"time"

	php "github.com/AliceSync/go-php"
	"github.com/AliceSync/go-php/pool"
)

//go:embed app/*.php
var app embed.FS

//go:embed plugins/ParcelRate.php
var plugins embed.FS

// The example does both stages in memory. Only the module image is sealed.
// Both PHP sources and the separate plugin are embedded in the executable.
func load(ctx context.Context) (*php.Project, error) {
	root, err := fs.Sub(app, "app")
	if err != nil {
		return nil, err
	}
	built, err := php.CompileProject(ctx, root)
	if err != nil {
		return nil, err
	}

	// Real deployments resolve approved key IDs through a trusted key store.
	key, err := php.GenerateKey()
	if err != nil {
		return nil, err
	}
	defer clear(key)
	const keyID = "shipping-demo"
	codec := php.OpcodeCipher{
		KeyID: keyID,
		Resolve: func(_ context.Context, id string) (cipher.AEAD, error) {
			if id != keyID {
				return nil, php.ErrAuthentication
			}
			block, err := aes.NewCipher(key)
			if err != nil {
				return nil, err
			}
			return cipher.NewGCM(block)
		},
	}
	aad := []byte("shipping/rules/v1")
	image, err := codec.SealModules(ctx, built.Modules(), aad)
	if err != nil {
		return nil, err
	}

	// Authenticate once at startup, then rebuild the process-local class index.
	modules, err := codec.OpenModules(ctx, image, aad)
	if err != nil {
		return nil, err
	}
	return modules.Prepare(ctx)
}

// Simulate a carrier service. Prices are integer cents.
func carrierFee(zone string) (int64, error) {
	switch zone {
	case "local":
		return 350, nil
	case "remote":
		return 850, nil
	default:
		return 0, errors.New("carrier unavailable")
	}
}

func run(ctx context.Context, project *php.Project, out io.Writer) error {
	workers, err := pool.New(pool.Config{
		Project: project, Entry: "main.php", FS: plugins, Size: 2,
		Limits: php.Limits{Timeout: time.Second, MaxSteps: 20000, MaxDepth: 32, MaxMemory: 2 << 20},
		Bind:   func(vm *php.VM) error { return vm.Bind("go_carrier_fee", carrierFee) },
	})
	if err != nil {
		return err
	}
	for _, zone := range []string{"local", "remote", "offline"} {
		var cents int64
		_, err := workers.Run(ctx, php.String(zone), func(v php.Value) error {
			if v.Kind() != php.KindInt || v.Int() < 0 {
				return errors.New("invalid shipping fee")
			}
			cents = v.Int()
			return nil
		})
		if err != nil {
			return err
		}
		if _, err := fmt.Fprintf(out, "%s %d cents\n", zone, cents); err != nil {
			return err
		}
	}
	return nil
}

func main() {
	ctx := context.Background()
	project, err := load(ctx)
	if err == nil {
		err = run(ctx, project, os.Stdout)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
