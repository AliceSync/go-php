// Example runtime publishes two verified rule versions, rolls back, and
// shares one budget across three user calls. Run with go run ./examples/runtime.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"strconv"
	"time"

	php "github.com/AliceSync/go-php"
	"github.com/AliceSync/go-php/pool"
)

func publish(ctx context.Context, live *pool.Deployments, version uint64, fee int64, prof *php.Profiler) error {
	m, err := php.CompileModules(map[string]string{
		"main.php": `require_once 'fee.php'; return Fee::total($input);`,
		"fee.php":  `class Fee { public static function total(int $price): int {return $price + ` + strconv.FormatInt(fee, 10) + `;} }`,
	})
	if err != nil {
		return err
	}
	report, err := m.Analyze(ctx)
	if err != nil {
		return err
	}
	// This application expects a closed, acyclic set of dependencies.
	if len(report.Duplicates)+len(report.TypeCycles)+len(report.FileCycles) > 0 {
		return errors.New("unexpected duplicate or cycle")
	}
	for _, d := range report.Dependencies {
		if d.State != php.DependencyResolved && d.State != php.DependencyBuiltin {
			return fmt.Errorf("unresolved %s at %s:%d", d.Kind, d.File, d.Line)
		}
	}
	project, err := m.Prepare(ctx)
	if err != nil {
		return err
	}
	cfg := pool.Config{Size: 2, Entry: "main.php", Project: project, Profiler: prof,
		Diagnostics: &php.DiagnosticConfig{Promote: php.DiagnosticWarning}}
	return live.Publish(ctx, version, cfg, pool.Probe{
		Input: php.Int(100),
		Check: func(v php.Value) error {
			if v != php.Int(100+fee) {
				return errors.New("probe total mismatch")
			}
			return nil
		},
	})
}

func run(ctx context.Context, out io.Writer) error {
	var live pool.Deployments
	first, second := php.NewProfiler(32), php.NewProfiler(32)
	if err := publish(ctx, &live, 1, 25, first); err != nil {
		return err
	}
	first.Reset() // Discard measurements from this example's probes.
	req, err := php.NewRequest(ctx, php.RequestLimits{
		MaxExecutions: 3, MaxSteps: 10000, MaxMemory: 1 << 20, Timeout: 5 * time.Second,
	})
	if err != nil {
		return err
	}
	defer req.Close()
	quote := func() error {
		var price int64
		version, r, e := live.Run(req.Context(), php.Int(200), func(v php.Value) error {
			if v.Kind() != php.KindInt {
				return errors.New("unexpected total type")
			}
			price = v.Int()
			return nil
		})
		if e != nil {
			return e
		}
		_, e = fmt.Fprintf(out, "version=%d source=%d price=%d warnings=%d\n", version.Number, version.Source, price, r.Diagnostics.Warnings)
		return e
	}
	if err = quote(); err != nil {
		return err
	}
	if err = publish(ctx, &live, 2, 40, second); err != nil {
		return err
	}
	second.Reset()
	if err = quote(); err != nil {
		return err
	}
	if err = live.Rollback(ctx, 3, 1); err != nil {
		return err
	}
	if err = quote(); err != nil {
		return err
	}
	_, _, err = live.Run(req.Context(), php.Int(200), nil)
	if !errors.Is(err, php.ErrLimit) {
		return fmt.Errorf("expected a fourth-call limit, got %v", err)
	}
	var calls uint64
	for _, prof := range []*php.Profiler{first, second} {
		for _, c := range prof.Snapshot().Classes {
			if c.Class == "Fee" {
				calls += c.Calls
			}
		}
	}
	_, err = fmt.Fprintf(out, "executions=%d fee_calls=%d fourth=limited\n", req.Stats().Executions, calls)
	return err
}
func main() {
	if err := run(context.Background(), os.Stdout); err != nil {
		log.Fatal(err)
	}
}
