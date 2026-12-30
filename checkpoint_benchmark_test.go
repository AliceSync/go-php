package php_test

import (
	"context"
	"testing"
	"time"

	php "github.com/AliceSync/go-php"
)

// Reuse the same program, VM and context. This measures the checkpoints
// in the hot loop, independently of compilation or request construction.
func BenchmarkLoopCheckpoints(b *testing.B) {
	const setup = `function series($n){for($i=0;$i<$n;$i++)yield $i;}
        $a=[]; $rows=[];
        for($i=0;$i<1000;$i++){
            $a[]=$i;
            if($i<64)$rows[]=["n"=>$i,"v"=>3];
        }`
	for _, tc := range []struct {
		name, source string
		want         int64
	}{
		{"sum", `$s=0;for($i=1;$i<=10000;$i++)$s+=$i*2;return $s;`, 100010000},
		{"stream", `$s=0;foreach(series(1000) as $n)$s+=$n;return $s;`, 499500},
		{"append", `$s=[];for($i=0;$i<1000;$i++)$s[]=$i%4;return count($s);`, 1000},
		{"each", `$s=0;foreach($a as $x)$s+=$x;return $s;`, 499500},
		{"rows", `$s=0;foreach($rows as $x)$s+=$x['n']*$x['v'];return $s;`, 6048},
	} {
		for _, mode := range []string{"plain", "cancel", "deadline"} {
			b.Run(tc.name+"/"+mode, func(b *testing.B) {
				vm := php.New()
				c := context.Background()
				var stop context.CancelFunc
				switch mode {
				case "cancel":
					c, stop = context.WithCancel(c)
				case "deadline":
					c, stop = context.WithTimeout(c, 10*time.Minute)
				}
				if stop != nil {
					defer stop()
				}
				if _, err := vm.Eval(c, setup); err != nil {
					b.Fatal(err)
				}
				p, err := php.Compile(tc.source)
				if err != nil {
					b.Fatal(err)
				}
				want := php.Int(tc.want)
				if v, e := vm.Run(c, p); e != nil || v != want {
					b.Fatal(v, e)
				}
				b.ReportAllocs()
				b.ResetTimer()
				for i := 0; i < b.N; i++ {
					if v, e := vm.Run(c, p); e != nil || v != want {
						b.Fatal(v, e)
					}
				}
			})
		}
	}
}

// Check short sequences, long periods and cancellation-aware execution
// with the same function and inputs in both releases.
func BenchmarkEnumSeries(b *testing.B) {
	const script = `enum Rate:int {case A=37; case B=-4;}
    function rates($n,$mod) {
        for ($i=0; $i<$n; ++$i) yield ($i+7)%$mod!==0 ? Rate::A : Rate::B;
    }
    function price($n,$mod) {
        $s=-51;
        foreach (rates($n,$mod) as $key=>$v) $s+=$v->value;
        return $s+$key+$v->value;
    }`
	p, err := php.Compile(script)
	if err != nil {
		b.Fatal(err)
	}
	for _, tc := range []struct {
		name    string
		n, mod  int64
		watched bool
	}{
		{"n5", 5, 2, false}, {"n8", 8, 2, false}, {"n12", 12, 2, false}, {"n16", 16, 2, false},
		{"n256", 256, 12, false}, {"n5000", 5000, 3, false},
		{"cancel256", 256, 12, true}, {"cancel5000", 5000, 3, true},
	} {
		b.Run(tc.name, func(b *testing.B) {
			vm := php.New()
			ctx := context.Background()
			if tc.watched {
				c, cancel := context.WithCancel(ctx)
				defer cancel()
				ctx = c
			}
			if _, err := vm.Run(ctx, p); err != nil {
				b.Fatal(err)
			}
			sum, last := int64(-51), int64(0)
			for i := range tc.n {
				last = 37
				if (i+7)%tc.mod == 0 {
					last = -4
				}
				sum += last
			}
			want := php.Int(sum + tc.n - 1 + last)
			args := []php.Value{php.Int(tc.n), php.Int(tc.mod)}
			if v, e := vm.Call(ctx, "price", args...); e != nil || v != want {
				b.Fatal(v, e, want)
			}
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				if v, e := vm.Call(ctx, "price", args...); e != nil || v != want {
					b.Fatal(v, e, want)
				}
			}
		})
	}
}
