package php_test

import (
	"errors"
	"testing"

	php "github.com/AliceSync/go-php"
	"github.com/AliceSync/go-php/pool"
)

// The same 262-file workload as BenchmarkProject256. Analyze scans all
// modules; Publish warms one small entry on each of four private slots.
func BenchmarkDeploy256(b *testing.B) {
	files, _, four := project256Sources()
	m, err := php.CompileModules(files)
	if err != nil {
		b.Fatal(err)
	}
	p, err := m.Prepare(ctx)
	if err != nil {
		b.Fatal(err)
	}
	cfg := pool.Config{Project: p, Entry: "lazy.php", Size: 4}
	probe := pool.Probe{Check: func(v php.Value) error {
		if v != four {
			return errors.New("wrong amount")
		}
		return nil
	}}
	b.Run("Analyze", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			r, err := m.Analyze(ctx)
			if err != nil || len(r.Files) != 262 || r.Types != 259 || len(r.Dependencies) != 1040 || len(r.FileCycles)+len(r.TypeCycles)+len(r.Duplicates) != 0 {
				b.Fatal("report", err)
			}
		}
	})
	b.Run("Publish4", func(b *testing.B) {
		var d pool.Deployments
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			if err := d.Publish(ctx, uint64(i)+1, cfg, probe); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("Pool", func(b *testing.B) {
		workers, err := pool.New(cfg)
		if err != nil {
			b.Fatal(err)
		}
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			if _, err := workers.Run(ctx, php.Null(), probe.Check); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("Versioned", func(b *testing.B) {
		var d pool.Deployments
		if err := d.Publish(ctx, 1, cfg, probe); err != nil {
			b.Fatal(err)
		}
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			if _, _, err := d.Run(ctx, php.Null(), probe.Check); err != nil {
				b.Fatal(err)
			}
		}
	})
}
