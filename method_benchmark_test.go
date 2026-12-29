package php_test

import (
	"testing"

	php "github.com/AliceSync/go-php"
)

func BenchmarkMethodCalls(b *testing.B) {
	const src = `declare(strict_types=1);
	class Fee {
	    public function __construct(private int $rate) {}
	    public function units(int $n): int { return $n*$this->rate+3; }
	    public function row(array $r): int { return $r[0]*$this->rate + $r[1]; }
	    public function pair(int $n,int $m): int { return $n*$m+3; }
	    public function batch(int $n): int {
	        $fee=0;
	        for ($i=1;$i<=$n;++$i) {
	            $fee+=$this->units($i);
	            $fee+=$this->pair($i,7);
	        }
	        return $fee;
	    }
	}
	return new Fee(7);`
	for _, tc := range []struct {
		name string
		args []php.Value
		want int64
	}{
		{"units", []php.Value{php.Int(9)}, 66},
		{"row", []php.Value{php.List(php.Int(9), php.Int(3))}, 66},
		{"pair", []php.Value{php.Int(9), php.Int(7)}, 66},
		{"batch", []php.Value{php.Int(20)}, 3060},
	} {
		b.Run(tc.name, func(b *testing.B) {
			vm := php.New()
			obj, e := vm.Eval(nil, src)
			if e != nil {
				b.Fatal(e)
			}
			if x, e := vm.CallMethod(nil, obj, tc.name, tc.args...); e != nil || x != php.Int(tc.want) {
				b.Fatal(x, e)
			}
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				if x, e := vm.CallMethod(nil, obj, tc.name, tc.args...); e != nil || x != php.Int(tc.want) {
					b.Fatal(x, e)
				}
			}
		})
	}
}
