package php_test

import (
	"context"
	"testing"

	php "github.com/AliceSync/go-php"
)

// One precompiled entry invokes an actual Go callback. The request context
// is reused, with no timer, as it would be for a batch of in-process calls.
func BenchmarkTypedHost(b *testing.B) {
	type key struct{}
	c := context.WithValue(context.Background(), key{}, int64(2))
	lookup := func(ctx context.Context, n int64) (int64, error) {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		return n + ctx.Value(key{}).(int64), nil
	}
	for _, test := range []struct {
		name, body string
		fn         any
		want       php.Value
	}{
		{"Int", `return host(7);`, func(n int64) int64 { return n + 2 }, php.Int(9)},
		{"Price", `return host("widget");`, func(s string) (int64, error) { return int64(len(s)), nil }, php.Int(6)},
		{"Value", `return host(7);`, func(n php.Value) (php.Value, error) { return n, nil }, php.Int(7)},
		{"Context", `return host(7);`, lookup, php.Int(9)},
		{"ContextRead", `return host();`, func(ctx context.Context) (int64, error) { return ctx.Value(key{}).(int64), ctx.Err() }, php.Int(2)},
		{"ContextValue", `return host(7);`, func(ctx context.Context, n php.Value) (php.Value, error) { return n, ctx.Err() }, php.Int(7)},
		{"ContextLoop", `$sum=0;for($i=0;$i<128;$i++){$sum+=host($i);}return $sum;`, lookup, php.Int(8384)},
	} {
		b.Run(test.name, func(b *testing.B) {
			vm := php.New()
			if err := vm.Bind("host", test.fn); err != nil {
				b.Fatal(err)
			}
			p, err := php.Compile(test.body)
			if err != nil {
				b.Fatal(err)
			}
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				v, err := vm.Run(c, p)
				if err != nil || v != test.want {
					b.Fatal(v, err)
				}
			}
		})
	}
}
