package php_test

import (
	"testing"

	php "github.com/AliceSync/go-php"
)

const loopSource = `$sum=0;for($i=1;$i<=10000;$i++){$sum+=$i;}return $sum;`

func BenchmarkCompile(b *testing.B) {
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		if _, e := php.Compile(loopSource); e != nil {
			b.Fatal(e)
		}
	}
}
func BenchmarkRun(b *testing.B) {
	for _, tc := range []struct {
		name, source string
		want         int64
	}{
		{"Sum10K", loopSource, 50005000},
		{"Append1K", `$a=[];for($i=0;$i<1000;$i++)$a[]=$i;return count($a);`, 1000},
		{"Update1K", `$a=$input;for($i=0;$i<1000;$i++){$a[$i]=$a[$i]+1;}return $a[0];`, 1001},
		{"Foreach1K", `$s=0;foreach($input as $k=>$v){$s+=$v;}return $s;`, 500500},
		{"Sort1K", `$a=$input;sort($a);return $a[0];`, 1},
		{"CustomSort1K", `$a=$input;usort($a,fn($x,$y)=>$x<=>$y);return $a[0];`, 1},
		{"SortShuffled1K", "$a=$random;sort($a);return $a[0];", 1},
		{"CustomShuffled1K", "$a=$random;usort($a,fn($x,$y)=>$x<=>$y);return $a[0];", 1},
		{"GoNative", `return native_sum(3,4);`, 7},
		{"GoBind", `return go_sum(3,4);`, 7},
	} {
		b.Run(tc.name, func(b *testing.B) {
			vm := php.New()
			data := make([]int, 1000)
			for i := range data {
				data[i] = 1000 - i
			}
			if e := vm.Set("input", data); e != nil {
				b.Fatal(e)
			}
			// A fixed permutation of 1..1000 for comparable cross-run inputs.
			for i := range data {
				data[i] = (i*619+17)%1000 + 1
			}
			if e := vm.Set("random", data); e != nil {
				b.Fatal(e)
			}
			if e := vm.Register("native_sum", func(c *php.Call, a []php.Value) (php.Value, error) { return php.Int(a[0].Int() + a[1].Int()), nil }); e != nil {
				b.Fatal(e)
			}
			if e := vm.Bind("go_sum", func(x, y int) int { return x + y }); e != nil {
				b.Fatal(e)
			}
			p, e := php.Compile(tc.source)
			if e != nil {
				b.Fatal(e)
			}
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				v, e := vm.Run(ctx, p)
				if e != nil || v != php.Int(tc.want) {
					b.Fatalf("got %v (%v)", v, e)
				}
			}
		})
	}
}
func BenchmarkCall(b *testing.B) {
	vm := php.New()
	_, e := vm.Eval(ctx, `function price(int $x):int{return $x*3+2;}`)
	if e != nil {
		b.Fatal(e)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		v, e := vm.Call(ctx, "price", php.Int(3))
		if e != nil || v != php.Int(11) {
			b.Fatal(v, e)
		}
	}
}
