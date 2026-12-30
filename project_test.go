package php_test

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
)

func indexed(t *testing.T, sources map[string]string) *php.Project {
	t.Helper()
	m, e := php.CompileModules(sources)
	must(t, e)
	p, e := m.Prepare(ctx)
	must(t, e)
	return p
}

func TestProjectRoundTrip(t *testing.T) {
	files := fstest.MapFS{
		"main.php":    {Data: []byte(`return (new Team\Worker)->run();`)},
		"src/a.php":   {Data: []byte(`namespace Team;interface Job {function run();} trait Reads {function amount(){return 12;}}`)},
		"src/b.php":   {Data: []byte(`namespace Team;abstract class Base implements Job {use Reads;}`)},
		"src/c.php":   {Data: []byte(`namespace Team;final class Worker extends Base {function run(){return $this->amount()+Status::OK->value;}}`)},
		"src/d.php":   {Data: []byte(`namespace Team;enum Status:int{case OK=5;}`)},
		"private.txt": {Data: []byte("invalid @@@")},
		"link.php":    {Data: []byte("bad"), Mode: fs.ModeSymlink},
	}
	p, e := php.CompileProject(ctx, files)
	must(t, e)
	clear(files)
	raw, e := p.Modules().MarshalBinary()
	must(t, e)
	mods, e := php.LoadModules(raw)
	must(t, e)
	clear(raw)
	loaded, e := mods.Prepare(nil)
	must(t, e)
	for _, proj := range []*php.Project{p, loaded} {
		if s := proj.Stats(); s != (php.ProjectStats{Files: 5, Types: 5, PrelinkedTypes: 5}) {
			t.Fatal(s)
		}
		if name, ok := proj.ClassFile(`\team\WORKER`); !ok || name != "src/c.php" {
			t.Fatal(name)
		}
		if proj.HasFile("link.php") || proj.HasFile("private.txt") || !proj.HasFile("main.php") {
			t.Fatal(proj.Stats())
		}
		var baseline php.Stats
		for _, fast := range []bool{false, true} {
			vm := php.New(php.WithProject(proj), php.WithOptimizations(fast))
			for i := 0; i < 3; i++ {
				v, e := vm.RunFile(ctx, "main.php")
				want(t, v, e, php.Int(17))
				st, e := vm.LastStats()
				must(t, e)
				if st.ModulesLoaded != 5 {
					t.Fatal(st)
				}
				if !fast {
					baseline = st
				} else if baseline != st {
					t.Fatal(baseline, st)
				}
				must(t, vm.ResetForReuse())
			}
		}
		for _, limits := range []php.Limits{{MaxDepth: baseline.PeakDepth - 1}, {MaxSteps: baseline.Steps - 1}, {MaxMemory: baseline.MemoryCharged - 1}} {
			for _, fast := range []bool{true, false} {
				vm := php.New(php.WithProject(proj), php.WithOptimizations(fast), php.WithLimits(limits))
				if _, e := vm.RunFile(ctx, "main.php"); !errors.Is(e, php.ErrLimit) {
					t.Fatal(limits, fast, e)
				}
			}
		}
	}
}

func TestProjectDynamicBaseAndMutableState(t *testing.T) {
	project := indexed(t, map[string]string{
		"base.php":    `class Base {function get(){return 1;}}`,
		"child.php":   `class Child extends Base {}`,
		"mut.php":     `class Mut {public static int $n=0; const X=2;}`,
		"derived.php": `class Derived extends Mut {static function inc(){return ++self::$n;}}`,
		"entry.php": `
 if($input) {spl_autoload_register(function($name){
   if ($name==='Base'){require 'alternate.php';}
 });}
 return (new Child)->get()*100+Derived::inc()*10+Derived::inc();`,
	})
	if project.Stats().PrelinkedTypes != 4 {
		t.Fatal(project.Stats())
	}
	fsys := fstest.MapFS{"alternate.php": {Data: []byte(`class Base {function get(){return 9;}}`)}}
	var wg sync.WaitGroup
	for k := 0; k < 12; k++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			vm := php.New(php.WithProject(project), php.WithFS(fsys))
			for i := 0; i < 40; i++ {
				if e := vm.Set("input", i%2 == 0); e != nil {
					t.Error(e)
					return
				}
				v, e := vm.RunFile(ctx, "entry.php")
				expected := int64(112)
				if i%2 == 0 {
					expected = 912
				}
				if e != nil || v != php.Int(expected) {
					t.Errorf("want %d, got %v %v", expected, v, e)
					return
				}
				if e := vm.ResetForReuse(); e != nil {
					t.Error(e)
					return
				}
			}
		}()
	}
	wg.Wait()
}

func TestProjectFailures(t *testing.T) {
	m, e := php.CompileModules(map[string]string{"z.php": `class A{}`, "b.php": `trait a{}`})
	must(t, e)
	if _, e := m.Prepare(nil); e == nil || !strings.Contains(e.Error(), "b.php") || !strings.Contains(e.Error(), "z.php") {
		t.Fatal(e)
	}
	cancelled, stop := context.WithCancel(ctx)
	stop()
	if _, e := m.Prepare(cancelled); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
	if _, e := php.CompileProject(cancelled, fstest.MapFS{}); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
	if _, e := php.CompileProject(ctx, nil); e == nil {
		t.Fatal("nil FS")
	}
	if _, e := php.CompileProject(ctx, fstest.MapFS{"too.php": {Data: make([]byte, 1<<20+1)}}); !errors.Is(e, php.ErrLimit) {
		t.Fatal(e)
	}
	var zero *php.Modules
	if _, e := zero.Prepare(ctx); e == nil {
		t.Fatal("nil modules")
	}
	p := indexed(t, map[string]string{
		"a.php":    `class A extends B {}`,
		"b.php":    `class B extends A {}`,
		"c.php":    `class C extends External {}`,
		"good.php": `class Good {}`,
	})
	vm := php.New(php.WithProject(p))
	v, e := vm.Eval(ctx, `
 try {new A;} catch(Error $e) {$cycle=true;}
 try {new C;} catch(Error $e) {$missing=true;}
 return $cycle && $missing && !class_exists('A',false) && !class_exists('B',false) && !class_exists('C',false) && class_exists('Good');`)
	want(t, v, e, php.Bool(true))
	vm = php.New(php.WithProject(p), php.WithModules(p.Modules()))
	v, e = vm.Eval(ctx, `return class_exists('Good');`)
	want(t, v, e, php.Bool(false))
}

func TestProjectLinkConflictAfterCallback(t *testing.T) {
	p := indexed(t, map[string]string{
		"c.php":     `function collide(){return 1;} class C extends Base {}`,
		"other.php": `function collide(){return 2;} class Base{}`,
	})
	vm := php.New(php.WithProject(p))
	v, e := vm.Eval(ctx, `try {new C;}catch(Error $e){return !class_exists('C',false) && class_exists('Base',false) && collide()===2;}`)
	want(t, v, e, php.Bool(true))
}

func TestProjectLargeAndFallback(t *testing.T) {
	files, all, four := project256Sources()
	p := indexed(t, files)
	if p.Stats().PrelinkedTypes != 259 {
		t.Fatal(p.Stats())
	}
	for _, opt := range []php.Option{php.WithOptimizations(true), php.WithOptimizations(false)} {
		vm := php.New(php.WithProject(p), opt)
		for i, entry := range []string{"all.php", "lazy.php", "all.php", "lazy.php"} {
			expected, count := all, 260
			if i%2 == 1 {
				expected, count = four, 8
			}
			v, e := vm.RunFile(ctx, entry)
			want(t, v, e, expected)
			st, e := vm.LastStats()
			must(t, e)
			if st.ModulesLoaded != count {
				t.Fatal(st)
			}
			must(t, vm.ResetForReuse())
		}
	}
	var b strings.Builder
	for i := 0; i < 28; i++ {
		fmt.Fprintf(&b, "class C%d extends Dep{} ", i)
	}
	p = indexed(t, map[string]string{"one.php": b.String(), "two.php": "class Dep{}"})
	if p.Stats().PrelinkedTypes != 1 {
		t.Fatal(p.Stats())
	}
	v, e := php.New(php.WithProject(p)).Eval(ctx, `return new C25 instanceof Dep;`)
	want(t, v, e, php.Bool(true))
}
