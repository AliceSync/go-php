package php_test

import (
	"bytes"
	"testing"
	"time"

	php "github.com/AliceSync/go-php"
)

// Compare setup stages separately from steady-state execution. The released
// application can open a package once and share it across many VMs.
func BenchmarkPackage(b *testing.B) {
	for _, tc := range []struct{ name, src string }{{"Small", loopSource}, {"Extended", extended}} {
		b.Run(tc.name, func(b *testing.B) {
			p, e := php.Compile(tc.src)
			if e != nil {
				b.Fatal(e)
			}
			raw, e := p.MarshalBinary()
			if e != nil {
				b.Fatal(e)
			}
			key, e := php.GenerateKey()
			if e != nil {
				b.Fatal(e)
			}
			defer clear(key)
			label := []byte("bench@1")
			box, e := p.Seal(key, label)
			if e != nil {
				b.Fatal(e)
			}
			source, e := php.SealSource(key, tc.src, label)
			if e != nil {
				b.Fatal(e)
			}
			if check, e := php.OpenProgram(key, box, label); e != nil {
				b.Fatal(e)
			} else if out, e := check.MarshalBinary(); e != nil || !bytes.Equal(out, raw) {
				b.Fatal("round trip", e)
			}
			for _, stage := range []struct {
				name string
				size int
				run  func() error
			}{
				{"Compile", len(tc.src), func() error { _, e := php.Compile(tc.src); return e }},
				{"Marshal", len(raw), func() error { _, e := p.MarshalBinary(); return e }},
				{"Load", len(raw), func() error { _, e := php.LoadProgram(raw); return e }},
				{"Seal", len(box), func() error { _, e := p.Seal(key, label); return e }},
				{"Open", len(box), func() error { _, e := php.OpenProgram(key, box, label); return e }},
				{"OpenSourceCompile", len(source), func() error {
					s, e := php.OpenSource(key, source, label)
					if e != nil {
						return e
					}
					_, e = php.Compile(s)
					return e
				}},
			} {
				b.Run(stage.name, func(b *testing.B) {
					b.ReportAllocs()
					b.ReportMetric(float64(stage.size), "bytes/file")
					for i := 0; i < b.N; i++ {
						if err := stage.run(); err != nil {
							b.Fatal(err)
						}
					}
				})
			}
		})
	}
}

// Use one shared, loaded image per source. Include the per-invocation
// context timer in Timeout. All three paths verify every result.
func BenchmarkSpecialization(b *testing.B) {
	rotating := mixedInputs(b)
	var names []testInput
	for _, tc := range rotating {
		names = append(names, testInput{name: tc.name})
	}
	for _, set := range []struct {
		src   string
		cases []testInput
	}{
		{workloads, []testInput{{"sum10000", php.Null(), 49995000}, {"sort256", php.Null(), 636}, {"stream256", php.Null(), 384}}},
		{extended, extendedInputs()}, {general, generalInputs(b)}, {representative, businessInputs(b)}, {validation, validationInputs(b)},
		{mixed, names},
	} {
		p, e := php.Compile(set.src)
		if e != nil {
			b.Fatal(e)
		}
		data, e := p.MarshalBinary()
		if e != nil {
			b.Fatal(e)
		}
		p, e = php.LoadProgram(data)
		if e != nil {
			b.Fatal(e)
		}
		for idx, tc := range set.cases {
			var rotation *mixedCase
			if set.src == mixed {
				rotation = &rotating[idx]
			}
			b.Run(tc.name, func(b *testing.B) {
				for _, variant := range []string{"Off", "On", "Timeout"} {
					b.Run(variant, func(b *testing.B) {
						var limit time.Duration
						if variant == "Timeout" {
							limit = time.Second
						}
						vm := php.New(php.WithOptimizations(variant != "Off"), php.WithTimeout(limit))
						if _, e := vm.Run(ctx, p); e != nil {
							b.Fatal(e)
						}
						run := func(n int) {
							if rotation != nil {
								rotation.check(b, vm, n)
								return
							}
							if !tc.arg.IsNull() {
								checkExtended(b, vm, tc, n)
								return
							}
							want := php.Int(tc.want)
							for i := 0; i < n; i++ {
								v, e := vm.Call(ctx, tc.name)
								if e != nil || v != want {
									b.Fatal(v, e)
								}
							}
						}
						run(100)
						b.ReportAllocs()
						b.ResetTimer()
						run(b.N)
					})
				}
			})
		}
	}
}
