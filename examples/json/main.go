// Command json builds a UTF-8 message preview using a pool of PHP VMs.
package main

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"os"
	"time"

	php "github.com/AliceSync/go-php"
	"github.com/AliceSync/go-php/pool"
)

//go:embed preview.php
var rule string

var errTooLarge = errors.New("message exceeds 16 KiB")

func build() (*pool.Pool, error) {
	program, err := php.CompileFile("preview.php", rule)
	if err != nil {
		return nil, err
	}
	return pool.New(pool.Config{
		Program: program, Size: 4, MaxWaiting: 16,
		Limits: php.Limits{Timeout: time.Second, MaxSteps: 20000, MaxDepth: 16, MaxArray: 64, MaxMemory: 1 << 20},
	})
}

func preview(ctx context.Context, p *pool.Pool, input string) (string, error) {
	// Bound host data before allocating a slot. Treat input as data only.
	if len(input) > 16<<10 {
		return "", errTooLarge
	}
	var result string
	_, err := p.Run(ctx, php.String(input), func(v php.Value) error {
		if v.Kind() != php.KindString {
			return errors.New("invalid result type")
		}
		result = v.String()
		return nil
	})
	if err != nil {
		return "", err
	}
	return result, nil
}

func run() error {
	p, err := build()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	out, err := preview(ctx, p, `{"id":9223372036854775808,"body":"您的订单已发货📦，点击查看物流进度"}`)
	if err != nil {
		return err
	}
	fmt.Println(out)

	// Distinguish PHP decoding errors from application validation or limits.
	_, err = preview(ctx, p, `{"body":}`)
	var ex *php.Error
	if errors.As(err, &ex) && ex.Kind == "JsonException" {
		fmt.Printf("JSON error %d\n", ex.Code)
		return nil
	}
	if err == nil {
		return errors.New("malformed JSON was accepted")
	}
	return err
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
