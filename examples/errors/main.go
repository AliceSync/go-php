// The host receives a failure while PHP is waiting for a price. PHP
// chooses a fallback. Go still sees the original private error.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"time"

	php "github.com/AliceSync/go-php"
)

func run(parent context.Context, w io.Writer) error {
	ctx, cancel := context.WithTimeout(parent, 3*time.Second)
	defer cancel()
	unavailable := errors.New("pricing service unavailable")
	vm := php.New(php.WithErrorObserver(func(_ context.Context, event php.ErrorEvent) {
		fmt.Fprintf(w, "caught=%t type=%s code=%d\n", event.Caught, event.Error.Kind, event.Error.Code)
	}))
	p, err := php.CompileFile("quote.php", `<?php
 try {
     return live_price();
 } catch (RuntimeException $e) {
     return $cached;
 }`)
	if err != nil {
		return err
	}
	if err = vm.Set("cached", 850); err != nil {
		return err
	}

	// Synchronize on the actual callback, never on an arbitrary sleep.
	// Injection is cooperative. The host operation must also return.
	ready := make(chan struct{})
	resume := make(chan error, 1)
	if err = vm.Bind("live_price", func(ctx context.Context) (int64, error) {
		close(ready)
		select {
		case err := <-resume:
			return 0, err
		case <-ctx.Done():
			return 0, ctx.Err()
		}
	}); err != nil {
		return err
	}

	ctx, execution := php.WithExecution(ctx)
	go func() {
		select {
		case <-ready:
			resume <- execution.InjectError(php.Throw("RuntimeException", "No live quote", 503, unavailable))
		case <-ctx.Done():
		}
	}()
	price, err := vm.Run(ctx, p)
	if err != nil {
		return err
	}
	last, err := vm.LastError()
	if err != nil {
		return err
	}
	if last == nil || !errors.Is(last, unavailable) {
		return errors.New("missing private cause")
	}
	_, err = fmt.Fprintf(w, "price=%d source=%s:%d cause_matched=true\n", price.Int(), last.File, last.Line)
	return err
}

func main() {
	ctx := context.Background()
	if len(os.Args) > 2 || len(os.Args) == 2 && os.Args[1] != "-all" {
		log.Fatal("usage: errors [-all]")
	}
	if err := run(ctx, os.Stdout); err != nil {
		log.Fatal(err)
	}
	if len(os.Args) == 2 {
		if err := more(ctx, os.Stdout); err != nil {
			log.Fatal(err)
		}
	}
}
