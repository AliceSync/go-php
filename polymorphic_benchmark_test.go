package php_test

import (
	"fmt"
	"testing"

	php "github.com/AliceSync/go-php"
)

const dispatchSource = `
    class Local1 extends L5 {}
    class Local2 extends L5 {}
    class Local3 extends L5 {}
    class Local4 extends L5 {}
    class Local5 extends L5 {}
    class Local6 extends L5 {}
    function dispatchRows(array $rows):int{
        $s=0;
        foreach($rows as $i=>$x){
            if($x instanceof Cost)$s+=$x->cost($i)+$x->fee;
        }
        return $s;
    }`

func dispatchRows(t testing.TB, vm *php.VM, n int) (php.Value, php.Value) {
	t.Helper()
	first, e := vm.Eval(ctx, adaptiveSource)
	if e != nil {
		t.Fatal(e)
	}
	_, e = vm.Eval(ctx, dispatchSource)
	if e != nil {
		t.Fatal(e)
	}
	classes := []string{"L5", "Other", "Local1", "Local2", "Local3", "Local4", "Local5", "Local6"}
	items := []php.Value{first}
	for _, name := range classes[1:n] {
		v, e := vm.NewObject(ctx, name)
		if e != nil {
			t.Fatal(e)
		}
		items = append(items, v)
	}
	data := make([]php.Value, 1024)
	var total int64
	for i := range data {
		data[i] = items[i%n]
		total += int64(i) + 3
		if i%n == 1 {
			total += 7
		}
	}
	return php.List(data...), php.Int(total)
}

func BenchmarkPolymorphic(b *testing.B) {
	for _, n := range []int{1, 2, 4, 8} {
		for _, enabled := range []bool{false, true} {
			b.Run(fmt.Sprintf("classes%d/adaptive%t", n, enabled), func(b *testing.B) {
				vm := php.New(php.WithAdaptive(enabled))
				data, want := dispatchRows(b, vm, n)
				if got, e := vm.Call(ctx, "dispatchRows", data); e != nil || got != want {
					b.Fatal(got, e)
				}
				old, e := vm.AdaptiveStats()
				if e != nil {
					b.Fatal(e)
				}
				b.ReportAllocs()
				b.ResetTimer()
				for i := 0; i < b.N; i++ {
					got, e := vm.Call(ctx, "dispatchRows", data)
					if e != nil || got != want {
						b.Fatal(got, e)
					}
				}
				b.StopTimer()
				st, e := vm.AdaptiveStats()
				if e != nil {
					b.Fatal(e)
				}
				b.ReportMetric(float64(st.Methods-old.Methods)/float64(b.N), "method_hits/op")
				b.ReportMetric(float64(st.Installs-old.Installs)/float64(b.N), "installs/op")
			})
		}
	}
}
