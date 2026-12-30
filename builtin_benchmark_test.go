package php

import (
	"context"
	_ "embed"
	"fmt"
	"strings"
	"testing"
)

// The CLI driver in testdata/measure.php includes the same functions and
// builds the same inputs. Each invocation processes 128 items.
//
//go:embed testdata/builtins.php
var builtinBenchSource string

type builtinWorkload struct {
	name string
	data int64
	want int64
}

var builtinWorkloads = []builtinWorkload{
	{"map", 0, 24512}, {"reduce", 0, 8128}, {"filters", 0, 4096}, {"sum", 0, 8128},
	{"range", 0, 3040}, {"fields", 1, 544}, {"labels", 0, 1954}, {"text", 2, 768}, {"columns", 3, 76921},
	{"export", 2, 0}, {"invoice", 3, 0},
}

// Construct expected text separately from the functions being benchmarked.
func (tc builtinWorkload) result() Value {
	switch tc.name {
	case "export":
		paths := [...]string{"aa.bb.cc", "north.1", "a...b", "text"}
		lines := make([]string, 128)
		for i := range lines {
			lines[i] = fmt.Sprintf("%03d:%s", i+1, paths[i%4])
		}
		return String(strings.Join(lines, "\n"))
	case "invoice":
		var entries []string
		for i := 1; i < 128; i += 2 {
			entries = append(entries, fmt.Sprintf(`{"id":%d,"price":"%d.%02d","qty":%d}`, i%80, i*11/100, i*11%100, i+1))
		}
		return String("[" + strings.Join(entries, ",") + "]")
	}
	return Int(tc.want)
}

func (tc builtinWorkload) prepare(tb testing.TB, fast bool) func() {
	tb.Helper()
	ctx := context.Background()
	vm := New(WithOptimizations(fast))
	if _, err := vm.Eval(ctx, builtinBenchSource); err != nil {
		tb.Fatal(err)
	}
	all, err := vm.Call(ctx, "batch_inputs")
	if err != nil {
		tb.Fatal(err)
	}
	input, ok := all.Lookup(Int(tc.data))
	if !ok || input.Len() != 128 {
		tb.Fatalf("invalid input for %s", tc.name)
	}
	name := "batch_" + tc.name
	want := tc.result()
	return func() {
		got, err := vm.Call(ctx, name, input)
		if err != nil || got != want {
			tb.Fatalf("%s got %v, want %v, err %v", name, got, want, err)
		}
	}
}

func TestBuiltinWorkloads(t *testing.T) {
	for _, tc := range builtinWorkloads {
		for _, fast := range []bool{true, false} {
			check := tc.prepare(t, fast)
			check()
			check()
		}
	}
}

func BenchmarkBuiltins(b *testing.B) {
	for _, fast := range []bool{true, false} {
		path := "planned"
		if !fast {
			path = "generic"
		}
		for _, tc := range builtinWorkloads {
			b.Run(path+"/batch_"+tc.name, func(b *testing.B) {
				check := tc.prepare(b, fast)
				check()
				b.ReportAllocs()
				b.ResetTimer()
				for i := 0; i < b.N; i++ {
					check()
				}
			})
		}
	}
}
