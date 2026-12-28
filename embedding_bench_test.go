package php_test

import (
	"context"
	"testing"

	php "github.com/AliceSync/go-php"
)

// Include Go input conversion in Rows and Integers. Reuse passes exactly
// the same tree, prebuilt outside the timed loop. Each result is checked.
func BenchmarkEmbedding(b *testing.B) {
	ctx := context.Background()
	for _, name := range []string{"Integers", "Rows", "Reuse", "PairCall"} {
		b.Run(name, func(b *testing.B) {
			vm := php.New()
			_, err := vm.Eval(ctx, `
				function total($list){$s=0;foreach($list as $n)$s+=$n;return $s;}
				function rows($list){$s=0;foreach($list as $row)$s+=$row["x"]*$row["y"];return $s;}
				function pair(int $x,int $y):int{return $x*$y+1;}`)
			if err != nil {
				b.Fatal(err)
			}
			ns := make([]int, 128)
			data := make([]map[string]any, 32)
			var total, rows int64
			for i := range ns {
				ns[i] = i + 381
				total += int64(ns[i])
			}
			for i := range data {
				data[i] = map[string]any{"name": "sku", "x": i + 12, "y": i%4 + 1}
				rows += int64((i + 12) * (i%4 + 1))
			}
			ready, err := php.FromGo(data)
			if err != nil {
				b.Fatal(err)
			}
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				var v, input php.Value
				want := rows
				switch name {
				case "PairCall":
					want = 43
					v, err = vm.Call(ctx, "pair", php.Int(6), php.Int(7))
				case "Integers":
					want = total
					input, err = php.FromGo(ns)
					if err == nil {
						v, err = vm.Call(ctx, "total", input)
					}
				case "Rows":
					input, err = php.FromGo(data)
					if err == nil {
						v, err = vm.Call(ctx, "rows", input)
					}
				case "Reuse":
					v, err = vm.Call(ctx, "rows", ready)
				}
				if err != nil || v != php.Int(want) {
					b.Fatalf("got %v, want %v (%v)", v, want, err)
				}
			}
		})
	}
}
