package php_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	php "github.com/AliceSync/go-php"
	"github.com/AliceSync/go-php/pool"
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

// A virtual file may not know its length until Read. Exercise both the
// Stat preflight and the lookahead path with the same body.
type reportedSize struct {
	fs.FileInfo
	size int64
}

func (s reportedSize) Size() int64 { return s.size }

type sizedModule struct {
	*sourceFile
	size int64
}

func (f sizedModule) Stat() (fs.FileInfo, error) {
	info, err := f.File.Stat()
	return reportedSize{info, f.size}, err
}

func TestVirtualFSConfiguredLimits(t *testing.T) {
	const src = "return 123456;"
	files := fstest.MapFS{"x": {Data: []byte(src)}}
	for _, tc := range []struct {
		name                        string
		limits                      php.Limits
		kind                        php.LimitKind
		cap, used, requested, steps int64
	}{
		{"steps", php.Limits{MaxSteps: 5}, php.LimitSteps, 5, 1, int64(len(src)), 5},
		{"memory", php.Limits{MaxMemory: 300}, php.LimitMemory, 300, 257, int64(len(src)) * 8, 1},
		{"tie", php.Limits{MaxSteps: 5, MaxMemory: 289}, php.LimitSteps, 5, 1, int64(len(src)), 5},
		{"memory-first", php.Limits{MaxSteps: 6, MaxMemory: 296}, php.LimitMemory, 296, 257, int64(len(src)) * 8, 1},
	} {
		for _, mode := range []string{"vm", "call", "request"} {
			for _, known := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s/%s/known=%t", tc.name, mode, known), func(t *testing.T) {
					reads, closed := 0, 0
					fsys := moduleOpen(func(name string) (fs.File, error) {
						f, e := files.Open(name)
						if e != nil {
							return nil, e
						}
						size := int64(0)
						if known {
							size = int64(len(src))
						}
						return sizedModule{&sourceFile{f, func(b []byte) (int, error) { reads++; return f.Read(b) }, func() error { closed++; return f.Close() }}, size}, nil
					})
					opts := []php.Option{php.WithFS(fsys)}
					c, limit, used := ctx, tc.cap, tc.used
					var req *php.Request
					switch mode {
					case "vm":
						opts = append(opts, php.WithLimits(tc.limits))
					case "call":
						c = limitedContext(t, ctx, tc.limits)
					case "request":
						// An earlier missing file spends one step and 257 bytes. The
						// remaining budget then ties the per-call cap on a different VM.
						l := php.RequestLimits{}
						if tc.kind == php.LimitSteps {
							limit++
							used++
							l.MaxSteps = limit
						} else {
							limit += 257
							used += 257
							l.MaxMemory = limit
						}
						req = newRequest(t, l)
						if _, e := php.New(php.WithFS(fsys)).RunFile(req.Context(), "y"); !errors.Is(e, php.ErrorKind("Error")) {
							t.Fatal(e)
						}
						c = limitedContext(t, req.Context(), tc.limits)
					}
					vm := php.New(opts...)
					v, e := vm.RunFile(c, "x")
					d := assertLimit(t, e, tc.kind, limit, req != nil)
					requested, steps := tc.requested, tc.steps
					if !known {
						if tc.kind == php.LimitSteps {
							requested = tc.cap
						} else {
							bytes := (tc.cap-257)/8 + 1
							requested, steps = bytes*8, 1+bytes
						}
					}
					s, err := vm.LastStats()
					must(t, err)
					if v != php.Null() || d.Used != used || d.Requested != requested || s.Steps != steps || s.MemoryCharged != 257 || s.ModulesLoaded != 0 || closed != 1 || (reads == 0) != known {
						t.Fatal(v, d, s, reads, closed)
					}
					if req != nil {
						totals := req.Stats()
						if totals.Executions != 2 || totals.Steps != 1+s.Steps || totals.MemoryCharged != 514 {
							t.Fatal(totals)
						}
					}
					if mode != "vm" {
						// A rejected module must not leave a partial cache entry.
						v, e = vm.RunFile(nil, "x")
						want(t, v, e, php.Int(123456))
						if closed != 2 {
							t.Fatal(closed)
						}
					}
				})
			}
		}
	}
}

func TestVirtualFSCancelStages(t *testing.T) {
	files := fstest.MapFS{"x": {Data: []byte("return 7;")}}
	for _, when := range []string{"open", "read", "close"} {
		t.Run(when, func(t *testing.T) {
			c, cancel := context.WithCancel(ctx)
			defer cancel()
			reads, closed := 0, 0
			fsys := moduleOpen(func(name string) (fs.File, error) {
				f, e := files.Open(name)
				if e != nil {
					return nil, e
				}
				if when == "open" {
					cancel()
				}
				return &sourceFile{File: f, read: func(p []byte) (int, error) {
					reads++
					if when == "read" {
						cancel()
						return f.Read(p[:1])
					}
					return f.Read(p)
				}, close: func() error {
					closed++
					if when == "close" {
						cancel()
					}
					return f.Close()
				}}, nil
			})
			vm := php.New(php.WithFS(fsys))
			v, e := vm.RunFile(c, "x")
			if !errors.Is(e, context.Canceled) || v != php.Null() || closed != 1 || when == "open" && reads != 0 || when == "read" && reads != 1 {
				t.Fatalf("value=%v err=%v reads=%d closes=%d", v, e, reads, closed)
			}
			s, e := vm.LastStats()
			must(t, e)
			if s.ModulesLoaded != 0 {
				t.Fatal(s)
			}
			// A retry with a fresh context must reopen the source.
			v, e = vm.RunFile(ctx, "x")
			want(t, v, e, php.Int(7))
			if closed != 2 {
				t.Fatal(closed)
			}
		})
	}
}

func TestVirtualFSNonFileAndUnmount(t *testing.T) {
	files := fstest.MapFS{"dir/x": {Data: []byte("return 1;")}}
	vm := php.New(php.WithFS(files))
	if _, e := vm.RunFile(ctx, "dir"); !errors.Is(e, fs.ErrInvalid) {
		t.Fatal(e)
	}
	vm = php.New(php.WithFS(files), php.WithFS(nil))
	if _, e := vm.RunFile(ctx, "dir/x"); !errors.Is(e, php.ErrorKind("Error")) {
		t.Fatal(e)
	}
}

func TestVirtualFSPreflightAndClose(t *testing.T) {
	files := fstest.MapFS{"x": {Data: []byte("return 1;")}}
	for _, size := range []int64{14, math.MaxInt64} {
		fsys := moduleOpen(func(name string) (fs.File, error) {
			f, e := files.Open(name)
			return sizedModule{&sourceFile{f, func([]byte) (int, error) { t.Fatal("unexpected read"); return 0, nil }, func() error { _ = f.Close(); return io.ErrClosedPipe }}, size}, e
		})
		_, err := php.New(php.WithFS(fsys), php.WithLimits(php.Limits{MaxMemory: 300})).RunFile(ctx, "x")
		d := assertLimit(t, err, php.LimitMemory, 300, false)
		if !errors.Is(err, io.ErrClosedPipe) || size == 14 && d.Requested != 112 || size == math.MaxInt64 && d.Requested != math.MaxInt64 {
			t.Fatal(d, err)
		}
	}
}

func TestVirtualFSLimitAndStreamingFailure(t *testing.T) {
	files := fstest.MapFS{"x": {Data: []byte("return 123456;")}}
	for _, test := range []struct {
		l              php.Limits
		kind           php.LimitKind
		cap, requested int64
	}{
		{php.Limits{MaxSteps: 5}, php.LimitSteps, 5, 5},
		{php.Limits{MaxMemory: 300}, php.LimitMemory, 300, 48},
	} {
		closed := 0
		fsys := moduleOpen(func(name string) (fs.File, error) {
			f, e := files.Open(name)
			if e != nil {
				return nil, e
			}
			return sizedModule{&sourceFile{
				File:  f,
				read:  func(b []byte) (int, error) { return len(b), io.ErrUnexpectedEOF },
				close: func() error { closed++; _ = f.Close(); return io.ErrClosedPipe },
			}, 0}, nil
		})
		vm := php.New(php.WithFS(fsys), php.WithLimits(test.l))
		_, e := vm.RunFile(ctx, "x")
		d := assertLimit(t, e, test.kind, test.cap, false)
		if !errors.Is(e, io.ErrUnexpectedEOF) || !errors.Is(e, io.ErrClosedPipe) || closed != 1 || d.Requested != test.requested {
			t.Fatal(e, d, closed)
		}
		last, err := vm.LastError()
		must(t, err)
		if !errors.Is(last, io.ErrUnexpectedEOF) || !errors.Is(last, io.ErrClosedPipe) || !errors.Is(last, test.kind) {
			t.Fatal(last)
		}
	}
}

func TestVirtualFSStaticTie(t *testing.T) {
	const size = 1<<20 + 1
	files := fstest.MapFS{"x": {Data: []byte("return 1;")}}
	for _, tc := range []struct {
		steps, mem int64
		kind       php.LimitKind
		cap, want  int64
	}{
		{size, 257 + 8*(size-1), php.LimitSteps, size, size},
		{size + 1, 257 + 8*(size-1), php.LimitMemory, 257 + 8*(size-1), 8 * size},
	} {
		vm := php.New(php.WithLimits(php.Limits{MaxSteps: tc.steps, MaxMemory: tc.mem}), php.WithFS(moduleOpen(func(name string) (fs.File, error) {
			f, e := files.Open(name)
			return sizedModule{&sourceFile{f, func([]byte) (int, error) { t.Fatal("preflight read the body"); return 0, nil }, f.Close}, size}, e
		})))
		_, e := vm.RunFile(ctx, "x")
		if got := assertLimit(t, e, tc.kind, tc.cap, false); got.Requested != tc.want {
			t.Fatal(got)
		}
	}
}

func TestVirtualFSNestedLimits(t *testing.T) {
	body := strings.Repeat(" ", 4096) + "return 123;"
	files := fstest.MapFS{"child.php": {Data: []byte(body)}}
	for _, op := range []string{"include", "require", "include_once", "require_once"} {
		p, err := php.Compile("try{return " + op + " 'child.php';}catch(Throwable $e){return 42;}")
		must(t, err)
		for _, test := range []struct {
			l              php.Limits
			kind           php.LimitKind
			cap, requested int64
		}{
			{php.Limits{MaxSteps: 128}, php.LimitSteps, 128, int64(len(body))},
			{php.Limits{MaxMemory: 8192}, php.LimitMemory, 8192, 8 * int64(len(body))},
		} {
			t.Run(op+"/"+string(test.kind), func(t *testing.T) {
				vm := php.New(php.WithFS(files))
				v, e := vm.Run(limitedContext(t, ctx, test.l), p)
				d := assertLimit(t, e, test.kind, test.cap, false)
				if v != php.Null() || d.Requested != test.requested {
					t.Fatal(v, d)
				}
				last, e := vm.LastError()
				must(t, e)
				assertLimit(t, last, test.kind, test.cap, false)
				v, e = vm.Run(ctx, p)
				want(t, v, e, php.Int(123))
			})
		}
	}
}

func TestVirtualFSBudgetPool(t *testing.T) {
	files := fstest.MapFS{"x": {Data: []byte("return 123456;")}}
	p, err := pool.New(pool.Config{Size: 1, Entry: "x", FS: files})
	must(t, err)
	for _, test := range []struct {
		l    php.Limits
		kind php.LimitKind
		cap  int64
	}{
		{php.Limits{MaxSteps: 5}, php.LimitSteps, 5},
		{php.Limits{MaxMemory: 300}, php.LimitMemory, 300},
	} {
		rep, e := p.Run(limitedContext(t, ctx, test.l), php.Null(), func(php.Value) error {
			t.Fatal("reader called on rejected file")
			return nil
		})
		assertLimit(t, e, test.kind, test.cap, false)
		assertLimit(t, rep.LastError, test.kind, test.cap, false)
		if rep.Stats.ModulesLoaded != 0 || rep.Slot != 1 {
			t.Fatal(rep)
		}
		var got php.Value
		again, e := p.Run(ctx, php.Null(), func(v php.Value) error { got = v; return nil })
		want(t, got, e, php.Int(123456))
		if again.LastError != nil || again.Slot != rep.Slot {
			t.Fatal(again)
		}
	}
	if s := p.Stats(); s.Idle != 1 || s.Completed != 2 || s.Failed != 2 {
		t.Fatal(s)
	}
}

func TestVirtualFSPreflightBoundaries(t *testing.T) {
	const body = "return 123456;"
	for _, l := range []php.Limits{{MaxSteps: 1 + int64(len(body))}, {MaxMemory: 257 + 8*int64(len(body))}} {
		reads := 0
		files := fstest.MapFS{"x": {Data: []byte(body)}}
		fsys := moduleOpen(func(name string) (fs.File, error) {
			f, e := files.Open(name)
			return &sourceFile{f, func(b []byte) (int, error) { reads++; return f.Read(b) }, f.Close}, e
		})
		vm := php.New(php.WithFS(fsys))
		// The read fits exactly. Execution can still exceed its own
		// allowance, but compilation should have populated the cache.
		_, e := vm.RunFile(limitedContext(t, ctx, l), "x")
		if !errors.Is(e, php.ErrLimit) || reads == 0 {
			t.Fatal(l, e, reads)
		}
		previous := reads
		v, e := vm.RunFile(ctx, "x")
		want(t, v, e, php.Int(123456))
		if reads != previous {
			t.Fatal("re-read a successfully compiled module")
		}
	}
}

func TestVirtualFSBudgets(t *testing.T) {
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
		var detail *php.LimitError
		if _, err := vm.RunFile(ctx, fmt.Sprint(test.count)); !errors.Is(err, php.ErrLimit) || errors.As(err, &detail) {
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
