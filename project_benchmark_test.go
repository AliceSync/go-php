package php_test

import (
	"context"
	"fmt"
	"runtime"
	"strings"
	"testing"

	php "github.com/AliceSync/go-php"
	"github.com/AliceSync/go-php/pool"
)

// 256 implementations, three shared dependencies and three entry points.
// Both eager paths require the same 259 files in dependency order. The
// sparse paths execute identical calculations on four nonadjacent classes.
func project256Sources() (files map[string]string, all, four php.Value) {
	files = map[string]string{
		"App/Rule.php": `namespace App;
			interface Rule { public function amount(int $units): int; }`,
		"App/Scale.php": `namespace App;
			trait Scale {
				protected function scale(int $units): int { return $this->rate * $units; }
			}`,
		"App/BasePrice.php": `namespace App;
			abstract class BasePrice implements Rule {
				use Scale;
				public function __construct(protected int $rate) {}
			}`,
	}
	var imports, full, sparse strings.Builder
	for _, name := range []string{"Rule", "Scale", "BasePrice"} {
		fmt.Fprintf(&imports, "require_once 'App/%s.php';\n", name)
	}
	var sum, subset int64
	for i := 0; i < 256; i++ {
		path := fmt.Sprintf("App/Price%d.php", i)
		files[path] = fmt.Sprintf(`namespace App;
			final class Price%d extends BasePrice {
				public function amount(int $units): int {
					return $this->scale($units) + %d;
				}
			}`, i, i)
		fmt.Fprintf(&imports, "require_once '%s';\n", path)
		rate := 2 + i%17
		call := fmt.Sprintf("$sum += (new Price%d(%d))->amount(5);\n", i, rate)
		value := int64(rate*5 + i)
		full.WriteString(call)
		sum += value
		switch i {
		case 0, 73, 166, 255:
			sparse.WriteString(call)
			subset += value
		}
	}
	entry := func(deps, calls string) string {
		return "namespace App;\n" + deps + "$sum = 0;\n" + calls + "return $sum;"
	}
	files["all.php"] = entry(imports.String(), full.String())
	files["four.php"] = entry(imports.String(), sparse.String())
	files["lazy.php"] = entry("", sparse.String())
	return files, php.Int(sum), php.Int(subset)
}

// BenchmarkProject256 measures construction separately from request costs.
// Each request includes RunFile, verification and ResetForReuse. Both VM
// configurations start from the same decoded image.
func BenchmarkProject256(b *testing.B) {
	ctx := context.Background()
	files, all, four := project256Sources()
	m, err := php.CompileModules(files)
	if err != nil {
		b.Fatal(err)
	}
	raw, err := m.MarshalBinary()
	if err != nil {
		b.Fatal(err)
	}
	m, err = php.LoadModules(raw)
	if err != nil {
		b.Fatal(err)
	}
	project, err := m.Prepare(ctx)
	if err != nil {
		b.Fatal(err)
	}
	b.Run("Setup", func(b *testing.B) {
		for _, stage := range []struct {
			name  string
			build func() (*php.Modules, error)
		}{
			{"CompilePrepare", func() (*php.Modules, error) { return php.CompileModules(files) }},
			{"LoadPrepare", func() (*php.Modules, error) { return php.LoadModules(raw) }},
			{"Prepare", func() (*php.Modules, error) { return m, nil }},
		} {
			b.Run(stage.name, func(b *testing.B) {
				var built *php.Project
				b.ReportAllocs()
				b.ResetTimer()
				if stage.name == "LoadPrepare" {
					b.ReportMetric(float64(len(raw)), "bytes/image")
				}
				for i := 0; i < b.N; i++ {
					set, err := stage.build()
					if err != nil {
						b.Fatal(err)
					}
					built, err = set.Prepare(ctx)
					if err != nil || built == nil {
						b.Fatal("prepare", err)
					}
				}
				b.StopTimer()
				// Verify the resulting project without timing execution as setup.
				vm := php.New(php.WithProject(built))
				if got, err := vm.RunFile(ctx, "lazy.php"); err != nil || got != four {
					b.Fatalf("lazy.php got %v, want %v, error %v", got, four, err)
				}
			})
		}
	})
	modules, prepared := php.WithModules(m), php.WithProject(project)
	for _, tc := range []struct {
		name, entry string
		option      php.Option
		want        php.Value
		loaded      int
	}{
		{"UseAll/ModulesRequire", "all.php", modules, all, 260},
		{"UseAll/ProjectRequire", "all.php", prepared, all, 260},
		{"UseFour/ModulesRequire", "four.php", modules, four, 260},
		{"UseFour/ProjectRequire", "four.php", prepared, four, 260},
		{"UseFour/ProjectAutoload", "lazy.php", prepared, four, 8},
	} {
		b.Run(tc.name, func(b *testing.B) {
			vm := php.New(tc.option)
			run := func() {
				if got, err := vm.RunFile(ctx, tc.entry); err != nil || got != tc.want {
					b.Fatalf("%s got %v, want %v, error %v", tc.entry, got, tc.want, err)
				}
			}
			run()
			stats, err := vm.LastStats()
			if err != nil || stats.ModulesLoaded != tc.loaded {
				b.Fatalf("%s loaded %d files, want %d, error %v", tc.entry, stats.ModulesLoaded, tc.loaded, err)
			}
			if err := vm.ResetForReuse(); err != nil {
				b.Fatal(err)
			}
			b.ReportAllocs()
			b.ResetTimer()
			b.ReportMetric(float64(stats.ModulesLoaded), "files/op")
			for i := 0; i < b.N; i++ {
				run()
				if err := vm.ResetForReuse(); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

// One slot and one parallel caller per P. Include pool admission, a real
// input, result checks, and session reset in the measured request.
func BenchmarkProjectPool(b *testing.B) {
	files, all, four := project256Sources()
	m, err := php.CompileModules(files)
	if err != nil {
		b.Fatal(err)
	}
	ctx := context.Background()
	p, err := m.Prepare(ctx)
	if err != nil {
		b.Fatal(err)
	}
	for _, c := range []struct {
		name, file string
		expected   php.Value
		count      int
	}{{"Full", "all.php", all, 260}, {"Sparse", "lazy.php", four, 8}} {
		b.Run(c.name, func(b *testing.B) {
			size := runtime.GOMAXPROCS(0)
			work, e := pool.New(pool.Config{Entry: c.file, Project: p, Size: size})
			if e != nil {
				b.Fatal(e)
			}
			check := func(v php.Value) error {
				if v != c.expected {
					return fmt.Errorf("got %v, want %v", v, c.expected)
				}
				return nil
			}
			b.ReportAllocs()
			b.ResetTimer()
			b.RunParallel(func(pb *testing.PB) {
				for pb.Next() {
					r, e := work.Run(ctx, php.Int(1), check)
					if e != nil || r.Stats.ModulesLoaded != c.count {
						b.Errorf("loaded %d: %v", r.Stats.ModulesLoaded, e)
						return
					}
				}
			})
			b.StopTimer()
			if s := work.Stats(); s.Completed != uint64(b.N) || s.Idle != size || s.Failed+s.Rejected+s.Rebuilt != 0 {
				b.Fatal(s)
			}
		})
	}
}
