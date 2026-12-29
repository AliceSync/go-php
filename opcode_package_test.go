package php_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"testing"

	php "github.com/AliceSync/go-php"
)

// Every file contributes a class with shared method signatures, repeated
// property names and distinct literals. Measure deserialization separately
// from source compilation, execution and per-request linking.
func classPackage(t testing.TB, count int) []byte {
	t.Helper()
	files := make(map[string]string, count+1)
	files["base.php"] = `namespace App; interface Rule {public function apply(int $units):int;}`
	for i := 0; i < count; i++ {
		files[fmt.Sprintf("rules/Price%d.php", i)] = fmt.Sprintf(`namespace App;
           final class Price%d implements Rule {
               public function __construct(private int $rate) {}
               public function apply(int $units): int {
                   return $this->rate*$units+%d;
               }
               public function total(array $rows): int {
                   $sum=0;
                   foreach ($rows as $row) $sum += $this->apply($row['qty']);
                   return $sum;
               }
           }`, i, i)
	}
	m, e := php.CompileModules(files)
	if e != nil {
		t.Fatal(e)
	}
	b, e := m.MarshalBinary()
	if e != nil {
		t.Fatal(e)
	}
	return b
}

func BenchmarkLoadClassPackage(b *testing.B) {
	for _, n := range []int{128, 512} {
		b.Run(fmt.Sprint(n), func(b *testing.B) {
			raw := classPackage(b, n)
			m, e := php.LoadModules(raw)
			if e != nil {
				b.Fatal(e)
			}
			if got, e := m.MarshalBinary(); e != nil || !bytes.Equal(raw, got) {
				b.Fatal("round trip", e)
			}
			b.ReportAllocs()
			b.ResetTimer()
			b.ReportMetric(float64(len(raw)), "bytes/image")
			for i := 0; i < b.N; i++ {
				if _, e := php.LoadModules(raw); e != nil {
					b.Fatal(e)
				}
			}
		})
	}
}

func TestClassPackageIsolation(t *testing.T) {
	raw := classPackage(t, 128)
	original := bytes.Clone(raw)
	m, err := php.LoadModules(raw)
	must(t, err)
	clear(raw) // The caller may immediately erase decrypted bytes.
	got, err := m.MarshalBinary()
	must(t, err)
	if !bytes.Equal(got, original) {
		t.Fatal("loaded modules retained input bytes or changed the image")
	}
	for _, fast := range []bool{false, true} {
		vm := php.New(php.WithModules(m), php.WithOptimizations(fast))
		for _, i := range []int{0, 64, 127} {
			_, err = vm.RunFile(ctx, "base.php")
			must(t, err)
			_, err = vm.RunFile(ctx, fmt.Sprintf("rules/Price%d.php", i))
			must(t, err)
			v, err := vm.Eval(ctx, fmt.Sprintf(`return (new \App\Price%d(3))->total([['qty'=>1],['qty'=>4]]);`, i))
			want(t, v, err, php.Int(int64(15+2*i)))
			must(t, vm.Reset())
		}
	}
}

func TestClassPackageCancellation(t *testing.T) {
	raw := classPackage(t, 64)
	c, cancel := context.WithCancel(ctx)
	defer cancel()
	cc := &checkedContext{Context: c, cancel: cancel}
	if m, err := php.LoadModulesContext(cc, raw); !errors.Is(err, context.Canceled) || m != nil {
		t.Fatalf("partial module set after cancellation or incorrect error: %v", err)
	}
}

func TestClassPackagePreflight(t *testing.T) {
	classExample(t, `class Child extends bASE {} class Base {}`, true)
	classExample(t, `class LocalError extends eXception {}`, true)
	classExample(t, `class Child implements Other { }`, false)
	classExample(t, `class Child { use External; }`, false)
}
