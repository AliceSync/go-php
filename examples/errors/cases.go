package main

import (
	"context"
	"errors"
	"fmt"
	"io"

	php "github.com/AliceSync/go-php"
	"github.com/AliceSync/go-php/pool"
)

func more(ctx context.Context, w io.Writer) error {
	for _, example := range []func(context.Context, io.Writer) error{boundError, scriptError, promotedWarning, hardStops, poolErrors} {
		if err := example(ctx, w); err != nil {
			return err
		}
	}
	return nil
}

// Only the public message and code cross into PHP. Preserve the underlying
// Go error for logging or retry policy, without printing private details.
func boundError(ctx context.Context, w io.Writer) error {
	vm := php.New()
	cause := errors.New("internal inventory lookup failed")
	if err := vm.Bind("available", func() (int64, error) {
		return 0, php.Throw("RuntimeException", "Unavailable", 503, cause)
	}); err != nil {
		return err
	}
	v, err := vm.Eval(ctx, `
        try { return available(); }
        catch (RuntimeException $e) { return $e->getMessage(); }`)
	if err != nil {
		return err
	}
	last, err := vm.LastError()
	if err != nil {
		return err
	}
	if last == nil || !errors.Is(last, cause) {
		return errors.New("lost host cause")
	}
	_, err = fmt.Fprintf(w, "binding public=%s code=%d private_cause=true\n", v.String(), last.Code)
	return err
}

// An uncaught PHP exception is the execution error. Inspect its kind and
// location without parsing text or sending the stack trace to a client.
func scriptError(ctx context.Context, w io.Writer) error {
	p, err := php.CompileFile("payload.php", `<?php
        return json_decode('{', true, 16, JSON_THROW_ON_ERROR);`)
	if err != nil {
		return err
	}
	_, err = php.New().Run(ctx, p)
	var ex *php.Error
	if !errors.Is(err, php.ErrorKind("JsonException")) || !errors.As(err, &ex) {
		return fmt.Errorf("expected JsonException, got %v", err)
	}
	_, err = fmt.Fprintf(w, "uncaught type=%s source=%s:%d\n", ex.Kind, ex.File, ex.Line)
	return err
}

// Promote just one category. The default VM continues after this warning.
func promotedWarning(ctx context.Context, w io.Writer) error {
	vm := php.New(php.WithDiagnostics(php.DiagnosticConfig{
		Categories: php.DiagnosticInvalidArrayValue, Promote: php.DiagnosticWarning,
	}))
	v, err := vm.Eval(ctx, `
        try { return array_sum([1, 'bad']); }
        catch (RuntimeException $e) { return 'invalid'; }`)
	if err != nil {
		return err
	}
	stats, err := vm.LastDiagnostics()
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(w, "diagnostic result=%s warnings=%d promoted=%d\n", v.String(), stats.Warnings, stats.Promoted)
	return err
}

// A hard stop bypasses PHP catch/finally. Release external resources in Go.
func hardStops(ctx context.Context, w io.Writer) error {
	limited := php.New(php.WithLimits(php.Limits{MaxSteps: 100}))
	_, err := limited.Eval(ctx, `try { while (true) {} } catch (Throwable $e) { return 1; }`)
	if !errors.Is(err, php.ErrLimit) {
		return fmt.Errorf("expected instruction limit, got %v", err)
	}
	vm := php.New()
	cause := errors.New("request revoked")
	if err = vm.Bind("check_access", func() error { return php.Abort(cause) }); err != nil {
		return err
	}
	_, err = vm.Eval(ctx, `try { check_access(); } catch (Throwable $e) { return 1; }`)
	if !errors.Is(err, php.ErrAborted) || !errors.Is(err, cause) {
		return fmt.Errorf("expected abort with cause, got %v", err)
	}
	_, err = fmt.Fprintln(w, "hard_stop step_limit=true aborted=true")
	return err
}

func poolErrors(ctx context.Context, w io.Writer) error {
	p, err := php.Compile(`
        try { return intdiv(100, $input); }
        catch (DivisionByZeroError $e) { return null; }`)
	if err != nil {
		return err
	}
	workers, err := pool.New(pool.Config{Size: 1, Program: p})
	if err != nil {
		return err
	}
	first, err := workers.Run(ctx, php.Int(0), nil)
	if err != nil {
		return err
	}
	if first.LastError == nil {
		return errors.New("missing caught exception")
	}
	var next int64
	second, err := workers.Run(ctx, php.Int(4), func(v php.Value) error { next = v.Int(); return nil })
	if err != nil {
		return err
	}
	if second.LastError != nil {
		return errors.New("exception leaked between requests")
	}
	_, err = fmt.Fprintf(w, "pool caught=%s next=%d clean=true\n", first.LastError.Kind, next)
	return err
}
