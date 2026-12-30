package pool_test

import (
	"context"
	"runtime"
	"testing"

	php "github.com/AliceSync/go-php"
	"github.com/AliceSync/go-php/pool"
)

// One operation performs 16 updates, including admission and reset.
// The runner sets one slot per worker. No input or result is shared.
func BenchmarkPoolSession(b *testing.B) {
	const header = `function increment(int $x):int{return $x+3;}`
	for _, tc := range []struct{ name, entry string }{
		{"independent", `return increment($input);`},
		{"session", `return $input;`},
		{"php", `$x=$input;for($i=0;$i<16;$i++) $x=increment($x);return $x;`},
	} {
		b.Run(tc.name, func(b *testing.B) {
			prog, err := php.Compile(header + tc.entry)
			if err != nil {
				b.Fatal(err)
			}
			size := runtime.GOMAXPROCS(0)
			p, err := pool.New(pool.Config{Program: prog, Size: size, MaxWaiting: size})
			if err != nil {
				b.Fatal(err)
			}
			ctx := context.Background()
			b.ReportAllocs()
			b.ResetTimer()
			b.RunParallel(func(pb *testing.PB) {
				var state php.Value
				read := func(v php.Value) error { state = v; return nil }
				call := func(c *php.Call, v php.Value) error {
					var err error
					for range 16 {
						v, err = c.Call("increment", v)
						if err != nil {
							return err
						}
					}
					state = v
					return nil
				}
				for pb.Next() {
					state = php.Int(0)
					var e error
					switch tc.name {
					case "independent":
						for range 16 {
							if _, e = p.Run(ctx, state, read); e != nil {
								break
							}
						}
					case "session":
						_, e = p.RunSession(ctx, state, call)
					default:
						_, e = p.Run(ctx, state, read)
					}
					if e != nil || state != php.Int(48) {
						b.Errorf("got %v %v", state, e)
						return
					}
				}
			})
			b.StopTimer()
			if s := p.Stats(); s.Idle != size || s.Rebuilt+s.Failed > 0 {
				b.Fatal(s)
			}
		})
	}
}
