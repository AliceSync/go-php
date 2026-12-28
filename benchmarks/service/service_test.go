//go:build embedbench

// An optional end-to-end benchmark. No system commands or key files.
// See docs/SERVICE.md for the timing boundary and the session assumptions.
package service_test

import (
	"context"
	_ "embed"
	"fmt"
	"sort"
	"testing"
	"time"

	php "github.com/AliceSync/go-php"
)

//go:embed entry.php
var entry string

//go:embed rules.php
var rules string

var source = map[string]string{"entry.php": entry, "rules.php": rules}
var aad = []byte("orders/benchmark/1")
var modes = []string{"Compile", "Plain", "Sealed", "SharedNew", "SharedReset", "Session", "SessionOff"}

type request struct {
	orders php.Value
	want   [4]int64
}
type release struct {
	shared           *php.Modules
	key, raw, sealed []byte
	requests         [4]request
}

func prepare(t testing.TB) *release {
	t.Helper()
	fail := func(err error) {
		if err != nil {
			t.Fatal(err)
		}
	}
	r := new(release)
	m, err := php.CompileModules(source)
	fail(err)
	r.key, err = php.GenerateKey()
	fail(err)
	t.Cleanup(func() { clear(r.key); clear(r.raw); clear(r.sealed) })
	r.raw, err = m.MarshalBinary()
	fail(err)
	r.sealed, err = m.Seal(r.key, aad)
	fail(err)
	r.shared, err = php.OpenModules(r.key, r.sealed, aad)
	fail(err)

	// Equal amounts repeat in each input. Compare with an independent
	// stable sort in Go and let different IDs expose stale request data.
	for seed := range r.requests {
		var rows []map[string]int64
		type score struct{ id, total int64 }
		var ranked []score
		for i := 0; i < 16; i++ {
			n := (i + 3*seed) % 8
			id := int64(100*seed + 50 - i)
			unit, qty := int64(12+3*n), int64(1+n%4)
			rows = append(rows, map[string]int64{"id": id, "unit": unit, "qty": qty})
			ranked = append(ranked, score{id, unit * qty})
		}
		sort.SliceStable(ranked, func(i, j int) bool {
			x, y := ranked[i].total, ranked[j].total
			if (x >= 45) != (y >= 45) {
				return x >= 45
			}
			return x < y
		})
		q := &r.requests[seed]
		q.orders, err = php.FromGo(rows)
		fail(err)
		for i := range q.want {
			q.want[i] = ranked[i].id
		}
	}
	return r
}

// Each worker owns its VM. Only immutable modules, source, images and
// prebuilt scalar-only input arrays are shared by independent workers.
type worker struct {
	mode string
	r    *release
	vm   *php.VM
}

func (w *worker) next(q *request) error {
	ctx := context.Background()
	m := w.r.shared
	var err error
	switch w.mode {
	case "Compile":
		m, err = php.CompileModules(source)
	case "Plain":
		m, err = php.LoadModulesContext(ctx, w.r.raw)
	case "Sealed":
		m, err = php.OpenModulesContext(ctx, w.r.key, w.r.sealed, aad)
	case "SharedNew":
	case "SharedReset":
		if w.vm != nil {
			err = w.vm.Reset()
		}
	case "Session", "SessionOff":
	default:
		return fmt.Errorf("unknown mode %q", w.mode)
	}
	if err != nil {
		return err
	}
	if w.vm == nil || (w.mode != "SharedReset" && w.mode != "Session" && w.mode != "SessionOff") {
		w.vm = php.New(php.WithModules(m), php.WithOptimizations(w.mode != "SessionOff"), php.WithLimits(php.Limits{
			Timeout: time.Second, MaxSteps: 20000, MaxMemory: 1 << 20, MaxDepth: 32, MaxArray: 256, MaxOutput: 256,
		}))
		err = w.vm.Bind("go_amount", func(unit, qty int64) int64 { return unit * qty })
		if err != nil {
			return err
		}
	}
	if err = w.vm.Set("orders", q.orders); err != nil {
		return err
	}
	result, err := w.vm.RunFile(ctx, "entry.php")
	if err != nil {
		return err
	}
	if result.Kind() != php.KindArray || result.Len() != len(q.want) {
		return fmt.Errorf("unexpected result shape")
	}
	for i, id := range q.want {
		got, ok := result.Lookup(php.Int(int64(i)))
		if !ok || got != php.Int(id) {
			return fmt.Errorf("rank %d returned %v, expected %d", i, got, id)
		}
	}
	return nil
}

func TestRequests(t *testing.T) {
	r := prepare(t)
	for _, mode := range modes {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			w := worker{mode: mode, r: r}
			for i := 0; i < 64; i++ {
				if err := w.next(&r.requests[i%len(r.requests)]); err != nil {
					t.Fatal(err)
				}
				stats, err := w.vm.LastStats()
				want := 2
				if i > 0 && (mode == "Session" || mode == "SessionOff") {
					want = 1
				}
				if err != nil || stats.ModulesLoaded != want || stats.OutputBytes != 0 || stats.Steps <= 0 {
					t.Fatalf("request %d, stats %+v, want %d loads, error %v", i, stats, want, err)
				}
			}
		})
	}
}

func BenchmarkRequest(b *testing.B) {
	r := prepare(b)
	for _, mode := range modes {
		b.Run(mode, func(b *testing.B) {
			b.ReportAllocs()
			b.ResetTimer()
			b.RunParallel(func(pb *testing.PB) {
				w := worker{mode: mode, r: r}
				for i := 0; pb.Next(); i++ {
					if err := w.next(&r.requests[i%len(r.requests)]); err != nil {
						b.Error(err)
						return
					}
				}
			})
		})
	}
}
