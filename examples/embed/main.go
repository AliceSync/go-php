// Command embed loads an embedded PHP program and calls it from Go.
package main

import (
	"context"
	_ "embed"
	"fmt"
	"io"
	"os"
	"time"

	php "github.com/AliceSync/go-php"
)

//go:embed rank.php
var source string

func run(ctx context.Context, out io.Writer) error {
	program, err := php.CompileFile("rank.php", source)
	if err != nil {
		return err
	}

	vm := php.New(php.WithLimits(php.Limits{MaxSteps: 100000, MaxMemory: 4 << 20}))
	if err = vm.Bind("go_score", func(points, bonus int64) int64 { return 2*points + bonus }); err != nil {
		return err
	}
	if err = vm.Set("bonus", 3); err != nil {
		return err
	}
	ranking, err := vm.Run(ctx, program)
	if err != nil {
		return err
	}

	rows, err := php.FromGo([]map[string]any{
		{"name": "阿青", "points": 18},
		{"name": "小林", "points": 25},
		{"name": "小余", "points": 25},
	})
	if err != nil {
		return err
	}
	top, err := vm.CallMethod(ctx, ranking, "top", rows, php.Int(2))
	if err != nil {
		return err
	}
	for _, entry := range top.Pairs() {
		name, hasName := entry.Value.Lookup(php.String("name"))
		score, hasScore := entry.Value.Lookup(php.String("score"))
		if !hasName || !hasScore {
			return fmt.Errorf("missing ranking fields")
		}
		label, err := vm.Call(ctx, "label", name, score)
		if err != nil {
			return err
		}
		if _, err = fmt.Fprintln(out, label.String()); err != nil {
			return err
		}
	}
	return nil
}

func main() {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := run(ctx, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
