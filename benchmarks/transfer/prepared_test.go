//go:build transfer && prepared

// An additional host-side experiment after profiling. The original transfer
// benchmarks remain unchanged and do not use the snapshot adapter.
package transfer_test

import (
	"context"
	"fmt"
	"testing"

	php "github.com/AliceSync/go-php"
)

// snapshotBins copies a known, ordered fixture into a data-only array.
// Only call this for already reviewed scalar records, on their owning
// goroutine. Pairs dereferences elements. Do not use this when reference
// identity, subsequent edits or a live view of the original are required.
func snapshotBins(input php.Value) (php.Value, error) {
	if input.Kind() != php.KindArray || input.Len() != 40 {
		return php.Null(), fmt.Errorf("expected 40 bins")
	}
	rows := input.Pairs()
	for i := range rows {
		row := rows[i].Value
		if rows[i].Key.Kind() != php.KindString || row.Kind() != php.KindArray || row.Len() != 3 {
			return php.Null(), fmt.Errorf("wrong bin shape")
		}
		pairs := row.Pairs()
		if pairs[0].Key != php.String("id") || pairs[0].Value.Kind() != php.KindInt ||
			pairs[1].Key != php.String("tier") || pairs[1].Value.Kind() != php.KindInt ||
			pairs[2].Key != php.String("aisle") || pairs[2].Value.Kind() != php.KindString {
			return php.Null(), fmt.Errorf("expected id, tier and aisle")
		}
		copy, err := php.Array(pairs...)
		if err != nil {
			return php.Null(), err
		}
		rows[i].Value = copy
	}
	return php.Array(rows...)
}

func snapshots(t testing.TB, inputs [4]php.Value) (out [4]php.Value) {
	t.Helper()
	for i, v := range inputs {
		x, err := snapshotBins(v)
		if err != nil {
			t.Fatal(err)
		}
		out[i] = x
	}
	return out
}

func TestPrepared(t *testing.T) {
	ctx := context.Background()
	for _, c := range cases {
		if c.pos != 1 {
			continue
		}
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			for _, fast := range []bool{false, true} {
				vm := php.New(php.WithOptimizations(fast))
				original := checkedInputs(t, vm, c)
				copy := snapshots(t, original)
				if _, err := vm.Eval(ctx, "function sameInput($a,$b) {return $a === $b;}"); err != nil {
					t.Fatal(err)
				}
				same := func() {
					for i, x := range original {
						equal, err := vm.Call(ctx, "sameInput", x, copy[i])
						if err != nil || equal != php.Bool(true) {
							t.Fatal("array equality", i, err)
						}
					}
				}
				same()
				other := php.New(php.WithOptimizations(fast))
				if _, err := other.Eval(ctx, source); err != nil {
					t.Fatal(err)
				}
				for i := 0; i < 128; i++ {
					pos := i & 3
					want := php.Int(c.want[pos])
					a, err := vm.Call(ctx, c.name, original[pos])
					if err != nil || a != want {
						t.Fatal(a, err)
					}
					left, err := vm.LastStats()
					if err != nil {
						t.Fatal(err)
					}
					b, err := other.Call(ctx, c.name, copy[pos])
					if err != nil || b != want {
						t.Fatal(b, err)
					}
					right, err := other.LastStats()
					if err != nil {
						t.Fatal(err)
					}
					// Warm both VMs before comparing allocation counters.
					if i >= 4 && left != right {
						t.Fatal("different accounting", left, right)
					}
				}
				same()
				small := php.New(php.WithLimits(php.Limits{MaxArray: 39}))
				if err := small.Set("input", copy[0]); err == nil {
					t.Fatal("ignored width limit")
				}
			}
		})
	}
}

func TestBinShape(t *testing.T) {
	vm := php.New()
	c := cases[1]
	data := checkedInputs(t, vm, c)[0]
	obj, err := vm.Eval(context.Background(), "class Hidden {} return new Hidden;")
	if err != nil {
		t.Fatal(err)
	}
	for _, change := range []string{"width", "outer", "keys", "object", "field", "extra"} {
		rows := data.Pairs()
		record := rows[3].Value.Pairs()
		switch change {
		case "width":
			rows = rows[:10]
		case "outer":
			rows[3].Key = php.Int(42)
		case "keys":
			record[0], record[1] = record[1], record[0]
		case "object":
			record[0].Value = obj
		case "field":
			record[2].Value = php.Int(1)
		case "extra":
			record = append(record, php.Pair{Key: php.String("other"), Value: obj})
		}
		rows[3].Value, err = php.Array(record...)
		if err != nil {
			t.Fatal(err)
		}
		bad, err := php.Array(rows...)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = snapshotBins(bad); err == nil {
			t.Fatal("accepted", change)
		}
	}
}

func BenchmarkPrepared(b *testing.B) {
	b.Run("CopyOnly", func(b *testing.B) {
		vm := php.New()
		original := checkedInputs(b, vm, cases[1])
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			v, err := snapshotBins(original[i&3])
			if err != nil || v.Len() != 40 {
				b.Fatal(err)
			}
		}
	})
	for _, c := range cases {
		if c.pos != 1 {
			continue
		}
		for _, mode := range []string{"Direct", "Reuse", "CopyEach"} {
			b.Run(c.name+"/"+mode, func(b *testing.B) {
				vm := php.New()
				original := checkedInputs(b, vm, c)
				copy := snapshots(b, original)
				c.run(b, vm, original, 100)
				c.run(b, vm, copy, 100)
				b.ReportAllocs()
				b.ResetTimer()
				switch mode {
				case "Direct":
					c.run(b, vm, original, b.N)
				case "Reuse":
					c.run(b, vm, copy, b.N)
				case "CopyEach":
					for i := 0; i < b.N; i++ {
						j := i & 3
						v, err := snapshotBins(original[j])
						if err != nil {
							b.Fatal(err)
						}
						got, err := vm.Call(context.Background(), c.name, v)
						if err != nil || got != php.Int(c.want[j]) {
							b.Fatal(got, err)
						}
					}
				}
			})
		}
	}
}
