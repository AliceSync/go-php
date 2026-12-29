package pool_test

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"strings"
	"sync"
	"testing"
	"testing/fstest"

	php "github.com/AliceSync/go-php"
	"github.com/AliceSync/go-php/pool"
)

func pricingProject(t *testing.T) (*php.Modules, *php.Project) {
	t.Helper()
	m, err := php.CompileModules(map[string]string{
		"app/main.php": `return (new Price)->quote($input);`,
		"src/base.php": `abstract class Rate { protected function base(){return 2;} }`,
		"src/price.php": `class Price extends Rate {
			public function quote(int $n): int {
				static $calls=0;
				return ++$calls===1 ? $this->base()*$n : -1;
			}
		}`,
	})
	if err != nil {
		t.Fatal(err)
	}
	project, err := m.Prepare(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return m, project
}

func TestEntrySetup(t *testing.T) {
	m, project := pricingProject(t)
	main := program(t, "return 42;")
	const entry = "app/main.php"
	invalid := []pool.Config{
		{Entry: entry},
		{Entry: entry, Program: main, Modules: m},
		{Entry: entry, Program: &php.Program{}, Project: project},
		{Entry: entry, Project: project, Modules: m},
		{Program: main, Project: project, Modules: m},
		{Entry: "missing", Modules: m},
		{Entry: "missing", Project: project},
		{Entry: entry, Modules: m, PSR4: map[string]string{"Invalid": "lib"}},
		{Program: main, PSR4: map[string]string{"App\\": "../bad"}},
	}
	for _, path := range []string{".", "..", "./app.php", "../app.php", "/app.php", "app//file.php", "dir/", "a:b", "a\\b", "\x00", "\xff", strings.Repeat("x", 4097)} {
		invalid = append(invalid, pool.Config{Entry: path, FS: fstest.MapFS{}})
	}
	for i, c := range invalid {
		c.Size = 1
		c.Bind = func(*php.VM) error { t.Fatal("unexpected bind", i); return nil }
		if _, err := pool.New(c); err == nil {
			t.Fatalf("invalid config %d accepted", i)
		}
	}
}

func checkEntry(p *pool.Pool, input, want int64) (pool.Report, error) {
	return p.Run(nil, php.Int(input), func(v php.Value) error {
		if v != php.Int(want) {
			return fmt.Errorf("got %v, want %d", v, want)
		}
		return nil
	})
}

func TestProjectPoolIsolation(t *testing.T) {
	_, project := pricingProject(t)
	const clients = 12
	for _, discard := range []bool{false, true} {
		p := newPool(t, pool.Config{Size: 3, MaxWaiting: clients, Project: project, Entry: "app/main.php", DiscardBuffers: discard})
		var wg sync.WaitGroup
		for i := 0; i < clients; i++ {
			wg.Add(1)
			go func(id int) {
				defer wg.Done()
				for j := 0; j < 24; j++ {
					x := int64(id*100 + j)
					report, err := checkEntry(p, x, x*2)
					if err != nil || report.Stats.ModulesLoaded != 3 {
						t.Error(report, err)
						return
					}
				}
			}(i)
		}
		wg.Wait()
		if s := p.Stats(); s.Completed != clients*24 || s.Rebuilt+s.Failed != 0 || s.Idle != 3 {
			t.Fatal(s)
		}
	}
	p := newPool(t, pool.Config{Size: 1, Project: project, Program: program(t, `return (new Price)->quote($input);`)})
	if r, err := checkEntry(p, 21, 42); err != nil || r.Stats.ModulesLoaded != 2 {
		t.Fatal(r, err)
	}
}

func TestEntrySPLReset(t *testing.T) {
	m, err := php.CompileModules(map[string]string{
		"main.php": `if (count(spl_autoload_functions())!==0) throw new Exception('loader leaked');
			$current=$input;
			spl_autoload_register(function($name) use ($current) {
				if ($current<0) throw new Exception('autoload failure');
				if ($name==='Rule') require_once 'lib/rule.php';
			});
			return Rule::amount($input);`,
		"lib/rule.php": `class Rule {public static function amount($n){return $n+2;}}`,
	})
	if err != nil {
		t.Fatal(err)
	}
	p := newPool(t, pool.Config{Size: 1, Entry: "main.php", Modules: m})
	for _, x := range []int64{1, 2, -1, 3, 4} {
		r, e := checkEntry(p, x, x+2)
		if x < 0 {
			if e == nil || !strings.Contains(e.Error(), "autoload failure") {
				t.Fatal(e)
			}
		} else if e != nil || r.Stats.ModulesLoaded != 2 {
			t.Fatal(r, e)
		}
	}
	if s := p.Stats(); s.Completed != 4 || s.Failed != 1 || s.Rebuilt != 1 || s.Idle != 1 {
		t.Fatal(s)
	}
}

type countedFS struct {
	fstest.MapFS
	opens int
}

func (f *countedFS) Open(name string) (fs.File, error) {
	f.opens++
	return f.MapFS.Open(name)
}

func TestEntryVirtualRefresh(t *testing.T) {
	// Each change below occurs between requests on this one-slot pool.
	fsys := &countedFS{MapFS: fstest.MapFS{}}
	paths := map[string]string{"App\\": "src"}
	p := newPool(t, pool.Config{Size: 1, Entry: "entry.php", FS: fsys, PSR4: paths})
	if fsys.opens != 0 {
		t.Fatal("opened dynamic entry at setup")
	}
	paths["App\\"] = "elsewhere"
	if _, err := p.Run(nil, php.Null(), nil); err == nil {
		t.Fatal("missing entry was accepted")
	}
	fsys.MapFS["entry.php"] = &fstest.MapFile{Data: []byte(`return (new App\Charge)->add($input);`)}
	for _, n := range []int64{1, 2, 3} {
		fsys.MapFS["src/Charge.php"] = &fstest.MapFile{Data: []byte(fmt.Sprintf(`namespace App;class Charge{public function add($x){return $x+%d;}}`, n))}
		if r, err := checkEntry(p, 40, 40+n); err != nil || r.Stats.ModulesLoaded != 2 {
			t.Fatal(r, err)
		}
	}
	if s := p.Stats(); s.Completed != 3 || s.Failed != 1 || s.Rebuilt != 1 || s.Idle != 1 {
		t.Fatal(s)
	}
}

func TestStaticEntryPriority(t *testing.T) {
	m, err := php.CompileModules(map[string]string{"entry.php": `return include 'extra.php';`})
	if err != nil {
		t.Fatal(err)
	}
	fsys := fstest.MapFS{
		"entry.php": {Data: []byte("return -1;")},
		"extra.php": {Data: []byte("return $input;")},
	}
	p := newPool(t, pool.Config{Size: 1, Entry: "entry.php", Modules: m, FS: fsys})
	if _, err := checkEntry(p, 42, 42); err != nil {
		t.Fatal(err)
	}
	p = newPool(t, pool.Config{Size: 1, Entry: "entry.php", Modules: m, FS: fsys, Limits: php.Limits{MaxSteps: 1}})
	if _, err := p.Run(nil, php.Int(42), nil); !errors.Is(err, php.ErrLimit) {
		t.Fatal(err)
	}
}
