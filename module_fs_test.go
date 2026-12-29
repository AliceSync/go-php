package php_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	php "github.com/AliceSync/go-php"
)

func TestIncludeOpcodeAndScope(t *testing.T) {
	files := map[string]string{
		"app/main.php": `class C {
			private int $n=4;
			function work($i) {
				$first=include './bump.php';
				$skip=require_once __DIR__.'/bump.php';
				$again=include('bump.php');
				$other=include_once '././bump.php';
				$last=require_one 'app/bump.php';
				return [$first,$skip,$again,$other,$last,$i,$created];
			}
		}
		$absent=include_once 'missing.php';
		return (new C)->work(3)===[7,true,11,true,true,11,'app/bump.php']
			&& !isset($created) && $absent===false;`,
		"app/bump.php": `$i+=$this->n;$created=__FILE__;return $i;`,
	}
	m, err := php.CompileModules(files)
	must(t, err)
	data, err := m.MarshalBinary()
	must(t, err)
	q, err := php.LoadModules(data)
	must(t, err)
	fsys := fstest.MapFS{}
	for name, src := range files {
		fsys[name] = &fstest.MapFile{Data: []byte(src)}
	}
	for _, opt := range []php.Option{php.WithModules(m), php.WithModules(q), php.WithFS(fsys)} {
		for _, fast := range []bool{true, false} {
			vm := php.New(opt, php.WithOptimizations(fast))
			v, err := vm.RunFile(ctx, "app/main.php")
			want(t, v, err, php.Bool(true))
			stats, err := vm.LastStats()
			must(t, err)
			if stats.ModulesLoaded != 3 {
				t.Fatal(stats)
			}
		}
	}
	program, err := php.Compile(`return include_once 'missing.php';`)
	must(t, err)
	var out strings.Builder
	must(t, program.Disassemble(&out))
	if !strings.Contains(out.String(), "INCLUDE") {
		t.Fatal(out.String())
	}
	data, err = program.MarshalBinary()
	must(t, err)
	program, err = php.LoadProgram(data)
	must(t, err)
	v, err := php.New().Run(ctx, program)
	want(t, v, err, php.Bool(false))
}

type moduleOpen func(string) (fs.File, error)

func (f moduleOpen) Open(name string) (fs.File, error) { return f(name) }

func TestVirtualFSResolution(t *testing.T) {
	m, err := php.CompileModules(map[string]string{"fixed.php": "return 2;", "app/fallback.php": "return 3;"})
	must(t, err)
	fsdata := fstest.MapFS{
		"fixed.php":    {Data: []byte("return -1;")},
		"root.php":     {Data: []byte("return 5;")},
		"app/root.php": {Data: []byte("return 7;")},
		"app/main.php": {Data: []byte(`$a=include 'fixed.php'; $b=require 'fallback.php';
			$c=require 'root.php'; $d=include './root.php';$e=include_once '../root.php';
			return [$a,$b,$c,$d,$e]===[2,3,5,7,true];`)},
	}
	var paths []string
	open := moduleOpen(func(name string) (fs.File, error) {
		paths = append(paths, name)
		return fsdata.Open(name)
	})
	vm := php.New(php.WithModules(m), php.WithFS(open))
	v, err := vm.RunFile(ctx, "app/main.php")
	want(t, v, err, php.Bool(true))
	if got := strings.Join(paths, ","); got != "app/main.php,fallback.php,root.php,app/root.php" {
		t.Fatal(got)
	}
	program, err := php.Compile(`return include $name;`)
	must(t, err)
	n := len(paths)
	for _, path := range []string{"", "/root.php", "../root.php", "a/../../root.php", "x:/../root.php", "php://input", "a\\b", "a\x00/../root.php", string([]byte{0xff}), "\xff/../root.php", strings.Repeat("a", 4097)} {
		must(t, vm.Set("name", path))
		if _, err := vm.Run(ctx, program); err == nil || len(paths) != n {
			t.Fatal(path, err, paths)
		}
	}
}

func TestVirtualFSSessions(t *testing.T) {
	data := fstest.MapFS{}
	calls := 0
	opt := php.WithFS(moduleOpen(func(name string) (fs.File, error) { calls++; return data.Open(name) }))
	a, b := php.New(opt), php.New(opt)
	v, err := a.Eval(ctx, `return include_once "x";`)
	want(t, v, err, php.Bool(false))
	data["x"] = &fstest.MapFile{Data: []byte("return ; +;")}
	if _, err := a.Eval(ctx, `return include_once 'x';`); err == nil || !strings.Contains(err.Error(), "ParseError") {
		t.Fatal(err)
	}
	data["x"].Data = []byte("return 1;")
	v, err = a.RunFile(ctx, "x")
	want(t, v, err, php.Int(1))
	data["x"].Data = []byte("return 2;")
	v, err = a.Eval(ctx, `$x=require 'x';$y=include_once './x';return [$x,$y]===[1,true];`)
	want(t, v, err, php.Bool(true))
	v, err = b.RunFile(ctx, "x")
	want(t, v, err, php.Int(2))
	for _, reset := range []func() error{a.ResetForReuse, a.Reset} {
		must(t, reset())
		v, err = a.Eval(ctx, `return require_once 'x';`)
		want(t, v, err, php.Int(2))
	}
	if calls != 6 {
		t.Fatal(calls)
	}
	data["throw"] = &fstest.MapFile{Data: []byte(`throw new Exception('problem');`)}
	v, err = a.Eval(ctx, `try{include 'throw';}catch(Exception $e){return include_once 'throw';}return false;`)
	want(t, v, err, php.Bool(true))
	data["cycle"] = &fstest.MapFile{Data: []byte(`return include_once './cycle';`)}
	v, err = a.RunFile(ctx, "cycle")
	want(t, v, err, php.Bool(true))
}

type contextFiles struct{ fs.FS }

func (f contextFiles) OpenContext(ctx context.Context, name string) (fs.File, error) {
	<-ctx.Done()
	return nil, ctx.Err()
}

type sourceFile struct {
	fs.File
	read  func([]byte) (int, error)
	close func() error
}

func (f *sourceFile) Read(b []byte) (int, error) { return f.read(b) }
func (f *sourceFile) Close() error               { return f.close() }

func TestVirtualFSReadFailures(t *testing.T) {
	small := fstest.MapFS{"x": {Data: []byte("return 1;")}}
	for _, tc := range []struct {
		name              string
		read              func([]byte) (int, error)
		closeErr, errorIs error
	}{
		{"short", func([]byte) (int, error) { return 0, io.ErrUnexpectedEOF }, nil, io.ErrUnexpectedEOF},
		{"stall", func([]byte) (int, error) { return 0, nil }, nil, io.ErrNoProgress},
		{"long", func(p []byte) (int, error) { return len(p), nil }, nil, php.ErrLimit},
		{"close", func([]byte) (int, error) { return 0, io.EOF }, fs.ErrPermission, fs.ErrPermission},
	} {
		t.Run(tc.name, func(t *testing.T) {
			closed := 0
			vm := php.New(php.WithFS(moduleOpen(func(name string) (fs.File, error) {
				f, err := small.Open(name)
				return &sourceFile{f, tc.read, func() error { closed++; _ = f.Close(); return tc.closeErr }}, err
			})))
			_, err := vm.Eval(ctx, `try{return include_once 'x';}catch(Throwable $e){throw $e;}`)
			if closed != 1 || !errors.Is(err, tc.errorIs) {
				t.Fatal(closed, err)
			}
		})
	}
	for _, open := range []moduleOpen{
		func(string) (fs.File, error) {
			return nil, &fs.PathError{Op: "open", Path: "host/private", Err: fs.ErrPermission}
		},
		func(string) (fs.File, error) { panic("host/private") },
	} {
		vm := php.New(php.WithFS(open))
		_, err := vm.Eval(ctx, `try{return include 'x';}catch(Throwable $e){throw $e;}`)
		var pe *php.Error
		if !errors.As(err, &pe) || pe.Kind != "HostError" || strings.Contains(err.Error(), "host/private") {
			t.Fatal(err)
		}
	}
	vm := php.New(php.WithTimeout(10*time.Millisecond), php.WithFS(contextFiles{small}))
	if _, err := vm.RunFile(ctx, "x"); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
}

func TestVirtualFSBudgets(t *testing.T) {
	files := fstest.MapFS{"x": {Data: []byte("return 123456;")}}
	for _, limits := range []php.Limits{{MaxSteps: 5}, {MaxMemory: 300}} {
		vm := php.New(php.WithFS(files), php.WithLimits(limits))
		if _, err := vm.RunFile(ctx, "x"); !errors.Is(err, php.ErrLimit) {
			t.Fatal(limits, err)
		}
	}
	for _, test := range []struct{ count, size int }{{1024, 1}, {8, 1 << 20}, {0, 1<<20 + 1}} {
		b := []byte(strings.Repeat(" ", test.size))
		entries := fstest.MapFS{}
		for i := 0; i <= test.count; i++ {
			entries[fmt.Sprint(i)] = &fstest.MapFile{Data: b}
		}
		vm := php.New(php.WithFS(entries))
		for i := 0; i < test.count; i++ {
			v, err := vm.RunFile(ctx, fmt.Sprint(i))
			want(t, v, err, php.Int(1))
		}
		if _, err := vm.RunFile(ctx, fmt.Sprint(test.count)); !errors.Is(err, php.ErrLimit) {
			t.Fatal(test, err)
		}
		if test.count > 0 {
			must(t, vm.ResetForReuse())
			v, err := vm.RunFile(ctx, fmt.Sprint(test.count))
			want(t, v, err, php.Int(1))
		}
	}
}

func TestVirtualFSConcurrentVMs(t *testing.T) {
	files := fstest.MapFS{"x": {Data: []byte(`$n=($n??0)+1;return $n;`)}}
	opt := php.WithFS(files)
	var wg sync.WaitGroup
	for i := 0; i < 12; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			vm := php.New(opt)
			for j := 1; j <= 32; j++ {
				v, err := vm.RunFile(ctx, "x")
				if err != nil || v != php.Int(int64(j)) {
					t.Error(v, err)
					return
				}
			}
		}()
	}
	wg.Wait()
}

// Compare the same entry program and module body. Cold includes a session
// reset. Warm repeats the body. Once measures a hit after the first load.
func BenchmarkModuleLookup(b *testing.B) {
	const file, source = "app/price.php", "return 7*6;"
	mods, err := php.CompileModules(map[string]string{file: source})
	if err != nil {
		b.Fatal(err)
	}
	files := fstest.MapFS{file: {Data: []byte(source)}}
	entry, err := php.CompileFile("main.php", "return include 'app/price.php';")
	if err != nil {
		b.Fatal(err)
	}
	once, err := php.CompileFile("main.php", "return require_once 'app/price.php';")
	if err != nil {
		b.Fatal(err)
	}
	for _, mode := range []struct {
		name string
		opt  php.Option
	}{
		{"Modules", php.WithModules(mods)},
		{"FS", php.WithFS(files)},
	} {
		for _, run := range []struct {
			name     string
			p        *php.Program
			cold     bool
			expected php.Value
		}{
			{"Cold", entry, true, php.Int(42)}, {"Warm", entry, false, php.Int(42)}, {"Once", once, false, php.Bool(true)},
		} {
			b.Run(mode.name+"/"+run.name, func(b *testing.B) {
				vm := php.New(mode.opt)
				if v, err := vm.Run(ctx, run.p); err != nil || v != php.Int(42) {
					b.Fatal(v, err)
				}
				b.ReportAllocs()
				b.ResetTimer()
				for i := 0; i < b.N; i++ {
					if run.cold {
						if err := vm.ResetForReuse(); err != nil {
							b.Fatal(err)
						}
					}
					if v, err := vm.Run(ctx, run.p); err != nil || v != run.expected {
						b.Fatal(v, err)
					}
				}
			})
		}
	}
}
