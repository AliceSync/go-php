package rules

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"unicode/utf8"

	php "github.com/AliceSync/go-php"
)

func compile(t testing.TB, s *Suite) (*php.Program, *php.Modules) {
	t.Helper()
	p, err := php.CompileFile(s.Entry.Name, s.Entry.Code)
	if err != nil {
		t.Fatal(err)
	}
	sources := make(map[string]string)
	for _, ex := range s.Examples {
		for _, f := range ex.Files {
			sources[f.Name] = f.Code
		}
	}
	m, err := php.CompileModules(sources)
	if err != nil {
		t.Fatal(err)
	}
	return p, m
}

func TestExamples(t *testing.T) {
	ctx := context.Background()
	s := suite(t, 1, 0)
	if len(s.jobs) != len(expected) {
		t.Fatal(len(s.jobs))
	}
	program, modules := compile(t, s)
	for _, mode := range []string{"source", "opcode", "sealed"} {
		p, m := program, modules
		switch mode {
		case "sealed":
			var key [32]byte
			if _, err := rand.Read(key[:]); err != nil {
				t.Fatal(err)
			}
			aad := []byte("showcase/test")
			b, err := p.Seal(key[:], aad)
			if err != nil {
				t.Fatal(err)
			}
			p, err = php.OpenProgram(key[:], b, aad)
			if err != nil {
				t.Fatal(err)
			}
			b, err = m.Seal(key[:], aad)
			if err != nil {
				t.Fatal(err)
			}
			m, err = php.OpenModules(key[:], b, aad)
			if err != nil {
				t.Fatal(err)
			}
		case "opcode":
			b, err := p.MarshalBinary()
			if err != nil {
				t.Fatal(err)
			}
			if p, err = php.LoadProgram(b); err != nil {
				t.Fatal(err)
			}
			b, err = m.MarshalBinary()
			if err != nil {
				t.Fatal(err)
			}
			if m, err = php.LoadModules(b); err != nil {
				t.Fatal(err)
			}
		}
		for _, fast := range []bool{false, true} {
			vm := php.New(php.WithModules(m), php.WithOptimizations(fast))
			if err := bind(vm); err != nil {
				t.Fatal(err)
			}
			for id, want := range expected {
				if err := vm.Set("input", s.jobs[id]); err != nil {
					t.Fatal(err)
				}
				val, err := vm.Run(ctx, p)
				if err != nil {
					t.Fatal(id, mode, fast, err)
				}
				stats, err := vm.LastStats()
				if err != nil || stats.Steps == 0 || stats.OutputBytes != 0 {
					t.Fatal(id, stats, err)
				}
				data, err := encode(val)
				if err != nil || string(data) != want {
					t.Fatalf("%s mode=%s fast=%t: %s %v", id, mode, fast, data, err)
				}
				got, report, err := s.Run(ctx, id)
				if err != nil || string(got) != want || report.Stats != stats {
					t.Fatalf("%s mode=%s fast=%t: %s %v cold=%+v pooled=%+v", id, mode, fast, got, err, stats, report)
				}
				if err := vm.Reset(); err != nil {
					t.Fatal(err)
				}
			}
		}
	}
}

func TestMixedRequests(t *testing.T) {
	ctx := context.Background()
	s := suite(t, 3, 16)
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if b, _, err := s.Run(cancelled, "stock/rollback"); b != nil || !errors.Is(err, context.Canceled) {
		t.Fatal(b, err)
	}
	if b, _, err := s.Run(ctx, "../ranking.php"); b != nil || !errors.Is(err, ErrUnknown) {
		t.Fatal(b, err)
	}
	var wg sync.WaitGroup
	for i := 0; i < 12; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for round := 0; round < 8; round++ {
				for name, want := range expected {
					got, _, err := s.Run(ctx, name)
					if err != nil || string(got) != want {
						t.Errorf("%s: %s %v", name, got, err)
						return
					}
					got[0] = '!' // A caller cannot modify future results.
				}
			}
		}()
	}
	runtime.GC()
	wg.Wait()
	stats := s.workers.Stats()
	if stats.Completed != uint64(12*8*len(expected)) || stats.Idle != 3 ||
		stats.Rebuilt != 0 || stats.Canceled != 1 || stats.Failed != 0 || stats.Rejected != 0 {
		t.Fatal(stats)
	}
}

func TestOutputContract(t *testing.T) {
	record := func(v php.Value) php.Value {
		a, err := php.Array(php.Pair{Key: php.String("field"), Value: v})
		if err != nil {
			t.Fatal(err)
		}
		return a
	}
	for _, val := range []php.Value{
		php.Null(), php.List(), php.List(php.Int(1)), record(php.Float(1)),
		record(php.String("\xff")), record(php.String(strings.Repeat("x", 129))),
		record(record(php.Int(1))), record(php.List(php.List(php.List()))),
		record(php.List(make([]php.Value, 256)...)),
	} {
		if _, err := encode(val); err != errResult {
			t.Fatal("accepted invalid result", err)
		}
	}
	s := "<x>&\"\\\n"
	got, err := encode(record(php.String(s)))
	want, _ := json.Marshal(map[string]string{"field": s})
	if err != nil || string(got) != string(want) {
		t.Fatal(string(got), err)
	}
}

// BenchmarkShowcase rotates every preset, including unsuccessful business
// outcomes. It includes admission, execution, decoding, reset and a check.
func BenchmarkShowcase(b *testing.B) {
	ctx := context.Background()
	for _, ex := range suite(b, 1, 0).Examples {
		b.Run(ex.Name, func(b *testing.B) {
			s := suite(b, 1, 0)
			check := func(i int) {
				id := ex.Variants[i%len(ex.Variants)].ID
				got, _, err := s.Run(ctx, id)
				if err != nil || string(got) != expected[id] {
					b.Fatalf("%s: %s %v", id, got, err)
				}
			}
			for i := range ex.Variants {
				check(i)
			}
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				check(i)
			}
		})
	}
}

func FuzzResultString(f *testing.F) {
	for _, s := range []string{"", "abc", "名😀", "<>&", "\u2028\u2029", "x\"\n\x00\\", "\xff", strings.Repeat("a", 128), strings.Repeat("a", 129)} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		v, err := php.Array(php.Pair{Key: php.String("field"), Value: php.String(s)})
		if err != nil {
			t.Fatal(err)
		}
		got, err := encode(v)
		if len(s) > 128 || !utf8.ValidString(s) {
			if err != errResult {
				t.Fatal("invalid string accepted")
			}
			return
		}
		want, _ := json.Marshal(map[string]string{"field": s})
		if err != nil || string(got) != string(want) {
			t.Fatalf("got %q want %q error %v", got, want, err)
		}
	})
}

// One bounded shared pool, one VM per logical processor. Rotate through
// every preset, checking the complete ordered JSON inside the timed loop.
func BenchmarkShowcaseParallel(b *testing.B) {
	s := suite(b, runtime.GOMAXPROCS(0), 0)
	var ids []string
	for _, ex := range s.Examples {
		for _, v := range ex.Variants {
			ids = append(ids, v.ID)
		}
	}
	ctx := context.Background()
	var start atomic.Uint64
	b.ReportAllocs()
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		offset := int(start.Add(1) - 1)
		for pb.Next() {
			id := ids[offset%len(ids)]
			offset++
			got, _, err := s.Run(ctx, id)
			if err != nil || string(got) != expected[id] {
				b.Errorf("%s: %s %v", id, got, err)
				return
			}
		}
	})
}
