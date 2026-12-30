package php_test

import (
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"

	php "github.com/AliceSync/go-php"
)

func TestGroupedImportProject(t *testing.T) {
	modules, err := php.CompileModules(map[string]string{
		"app.php": `namespace Shop;
            use \Domain\{Base as ParentOrder, Contracts\Taxable as Contract, Tools\Total, Values as V,};
            class Invoice extends ParentOrder implements Contract {
                use Total;
                function price(V\Line $item): int { return $this->sum($item->amount) + $this->fee(); }
            }
            return (new Invoice)->price(new V\Line(17));`,
		"base.php":     `namespace Domain; abstract class Base{function fee():int{return 4;}}`,
		"contract.php": `namespace Domain\Contracts; interface Taxable { function price(\Domain\Values\Line $item):int; }`,
		"total.php":    `namespace Domain\Tools; trait Total {function sum($x){return 2*$x;}}`,
		"line.php":     `namespace Domain\Values; final class Line{ function __construct(public int $amount){} }`,
	})
	must(t, err)
	graph, err := modules.Analyze(ctx)
	must(t, err)
	wantEdges := map[string]string{`Domain\Base`: "base.php", `Domain\Contracts\Taxable`: "contract.php", `Domain\Tools\Total`: "total.php", `Domain\Values\Line`: "line.php"}
	for _, e := range graph.Dependencies {
		if file, ok := wantEdges[e.Name]; ok && e.State == php.DependencyResolved && e.Target == file {
			delete(wantEdges, e.Name)
		}
	}
	if len(wantEdges) != 0 {
		t.Fatal(wantEdges, graph.Dependencies)
	}
	raw, err := modules.MarshalBinary()
	must(t, err)
	loaded, err := php.LoadModules(raw)
	must(t, err)
	for _, m := range []*php.Modules{modules, loaded} {
		p, err := m.Prepare(ctx)
		must(t, err)
		after, err := p.Analyze(ctx)
		must(t, err)
		if !reflect.DeepEqual(after, graph) {
			t.Fatalf("changed graph: %#v", after)
		}
		for _, fast := range []bool{true, false} {
			vm := php.New(php.WithProject(p), php.WithOptimizations(fast))
			for i := 0; i < 2; i++ {
				v, e := vm.RunFile(ctx, "app.php")
				want(t, v, e, php.Int(38))
				must(t, vm.ResetForReuse())
			}
		}
	}
}

func TestImportErrors(t *testing.T) {
	for _, s := range []string{
		`use A\{};`, `use A\{X,,Y};`, `use A\{B\{C}};`, `use A\{\B};`,
		`use A\{B}, D\E;`, `use A\B, D\{E};`, `use A\B,;`, `use A\{X as};`,
		`use function A\{function f};`, `use const A\{function f};`, `use A\{function \f};`,
		`use A\{B as C, D as c};`, `use A\{function f}; use function B\f;`,
		`use A\{const X, const B as X};`, `use A\{B as self};`, `use A\{B as int};`,
		`use A\{B as function};`, `use A\{B}; class b{}`, `interface B{} use A\{B};`,
		`function F(){} use function A\{f};`, `use const A\{X}; const X=1;`,
		"use " + strings.Repeat("N", 1022) + `\{Ab};`,
	} {
		if _, err := php.CompileFile("bad.php", "namespace Client;\n"+s); !errors.Is(err, php.ErrorKind("ParseError")) {
			t.Errorf("%s: %v", s, err)
		}
	}
	var f strings.Builder
	f.WriteString("use " + strings.Repeat("X", 1000) + `\{`)
	for i := 0; i < 4200; i++ {
		fmt.Fprintf(&f, "Item%d,", i)
	}
	f.WriteString("};")
	if _, err := php.Compile(f.String()); !errors.Is(err, php.ErrLimit) {
		t.Fatal(err)
	}
}

func TestImportScopes(t *testing.T) {
	for _, s := range []string{
		`namespace N; use N\{X}; class X{}`, `namespace N; class X{} use N\{X};`,
		`namespace N; use function N\{x}; function X(){}`, `namespace N; use const N\{X}; const X=1;`,
		`namespace N { use A\{X}; } namespace N { use B\{X}; }`,
		`namespace N; use A\{function\f as F, const\K as K};`,
	} {
		if _, err := php.Compile(s); err != nil {
			t.Errorf("%s: %v", s, err)
		}
	}
}
