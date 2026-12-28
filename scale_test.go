package php_test

import (
	"context"
	"testing"

	php "github.com/AliceSync/go-php"
)

// These workloads use the public API available in both releases. A worker
// owns its VM, while every worker shares the same immutable compiled program.
func BenchmarkScale(b *testing.B) {
	const loop = `$sum=0;for($i=0;$i<1000;$i++)$sum+=$i;return $sum;`
	const rule = `$a=[];foreach ($xs as $x) { $a[]=score($x); }
 sort($a);return $a[0]+$a[63];`
	const session = `class Record {function __construct(public int $n){}
  function value():int{return $this->n*7;}}
 $a=new Record(6);return $a->value();`
	items := make([]php.Value, 64)
	for i := range items {
		items[i] = php.Int(int64((i*47 + 7) % 64))
	}
	input := php.List(items...)
	for _, tc := range []struct {
		name, src string
		want      int64
		fresh     bool
	}{
		{"Loop", loop, 499500, false}, {"Rules", rule, 1325, false}, {"Bound", rule, 1325, false}, {"FreshSession", session, 42, true},
	} {
		b.Run(tc.name, func(b *testing.B) {
			p, err := php.Compile(tc.src)
			if err != nil {
				b.Fatal(err)
			}
			prepare := func() *php.VM {
				vm := php.New()
				if tc.name == "Rules" || tc.name == "Bound" {
					if err := vm.Set("xs", input); err != nil {
						b.Error(err)
					}
					if tc.name == "Bound" {
						if err := vm.Bind("score", func(x int64) int64 { return x*21 + 1 }); err != nil {
							b.Error(err)
						}
					} else if err := vm.Register("score", func(_ *php.Call, a []php.Value) (php.Value, error) { return php.Int(a[0].Int()*21 + 1), nil }); err != nil {
						b.Error(err)
					}
				}
				return vm
			}
			ctx := context.Background()
			expected := php.Int(tc.want)
			test, err := prepare().Run(ctx, p)
			if err != nil || test != expected {
				b.Fatalf("precheck %v: %v", test, err)
			}
			b.ReportAllocs()
			b.ResetTimer()
			b.RunParallel(func(pb *testing.PB) {
				vm := prepare()
				for pb.Next() {
					if tc.fresh {
						vm = prepare()
					}
					result, err := vm.Run(ctx, p)
					if err != nil || result != expected {
						b.Errorf("result %v, error %v", result, err)
						return
					}
				}
			})
		})
	}
}
