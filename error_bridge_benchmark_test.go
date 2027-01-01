package php_test

import (
	"context"
	"errors"
	"fmt"
	"testing"

	php "github.com/AliceSync/go-php"
)

// Reuse compiled PHP and a single VM. No logging or external I/O in the
// observer. Compare matching exception paths with and without diagnostics.
func BenchmarkErrorBridge(b *testing.B) {
	cause := errors.New("offline")
	for _, tc := range []struct {
		name, script                 string
		observe, readLast, unhandled bool
	}{
		{"Catch", `try { quote(); } catch (HostError $e) { return 1; }`, false, false, false},
		{"CatchObserver", `try { quote(); } catch (HostError $e) { return 1; }`, true, false, false},
		{"CatchReadLast", `try { quote(); } catch (HostError $e) { return 1; }`, false, true, false},
		{"Unhandled", `quote();`, false, false, true},
		{"UnhandledObserver", `quote();`, true, false, true},
	} {
		b.Run(tc.name, func(b *testing.B) {
			p, err := php.Compile(tc.script)
			if err != nil {
				b.Fatal(err)
			}
			var calls int
			var observer func(context.Context, php.ErrorEvent)
			if tc.observe {
				observer = func(_ context.Context, e php.ErrorEvent) {
					if e.Caught != tc.unhandled && e.Error.Kind == "HostError" {
						calls++
					}
				}
			}
			vm := php.New(php.WithErrorObserver(observer))
			if err = vm.Bind("quote", func() error { return cause }); err != nil {
				b.Fatal(err)
			}
			b.ReportAllocs()
			b.ResetTimer()
			var v php.Value
			var last *php.Error
			for i := 0; i < b.N; i++ {
				v, err = vm.Run(context.Background(), p)
				if (err != nil) != tc.unhandled {
					b.Fatal(err)
				}
				if tc.readLast {
					var readErr error
					last, readErr = vm.LastError()
					if readErr != nil {
						b.Fatal(readErr)
					}
				}
			}
			b.StopTimer()
			if tc.observe && calls != b.N || tc.unhandled && !errors.Is(err, cause) ||
				!tc.unhandled && v.Int() != 1 || tc.readLast && !errors.Is(last, cause) {
				b.Fatal(calls, v, err, last)
			}
		})
	}
}

// Markers and FirstCause both include a fresh callback panic. CachedCause
// measures repeated Go queries on a single previously inspected failure.
func BenchmarkHostPanicQueries(b *testing.B) {
	marker := errors.New("offline")
	source := fmt.Errorf("inventory: %w", marker)
	vm := php.New()
	if err := vm.Bind("read_inventory", func() { panic(source) }); err != nil {
		b.Fatal(err)
	}
	p, err := php.Compile("read_inventory();")
	if err != nil {
		b.Fatal(err)
	}
	for _, mode := range []string{"Markers", "FirstCause", "CachedCause"} {
		b.Run(mode, func(b *testing.B) {
			_, got := vm.Run(nil, p)
			if !errors.Is(got, marker) {
				b.Fatal(got)
			}
			b.ReportAllocs()
			b.ResetTimer()
			for range b.N {
				if mode != "CachedCause" {
					_, got = vm.Run(nil, p)
				}
				if !errors.Is(got, php.ErrHostPanic) || !errors.Is(got, php.ErrAborted) ||
					mode != "Markers" && !errors.Is(got, marker) {
					b.Fatal(got)
				}
			}
		})
	}
}
