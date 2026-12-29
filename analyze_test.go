package php_test

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"testing"

	php "github.com/AliceSync/go-php"
)

func TestAnalyzeDependencyReport(t *testing.T) {
	m, err := php.CompileModules(map[string]string{
		"root.php":     `return 1;`,
		"app/root.php": `return 2;`,
		"app/main.php": `namespace Shop;
			require "root.php";
			require_one "./root.php";
			include __DIR__ . '/opt.php';
			include_once $file;
			require "../../outside.php";
			$ignored = Absent::class;
			function make(){return new Item(1,2);}
			$x=function(){return new \External\Service;};
			class Item extends ParentItem implements Contract {
				use HasPrice;
				public function amount(){ return Rates::get(3); }
				public function dynamic($name) { return new $name; }
			}
			throw new \Exception;`,
		"lib/base.php":  `namespace Shop; abstract class ParentItem {} interface Contract {} trait HasPrice{}`,
		"lib/rates.php": `namespace Shop; class Rates{static function get($n){return $n;}}`,
	})
	must(t, err)
	r, err := m.Analyze(nil)
	must(t, err)
	if r.Types != 5 || len(r.Files) != 5 || !slices.IsSorted(r.Files) || len(r.FileCycles)+len(r.TypeCycles)+len(r.Duplicates) > 0 {
		t.Fatal(r)
	}
	type key struct {
		kind, name, target string
		state              php.DependencyState
	}
	want := map[key]bool{
		{"require", "root.php", "root.php", php.DependencyResolved}:             true,
		{"require_once", "./root.php", "app/root.php", php.DependencyResolved}:  true,
		{"include", "app/opt.php", "", php.DependencyMissing}:                   true,
		{"include_once", "", "", php.DependencyDynamic}:                         true,
		{"require", "../../outside.php", "", php.DependencyInvalid}:             true,
		{"new", `Shop\Item`, "app/main.php", php.DependencyResolved}:            true,
		{"new", `External\Service`, "", php.DependencyMissing}:                  true,
		{"extends", `Shop\ParentItem`, "lib/base.php", php.DependencyResolved}:  true,
		{"implements", `Shop\Contract`, "lib/base.php", php.DependencyResolved}: true,
		{"trait", `Shop\HasPrice`, "lib/base.php", php.DependencyResolved}:      true,
		{"static", `Shop\Rates`, "lib/rates.php", php.DependencyResolved}:       true,
		{"new", "", "", php.DependencyDynamic}:                                  true,
		{"new", "Exception", "", php.DependencyBuiltin}:                         true,
	}
	for _, e := range r.Dependencies {
		k := key{e.Kind, e.Name, e.Target, e.State}
		if !want[k] || e.File != "app/main.php" || e.Line < 2 {
			t.Errorf("unexpected %+v", e)
		}
		delete(want, k)
	}
	if len(want) > 0 {
		t.Fatal("missing", want)
	}
	p, err := m.Prepare(ctx)
	must(t, err)
	raw, err := m.MarshalBinary()
	must(t, err)
	loaded, err := php.LoadModules(raw)
	must(t, err)
	for _, analyze := range []func(context.Context) (*php.DependencyReport, error){p.Analyze, loaded.Analyze, p.Analyze} {
		again, err := analyze(ctx)
		must(t, err)
		if !reflect.DeepEqual(r, again) {
			t.Fatal(again)
		}
		again.Files[0] = "changed"
		again.Dependencies[0].Name = "changed"
	}
}

func TestAnalyzeCyclesDuplicates(t *testing.T) {
	m, err := php.CompileModules(map[string]string{
		"a.php":     `class A extends B {} trait Some {} function price(){}`,
		"b.php":     `class B extends A {} interface SOME {} function Price(){}`,
		"calls.php": `require_once __FILE__; return new SoMe;`,
		"self.php":  `interface X extends Y {} interface Y extends X {}`,
	})
	must(t, err)
	r, err := m.Analyze(ctx)
	must(t, err)
	if r.Types != 5 || len(r.Duplicates) != 2 || len(r.TypeCycles) != 2 || len(r.FileCycles) != 2 {
		t.Fatal(r)
	}
	for _, dup := range r.Duplicates {
		if dup.FirstFile != "a.php" || dup.File != "b.php" || dup.Line != 1 || dup.FirstLine != 1 {
			t.Fatal(dup)
		}
	}
	if _, err = m.Prepare(ctx); err == nil {
		t.Fatal("Prepare accepted duplicate")
	}
	if !slices.ContainsFunc(r.Dependencies, func(d php.Dependency) bool {
		return d.State == php.DependencyAmbiguous && d.Name == "SoMe" && d.Target == ""
	}) {
		t.Fatal(r)
	}
	for _, group := range r.FileCycles {
		if len(group) == 1 && group[0] == "calls.php" {
			continue
		}
		slices.Sort(group)
		if !slices.Equal(group, []string{"a.php", "b.php"}) {
			t.Fatal(group)
		}
	}
}

func TestAnalyzeLongChainAndCancel(t *testing.T) {
	const count = 1024
	files := map[string]string{}
	for i := 0; i < count; i++ {
		files[fmt.Sprintf("c%04d.php", i)] = fmt.Sprintf("class C%d extends C%d {}", i, (i+1)%count)
	}
	m, err := php.CompileModules(files)
	must(t, err)
	r, err := m.Analyze(nil)
	must(t, err)
	if len(r.FileCycles) != 1 || len(r.FileCycles[0]) != count || len(r.TypeCycles) != 1 || len(r.TypeCycles[0]) != count {
		t.Fatal("lost cycle")
	}
	c, cancel := context.WithCancel(ctx)
	cancel()
	if r, err = m.Analyze(c); !errors.Is(err, context.Canceled) || r != nil {
		t.Fatal(err)
	}
	var p *php.Project
	if _, err = p.Analyze(ctx); err == nil {
		t.Fatal("nil project")
	}
}

func TestAnalyzePathParity(t *testing.T) {
	for _, test := range []struct{ expr, target string }{
		{"'hit.php'", "hit.php"},
		{"'./hit.php'", "dir/hit.php"},
		{"'../hit.php'", "hit.php"},
		{"__DIR__ . '/hit.php'", "dir/hit.php"},
		{"'vacant/../hit.php'", "hit.php"},
		{"'near.php'", "dir/near.php"},
	} {
		m, err := php.CompileModules(map[string]string{"dir/main.php": "return require " + test.expr + ";", "dir/hit.php": "return __FILE__;", "hit.php": "return __FILE__;", "dir/near.php": "return __FILE__;"})
		must(t, err)
		r, err := m.Analyze(ctx)
		must(t, err)
		v, err := php.New(php.WithModules(m)).RunFile(ctx, "dir/main.php")
		must(t, err)
		if v.String() != test.target || len(r.Dependencies) != 1 || r.Dependencies[0].Target != test.target {
			t.Fatal(test, v, r)
		}
	}
}
