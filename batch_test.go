package php_test

import (
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"testing"

	php "github.com/AliceSync/go-php"
)

func TestMapInts(t *testing.T) {
	input := make([]int64, 512)
	for i := range input {
		input[i] = int64(i - 301)
	}
	var reference php.Stats
	for _, fast := range []bool{false, true} {
		vm := php.New(php.WithOptimizations(fast))
		_, e := vm.Eval(ctx, `function calc(int $n):int{return $n*9-4;}
   function running(int $n):int{static $acc=0;return $acc+=$n;}
   function mixed($n){if($n>4)return "x";return $n;}`)
		must(t, e)
		got, e := vm.MapInts(ctx, "CALC", input)
		must(t, e)
		s, e := vm.LastStats()
		must(t, e)
		if fast && s != reference {
			t.Fatal("accounting changed", s, reference)
		}
		reference = s
		for j, x := range input {
			if got[j] != x*9-4 || input[j] != int64(j-301) {
				t.Fatal(j)
			}
		}
		got, e = vm.MapInts(ctx, "running", []int64{1, 3, -5, 6})
		must(t, e)
		if !slices.Equal(got, []int64{1, 4, -1, 5}) {
			t.Fatal(got)
		}
		must(t, vm.Bind("twice", func(n int64) int64 { return n * 2 }))
		got, e = vm.MapInts(ctx, "twice", []int64{-6, 4, 1})
		must(t, e)
		if !slices.Equal(got, []int64{-12, 8, 2}) {
			t.Fatal(got)
		}
		if got, e = vm.MapInts(ctx, "mixed", []int64{1, 2, 8}); e == nil || got != nil {
			t.Fatal(got, e)
		}
		if got, e = vm.MapInts(ctx, "unknown", nil); e == nil || got != nil {
			t.Fatal(got, e)
		}
		if got, e = vm.MapInts(ctx, "calc", []int64{1, 33, math.MaxInt64}); e == nil || got != nil {
			t.Fatal(got, e)
		}
		c, cancel := context.WithCancel(ctx)
		cancel()
		if _, e := vm.MapInts(c, "calc", input); !errors.Is(e, context.Canceled) {
			t.Fatal(e)
		}
	}
	for _, limits := range []php.Limits{{MaxSteps: 100}, {MaxMemory: 900}, {MaxArray: 20}} {
		vm := php.New(php.WithLimits(limits))
		_, e := vm.Eval(ctx, `function calc(int $n):int{return $n*3+2;}`)
		must(t, e)
		got, e := vm.MapInts(ctx, "calc", input)
		if got != nil || !errors.Is(e, php.ErrLimit) {
			t.Fatal(limits, got, e)
		}
	}
}

func BenchmarkBatch(b *testing.B) {
	const count = 1024
	src := `function price(int $v):int{return $v*3+2;}`
	in := make([]int64, count)
	for i := range in {
		in[i] = int64(i) - 390
	}
	for _, mode := range []string{"Call", "MapIntsOff", "MapInts"} {
		b.Run(mode, func(b *testing.B) {
			vm := php.New(php.WithOptimizations(mode != "MapIntsOff"))
			if _, e := vm.Eval(ctx, src); e != nil {
				b.Fatal(e)
			}
			if _, e := vm.MapInts(ctx, "price", in); e != nil {
				b.Fatal(e)
			}
			b.ReportAllocs()
			b.ResetTimer()
			for n := 0; n < b.N; n++ {
				var out []int64
				var e error
				if mode == "Call" {
					out = make([]int64, len(in))
					for i, x := range in {
						v, err := vm.Call(ctx, "price", php.Int(x))
						if err != nil || v.Kind() != php.KindInt {
							b.Fatal(i, v, err)
						}
						out[i] = v.Int()
					}
				} else {
					out, e = vm.MapInts(ctx, "price", in)
					if e != nil {
						b.Fatal(e)
					}
				}
				for i, x := range in {
					if out[i] != x*3+2 {
						b.Fatal(i)
					}
				}
			}
			b.ReportMetric(float64(b.Elapsed().Nanoseconds())/float64(b.N*count), "ns/value")
		})
	}
}

func TestScalarCallGuards(t *testing.T) {
	const src = `function leaf(int $v):int{return $v*3+2;}`
	for _, limits := range []php.Limits{{}, {MaxSteps: 7}, {MaxSteps: 8}, {MaxMemory: 300}, {MaxDepth: 1}} {
		slow := php.New(php.WithLimits(limits), php.WithOptimizations(false))
		fast := php.New(php.WithLimits(limits))
		for _, vm := range []*php.VM{slow, fast} {
			_, e := vm.Eval(ctx, src)
			must(t, e)
		}
		cancelCtx, cancel := context.WithCancel(ctx)
		cancel()
		cases := []struct {
			ctx context.Context
			v   php.Value
		}{
			{nil, php.Int(1)}, {ctx, php.Int(2)}, {context.TODO(), php.Int(-2)}, {cancelCtx, php.Int(7)},
			{ctx, php.Int(math.MaxInt64)}, {ctx, php.String("41")}, {ctx, php.Float(.5)}, {ctx, php.Int(3)},
		}
		for _, c := range cases {
			v1, e1 := slow.Call(c.ctx, "leaf", c.v)
			v2, e2 := fast.Call(c.ctx, "leaf", c.v)
			s1, _ := slow.LastStats()
			s2, _ := fast.LastStats()
			if v1 != v2 || fmt.Sprint(e1) != fmt.Sprint(e2) || s1 != s2 {
				t.Fatalf("limits %+v input %v baseline %v %v %+v optimized %v %v %+v", limits, c.v, v1, e1, s1, v2, e2, s2)
			}
		}
	}
}
