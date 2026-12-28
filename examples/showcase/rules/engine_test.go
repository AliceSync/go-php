package rules

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strconv"
	"strings"
	"testing"

	php "github.com/AliceSync/go-php"
)

// Independent of the code that renders results. Exact bytes also check
// order and distinguish JSON numbers from strings and [] from null.
var expected = map[string]string{
	"ranking/ties":    `{"arrival":["07",7,"B","A"],"table":[["07",7],[7,6],["A",6],["B",6]]}`,
	"ranking/weight":  `{"arrival":["B","A","C"],"table":[["C",10],["A",8],["B",7]]}`,
	"ranking/empty":   `{"arrival":[],"table":[]}`,
	"stream/skip":     `{"picked":["A","C","D"],"free":0,"per_batch":[1,2]}`,
	"stream/gap":      `{"picked":["A"],"free":0,"per_batch":[0,1,0,0]}`,
	"stream/full":     `{"picked":[],"free":0,"per_batch":[0]}`,
	"review/retry":    `{"final":"published","trace":["pending","draft","pending","published"],"errors":[]}`,
	"review/invalid":  `{"final":"draft","trace":["pending","published","published","draft"],"errors":["pending/submit","published/reject"]}`,
	"review/unknown":  `{"error":"unknown_state"}`,
	"freight/local":   `{"base":800,"fees":[1300,1500,1700],"total":4500}`,
	"freight/remote":  `{"base":1500,"fees":[2000,2200,2200,2400],"total":8800}`,
	"freight/unknown": `{"error":"unknown_zone"}`,
	"build/shared":    `{"order":["core","api","ui","app"]}`,
	"build/cycle":     `{"error":"cycle/app"}`,
	"build/missing":   `{"error":"missing/core"}`,
	"stock/rollback":  `{"accepted":["P2"],"rejected":[["P1","B"]],"balances":[["A",0],["B",1]]}`,
	"stock/repeat":    `{"accepted":["P1"],"rejected":[["P2","A"]],"balances":[["A",0]]}`,
	"stock/invalid":   `{"accepted":[],"rejected":[["P1","A"],["P2","X"]],"balances":[["A",3]]}`,
}

func suite(t testing.TB, size, waiting int) *Suite {
	t.Helper()
	s, err := New(size, waiting)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// Check order, types and list positions before timing. This file, suite.go,
// cases.go and the embedded PHP also run with versions predating PairAt.
func verifyResult(id string, result php.Value) error {
	d := json.NewDecoder(strings.NewReader(expected[id]))
	d.UseNumber()
	token := func(x any) bool { got, err := d.Token(); return err == nil && got == x }
	var match func(php.Value, bool) bool
	match = func(v php.Value, object bool) bool {
		switch v.Kind() {
		case php.KindInt:
			return token(json.Number(strconv.FormatInt(v.Int(), 10)))
		case php.KindString:
			return token(v.String())
		case php.KindArray:
			open, close := json.Delim('['), json.Delim(']')
			if object {
				open, close = '{', '}'
			}
			if !token(open) {
				return false
			}
			for i, p := range v.Pairs() {
				if object {
					if p.Key.Kind() != php.KindString || !token(p.Key.String()) {
						return false
					}
				} else if p.Key != php.Int(int64(i)) {
					return false
				}
				if !match(p.Value, false) {
					return false
				}
			}
			return token(close)
		}
		return false
	}
	if !match(result, true) {
		return fmt.Errorf("unexpected result for %s", id)
	}
	if _, err := d.Token(); err != io.EOF {
		return fmt.Errorf("incomplete result for %s", id)
	}
	return nil
}

// BenchmarkShowcaseVM includes borrowing, input, execution and reset. The
// timed path deliberately excludes the Go display encoder and HTTP.
func BenchmarkShowcaseVM(b *testing.B) {
	ctx := context.Background()
	for _, ex := range suite(b, 1, 0).Examples {
		b.Run(ex.Name, func(b *testing.B) {
			s := suite(b, 1, 0)
			inputs := make([]php.Value, len(ex.Variants))
			for i, v := range ex.Variants {
				inputs[i] = s.jobs[v.ID]
				_, err := s.workers.Run(ctx, inputs[i], func(x php.Value) error { return verifyResult(v.ID, x) })
				if err != nil {
					b.Fatal(err)
				}
			}
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				if _, err := s.workers.Run(ctx, inputs[i%len(inputs)], nil); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

// BenchmarkShowcaseCall isolates hot function calls. Dispatch and link
// once per worker, use the three presets in turn, and validate complete
// ordered results outside the timer. Check result kind and length inside.
func BenchmarkShowcaseCall(b *testing.B) {
	ctx := context.Background()
	s := suite(b, 1, 0)
	for _, ex := range s.Examples {
		b.Run(ex.Name, func(b *testing.B) {
			files := map[string]string{s.Entry.Name: s.Entry.Code}
			for _, file := range ex.Files {
				files[file.Name] = file.Code
			}
			m, err := php.CompileModules(files)
			if err != nil {
				b.Fatal(err)
			}
			vm := php.New(php.WithModules(m))
			if err := bind(vm); err != nil {
				b.Fatal(err)
			}
			id := ex.Variants[0].ID
			if err := vm.Set("input", s.jobs[id]); err != nil {
				b.Fatal(err)
			}
			v, err := vm.RunFile(ctx, s.Entry.Name)
			if err != nil {
				b.Fatal(err)
			}
			if err := verifyResult(id, v); err != nil {
				b.Fatal(err)
			}
			var data [3]php.Value
			var sizes [3]int
			if len(ex.Variants) != len(data) {
				b.Fatal(ex.Name)
			}
			for i, variant := range ex.Variants {
				input, ok := s.jobs[variant.ID].Lookup(php.Int(1))
				if !ok {
					b.Fatal(variant.ID)
				}
				data[i] = input
				x, err := vm.Call(ctx, ex.Name, input)
				if err != nil {
					b.Fatal(err)
				}
				if err := verifyResult(variant.ID, x); err != nil {
					b.Fatal(err)
				}
				sizes[i] = x.Len()
			}
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				j := i % len(data)
				x, err := vm.Call(ctx, ex.Name, data[j])
				if err != nil || x.Kind() != php.KindArray || x.Len() != sizes[j] {
					b.Fatal(ex.Variants[j].ID, err)
				}
			}
			b.StopTimer()
			for i, variant := range ex.Variants {
				x, err := vm.Call(ctx, ex.Name, data[i])
				if err != nil {
					b.Fatal(err)
				}
				if err := verifyResult(variant.ID, x); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
