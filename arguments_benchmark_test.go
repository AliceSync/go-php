package php_test

import (
	"context"
	"testing"

	php "github.com/AliceSync/go-php"
)

// Nonadjacent temporaries, a reference and a Go->PHP reentry with
// different values on each iteration. Check the result on every call.
func BenchmarkArguments(b *testing.B) {
	const setup = `
        function sum3($p,$q,$r){return $p+$q+$r;}
        function put(&$x,$a,$b){$x=$a+$b;}
        function positional($x){$n=0; for($i=0;$i<128;++$i){$n+=sum3($i+1,$x*2,$i-1);}return $n;}
        function namedArgs($x){$n=0; for($i=0;$i<128;++$i){$n+=sum3(q:$x*2,r:$i-1,p:$i+1);}return $n;}
        function referenceArgs($x){$n=0; for($i=0;$i<128;++$i){put($t,$i*2,$x*2);$n+=$t;}return $n;}
        class Adder {function __construct(private int $amount){} function add(int $x,int $y){return $x+$y+$this->amount;}}
        return new Adder(0);
    `
	c := context.Background()
	for _, name := range []string{"positional", "namedArgs", "referenceArgs", "callback", "method", "handleChannels"} {
		b.Run(name, func(b *testing.B) {
			vm := php.New()
			adder, err := vm.Eval(c, setup)
			if err != nil {
				b.Fatal(err)
			}
			if err = vm.Register("nested", func(call *php.Call, args []php.Value) (php.Value, error) {
				var total int64
				for i := int64(0); i < 128; i++ {
					v, e := call.Call("sum3", php.Int(i+1), args[0], php.Int(i-1))
					if e != nil {
						return php.Null(), e
					}
					total += v.Int()
				}
				return php.Int(total), nil
			}); err != nil {
				b.Fatal(err)
			}
			b.ReportAllocs()
			b.ResetTimer()
			want := php.Int(17024)
			for i := 0; i < b.N; i++ {
				var v php.Value
				switch name {
				case "method":
					v, err = vm.CallMethod(c, adder, "add", php.Int(17000), php.Int(24))
				case "callback":
					v, err = vm.Call(c, "nested", php.Int(6))
				case "handleChannels":
					current, h := php.WithExecution(c)
					started, done := h.Started(), h.Done()
					v, err = vm.Call(current, "sum3", php.Int(17000), php.Int(21), php.Int(3))
					select {
					case <-started:
					default:
						b.Fatal("no start notification")
					}
					select {
					case <-done:
					default:
						b.Fatal("no completion notification")
					}
				default:
					v, err = vm.Call(c, name, php.Int(3))
				}
				if err != nil || v != want {
					b.Fatal(v, err)
				}
			}
		})
	}
}
