package php_test

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	php "github.com/AliceSync/go-php"
)

type brokenClock struct {
	context.Context
	cause  error
	method string
}

func (c brokenClock) Deadline() (time.Time, bool) {
	if c.method == "Deadline" {
		panic(c.cause)
	}
	return time.Time{}, false
}
func (c brokenClock) Err() error {
	if c.method == "Err" {
		panic(c.cause)
	}
	return nil
}

type shortListing int

func (w shortListing) Write([]byte) (int, error) { return int(w), nil }

type failedListing struct{ cause error }

func (w failedListing) Write(p []byte) (int, error) { panic(w.cause) }

func expectContained(t *testing.T, cause error, fn func() error) {
	t.Helper()
	defer func() {
		if recover() != nil {
			t.Error("panic escaped host boundary")
		}
	}()
	err := fn()
	if !errors.Is(err, php.ErrAborted) || !errors.Is(err, php.ErrHostPanic) || !errors.Is(err, cause) || strings.Contains(err.Error(), cause.Error()) {
		t.Errorf("wanted redacted abort with host cause, got %v", err)
	}
}
func TestHostContextBoundaries(t *testing.T) {
	cause := errors.New("private upstream context")
	files := map[string]string{"main.php": "return 42;"}
	m, e := php.CompileModules(files)
	must(t, e)
	p, e := php.Compile(files["main.php"])
	must(t, e)
	image, e := p.MarshalBinary()
	must(t, e)
	vm := php.New()
	for _, method := range []string{"Err", "Deadline"} {
		c := brokenClock{context.Background(), cause, method}
		for name, fn := range map[string]func() error{
			"Compile":     func() error { _, err := php.CompileContext(c, "return 1;"); return err },
			"Project":     func() error { _, err := php.CompileProject(c, fstest.MapFS{}); return err },
			"Prepare":     func() error { _, err := m.Prepare(c); return err },
			"Analyze":     func() error { _, err := m.Analyze(c); return err },
			"Run":         func() error { _, err := vm.Run(c, p); return err },
			"Load":        func() error { _, err := php.LoadProgramContext(c, image); return err },
			"OpenProgram": func() error { _, err := php.OpenProgramContext(c, nil, nil, nil); return err },
			"OpenModules": func() error { _, err := php.OpenModulesContext(c, nil, nil, nil); return err },
		} {
			t.Run(name+"/"+method, func(t *testing.T) { expectContained(t, cause, fn) })
		}
	}
	v, e := vm.Run(nil, p)
	want(t, v, e, php.Int(42))
}
func TestListingFailure(t *testing.T) {
	cause := errors.New("private listing path")
	p, e := php.Compile("return 1;")
	must(t, e)
	m, e := php.CompileModules(map[string]string{"entry.php": "return 1;"})
	must(t, e)
	for _, f := range []func(io.Writer) error{p.Disassemble, m.Disassemble} {
		expectContained(t, cause, func() error { return f(failedListing{cause}) })
		for _, n := range []shortListing{0, -1, 10000} {
			if err := f(n); !errors.Is(err, io.ErrShortWrite) {
				t.Fatalf("invalid write count %d: %v", n, err)
			}
		}
	}
}

// Force context's cancellation fallback, which consults parent.Err and
// context.Cause on a separate goroutine. No standard cancelCtx is exposed.
type lateFault struct {
	context.Context
	done   chan struct{}
	method string
	cause  error
}

func (c *lateFault) Done() <-chan struct{} { return c.done }
func (c *lateFault) Err() error {
	select {
	case <-c.done:
		switch c.method {
		case "Err":
			panic(c.cause)
		case "nil":
			return nil
		}
		return context.Canceled
	default:
		return nil
	}
}
func (c *lateFault) Value(k any) any {
	select {
	case <-c.done:
		if c.method == "Value" {
			panic(c.cause)
		}
	default:
	}
	return c.Context.Value(k)
}

func TestContextAsyncParentFault(t *testing.T) {
	cause := errors.New("private cancellation error")
	for _, method := range []string{"Err", "Value", "nil"} {
		check := func(t *testing.T, run func() error) {
			t.Helper()
			if method == "nil" {
				if err := run(); !errors.Is(err, context.Canceled) {
					t.Fatalf("invalid parent: %v", err)
				}
				return
			}
			expectContained(t, cause, run)
		}
		t.Run("request/"+method, func(t *testing.T) {
			c := &lateFault{context.Background(), make(chan struct{}), method, cause}
			req, err := php.NewRequest(c, php.RequestLimits{})
			must(t, err)
			defer req.Close()
			close(c.done)
			select {
			case <-req.Context().Done():
				check(t, req.Context().Err)
			case <-time.After(3 * time.Second):
				t.Fatal("request missed cancellation")
			}
			check(t, func() error { _, err := php.New().Eval(req.Context(), "return 1;"); return err })
			if req.Stats().Executions != 0 {
				t.Fatal("admitted a canceled request")
			}
		})
		t.Run("timeout/"+method, func(t *testing.T) {
			c := &lateFault{context.Background(), make(chan struct{}), method, cause}
			vm := php.New(php.WithTimeout(time.Minute))
			must(t, vm.Bind("waitForCancel", func(ctx context.Context) {
				close(c.done)
				select {
				case <-ctx.Done():
				case <-time.After(3 * time.Second):
					t.Fatal("callback missed cancellation")
				}
			}))
			check(t, func() error {
				_, err := vm.Eval(c, "try { waitForCancel(); } catch(Throwable $e) { return 0; }")
				return err
			})
			v, err := vm.Eval(nil, "return 42;")
			want(t, v, err, php.Int(42))
		})
	}
}

type loopingError struct{ calls int }

func (*loopingError) Error() string { panic("formatted private error") }
func (c *loopingError) Unwrap() error {
	c.calls++
	if c.calls > 300 {
		panic("error traversal did not stop")
	}
	return c
}

type panicIs struct{ cause error }

func (p panicIs) Error() string { panic("formatted private error") }
func (p panicIs) Is(error) bool { panic(p.cause) }

type hostErrorFS struct{ err error }

func (s hostErrorFS) Open(string) (fs.File, error) { return nil, s.err }

func TestHostErrorTreeBoundaries(t *testing.T) {
	const src = "try { risk(); } catch(Throwable $e) { return 1; } finally { $side=1; }"
	cause := errors.New("private matching panic")
	for _, route := range []string{"call", "injection", "writer", "module"} {
		t.Run(route, func(t *testing.T) {
			run := func(e error) error {
				code := src
				vm := php.New(php.WithFS(hostErrorFS{e}), php.WithOutput(throwWriter(func([]byte) (int, error) { return 0, e })))
				must(t, vm.Bind("risk", func() error {
					if route == "injection" {
						return vm.InjectError(e)
					}
					return e
				}))
				switch route {
				case "writer":
					code = strings.Replace(src, "risk()", "echo 'x'", 1)
				case "module":
					code = strings.Replace(src, "risk()", "include 'x.php'", 1)
				}
				v, err := vm.Eval(nil, code)
				if _, ok := vm.Get("side"); ok || !v.IsNull() {
					t.Fatal("hard stop was caught", err)
				}
				v2, e2 := vm.Eval(nil, "return 9;")
				want(t, v2, e2, php.Int(9))
				return err
			}
			if err := run(&loopingError{}); !errors.Is(err, php.ErrInvalidHostError) || !errors.Is(err, php.ErrAborted) {
				t.Fatal(err)
			}
			expectContained(t, cause, func() error { return run(panicIs{cause}) })
			if err := run(errors.Join(fs.ErrNotExist, &php.Error{Kind: "Exception"}, &php.Error{Kind: "InternalError"})); !errors.Is(err, php.ErrorKind("InternalError")) {
				t.Fatal(err)
			}
		})
	}
}
