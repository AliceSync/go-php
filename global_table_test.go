package php_test

import (
	"fmt"
	"testing"

	php "github.com/AliceSync/go-php"
)

// Force both the input and a foreach binding into the first and the
// spillover slots. Include rebinding, unset and subsequent host writes.
func TestFirstGlobal(t *testing.T) {
	m, err := php.CompileModules(map[string]string{
		"a.php": `require "b.php"; $var += 2;`,
		"b.php": `foreach ($items as &$var) { $var += 1; }`,
	})
	must(t, err)
	for _, first := range []string{"items", "var", "other"} {
		for _, fast := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/%t", first, fast), func(t *testing.T) {
				vm := php.New(php.WithModules(m), php.WithOptimizations(fast))
				for round := 0; round < 2; round++ {
					for _, name := range []string{"", "$", "items", "$var", "other", "tail"} {
						if _, ok := vm.Get(name); ok {
							t.Fatalf("unexpected global %q", name)
						}
					}
					must(t, vm.Set(first, nil))
					if v, ok := vm.Get("$" + first); !ok || !v.IsNull() {
						t.Fatalf("missing null %v", v)
					}
					must(t, vm.Set("$items", []int{3, 7}))
					must(t, vm.Set("var", 15))
					must(t, vm.Set("other", 29))
					_, err := vm.RunFile(ctx, "a.php")
					must(t, err)
					if v, ok := vm.Get("$var"); !ok || v != php.Int(10) {
						t.Fatal(v, ok)
					}
					must(t, vm.Set("var", 33))
					v, err := vm.Eval(ctx, `$tail=$var;unset($var);$copy=$items;$items[1]=30;return $copy===[4,33] && $tail===33 && $other===29;`)
					want(t, v, err, php.Bool(true))
					if v, ok := vm.Get("var"); ok {
						t.Fatal(v)
					}
					must(t, vm.Set("var", 6))
					v, err = vm.Eval(ctx, `$var=&$other;++$var;return [$items[1],$other] === [30,30];`)
					want(t, v, err, php.Bool(true))
					must(t, vm.Reset())
				}
			})
		}
	}
}
