package php_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"strings"
	"testing"
	"testing/fstest"

	php "github.com/AliceSync/go-php"
)

func TestThrowableDetails(t *testing.T) {
	const source = `<?php
class DomainFailure extends RuntimeException {
    function __construct($previous) {parent::__construct("domain",41,$previous);}
}
class Service {
    static function run() {
        $first=new TypeError("invalid",17);
        $problem=new DomainFailure($first);
        try { throw $problem; }
        catch(Exception $e) {
            $trace=$e->getTrace();
            if ($e!==$problem || $e->getPrevious()!==$first || $e->getPrevious()->getPrevious()!==null ||
                $e->getCode()!==41 || $e->getFile()!=="details.php" || $e->getLine()!==8 ||
                $trace[0]['function']!=="run" || $trace[0]['class']!=="Service" || $trace[0]['type']!=="::" ||
                $trace[0]['file']!=="details.php" || $e->getTraceAsString()==="") return 1;
            throw $e;
        }
    }
}
return Service::run();`
	p, err := php.CompileFile("details.php", source)
	must(t, err)
	for _, fast := range []bool{false, true} {
		vm := php.New(php.WithOptimizations(fast))
		v, err := vm.Run(ctx, p)
		var pe *php.Error
		if !errors.As(err, &pe) || !pe.Catchable() || pe.File != "details.php" || pe.Line != 8 || pe.Code != 41 || pe.Message != "domain" ||
			!errors.Is(err, php.ErrorKind("DomainFailure")) || !errors.Is(err, php.ErrorKind("TypeError")) || errors.Is(err, php.ErrorKind("Exception")) {
			t.Fatal(v, err)
		}
		if pe.Previous == nil || pe.Previous.Code != 17 || pe.Previous.Line != 7 || pe.Previous.Message != "invalid" ||
			len(pe.Trace) != 1 || pe.Trace[0].Line != strings.Count(source, "\n")+1 || pe.Trace[0].Class != "Service" {
			t.Fatal(pe.Previous, pe.Trace)
		}
		must(t, vm.ResetForReuse())
		v, err = vm.Eval(ctx, `$e=new Exception('a'); $e2=new Error(previous:$e,code:99,message:'b');
try {new Error("bad",1,2);}catch(TypeError $bad){return [$e2->getPrevious(),$e2->getCode(),$e2->getMessage()]===[$e,99,'b'];}`)
		want(t, v, err, php.Bool(true))
	}
}

func TestThrowableParseAndFileFailures(t *testing.T) {
	secret := &fs.PathError{Op: "open", Path: "host/private", Err: fs.ErrPermission}
	files := fstest.MapFS{"bad.php": {Data: []byte("<?php\n$bad=;")}}
	vm := php.New(php.WithFS(moduleOpen(func(name string) (fs.File, error) {
		switch name {
		case "denied.php":
			return nil, secret
		case "halt.php":
			return nil, php.Abort(fs.ErrNotExist)
		case "panic.php":
			panic(secret)
		}
		return files.Open(name)
	})))
	v, err := vm.Eval(ctx, `$done=0;
try {require 'bad.php';} catch(CompileError $e) {
    if ($e instanceof ParseError && $e instanceof Error && $e->getFile()==='bad.php' && $e->getLine()===2) $done+=1;
} finally { $done+=2; }
try {include 'denied.php';} catch(RuntimeException $e) {
    if ($e instanceof HostError && $e->getMessage()==='virtual module read failed') $done+=4;
} finally { $done+=8; }
return $done;`)
	want(t, v, err, php.Int(15))
	_, err = vm.Eval(ctx, `try {include 'denied.php';} catch(HostError $e) {throw $e;}`)
	var path *fs.PathError
	if !errors.As(err, &path) || path != secret || strings.Contains(err.Error(), "private") {
		t.Fatal(err)
	}
	for _, name := range []string{"panic.php", "halt.php"} {
		_, err = vm.Eval(ctx, `try {include '`+name+`';}catch(Throwable $e){return 1;}finally{return 2;}`)
		if !errors.Is(err, php.ErrAborted) || !errors.Is(err, php.ErrorKind("HostError")) {
			t.Fatal(name, err)
		}
	}
}

type throwWriter func([]byte) (int, error)

func (w throwWriter) Write(b []byte) (int, error) { return w(b) }

func TestThrowableHostAndOutput(t *testing.T) {
	private := errors.New("host/private")
	for _, fast := range []bool{false, true} {
		vm := php.New(php.WithOptimizations(fast), php.WithOutput(throwWriter(func([]byte) (int, error) { return 0, private })))
		must(t, vm.Bind("bad_host", func() error { return private }))
		v, err := vm.Eval(ctx, `$done=0;
try {bad_host();} catch(RuntimeException $e) {
    if ($e instanceof HostError && $e->getMessage()==='Go callback failed') $done+=1;
} finally { $done+=2; }
try {echo 5;} catch(OutputError $e) {
    if ($e instanceof RuntimeException && $e->getMessage()==='output write failed') $done+=4;
} finally { $done+=8; }
function events() {
    try {bad_host();} catch(HostError $e) {yield 16;} finally {yield 32;}
    try {echo 7;} catch(OutputError $e) {yield 64;} finally {yield 128;}
}
foreach(events() as $event) $done+=$event;
return $done;`)
		want(t, v, err, php.Int(255))
		for kind, statement := range map[string]string{"HostError": "bad_host();", "OutputError": "echo 123;"} {
			_, err := vm.Eval(ctx, `try {`+statement+`} catch(Throwable $e) {throw $e;}`)
			var pe *php.Error
			if !errors.As(err, &pe) || !pe.Catchable() || !errors.Is(err, private) || !errors.Is(err, php.ErrorKind(kind)) || strings.Contains(err.Error(), "private") {
				t.Fatal(err)
			}
		}
	}
	vm := php.New(php.WithOutput(throwWriter(func([]byte) (int, error) { return 0, nil })))
	_, err := vm.Eval(ctx, `try{echo 1;}catch(OutputError $e){throw $e;}`)
	if !errors.Is(err, io.ErrShortWrite) {
		t.Fatal(err)
	}
	vm = php.New(php.WithOutput(throwWriter(func([]byte) (int, error) { panic(private) })))
	_, err = vm.Eval(ctx, `try{echo 1;}catch(Throwable $e){return 1;}finally{return 2;}`)
	if !errors.Is(err, php.ErrAborted) || !errors.Is(err, private) || !errors.Is(err, php.ErrorKind("OutputError")) {
		t.Fatal(err)
	}
}

func TestThrowableCallbackIdentity(t *testing.T) {
	vm := php.New()
	private := errors.New("host/private")
	must(t, vm.Bind("broken", func() error { return private }))
	var saved error
	must(t, vm.Register("relay", func(c *php.Call, a []php.Value) (php.Value, error) {
		v, err := c.Invoke(a[0])
		if err != nil {
			saved = err
			return php.Null(), fmt.Errorf("wrapped: %w", err)
		}
		return v, nil
	}))
	v, err := vm.Eval(ctx, `$e=new RuntimeException("secret",19);
try {relay(function() use ($e) {throw $e;});}catch(RuntimeException $caught){return $caught===$e;}`)
	want(t, v, err, php.Bool(true))
	foreign := saved
	_, err = vm.Eval(ctx, `try {relay(function() {try {broken();}catch(Throwable $e){throw $e;}});}
catch(HostError $e) {throw new Exception("outer",42,$e);}`)
	var pe *php.Error
	if !errors.As(err, &pe) || pe.Previous == nil || pe.Previous.Kind != "HostError" || pe.Code != 42 || !errors.Is(err, private) || strings.Contains(err.Error(), "private") {
		t.Fatal(err)
	}
	must(t, vm.ResetForReuse())
	for _, fresh := range []*php.VM{vm, php.New()} {
		must(t, fresh.Bind("old", func() error { return foreign }))
		v, err := fresh.Eval(ctx, `try {old();}catch(HostError $e){return $e->getMessage();}`)
		want(t, v, err, php.String("Go callback failed"))
	}
}

func TestThrowableAbort(t *testing.T) {
	private := errors.New("host/private")
	for _, tc := range []struct {
		cause  error
		target error
		kind   string
	}{
		{php.Abort(private), private, "HostError"},
		{php.Abort(nil), php.ErrAborted, "HostError"},
		{fmt.Errorf("nested: %w", php.ErrLimit), php.ErrLimit, "LimitError"},
		{context.Canceled, context.Canceled, "Cancelled"},
		{context.DeadlineExceeded, context.DeadlineExceeded, "Cancelled"},
		{nil, private, "HostError"},
	} {
		for _, body := range []string{
			`try{hard_stop();}catch(Throwable $e){return 1;}finally{return 2;}`,
			`function g(){try{yield 1;hard_stop();}catch(Throwable $e){yield 2;}finally{yield 3;}}foreach(g() as $v){}`,
			`try{swallow();}catch(Throwable $e){return 1;}finally{return 2;}`,
		} {
			vm := php.New()
			must(t, vm.Bind("hard_stop", func() error {
				if tc.cause == nil {
					panic(private)
				}
				return tc.cause
			}))
			must(t, vm.Bind("swallow", func(c *php.Call) { _, _ = c.Call("hard_stop") }))
			_, err := vm.Eval(ctx, body)
			var pe *php.Error
			if !errors.As(err, &pe) || pe.Catchable() || pe.Kind != tc.kind || !errors.Is(err, tc.target) || strings.Contains(err.Error(), "private") {
				t.Fatal(tc.kind, body, err)
			}
		}
	}
}

func TestThrowableFinallyPrevious(t *testing.T) {
	for _, src := range []string{
		`try {throw new Exception("first");} finally {throw new Exception("last");}`,
		`function gen(){try {throw new Exception("first");} finally {yield 1;throw new Exception("last");}}foreach(gen() as $value){}`,
	} {
		_, err := php.New().Eval(ctx, src)
		var pe *php.Error
		if !errors.As(err, &pe) || pe.Message != "last" || pe.Previous == nil || pe.Previous.Message != "first" || pe.Previous.Previous != nil {
			t.Fatal(err)
		}
	}
}

func TestThrowableSnapshotIsolation(t *testing.T) {
	vm := php.New()
	must(t, vm.Register("bounce", func(c *php.Call, _ []php.Value) (php.Value, error) {
		v, err := c.Call("fail_here")
		var e *php.Error
		if !errors.As(err, &e) || len(e.Trace) == 0 {
			t.Fatal(err)
		}
		e.Message = "host/private"
		e.Trace[0].Function = "host/private"
		return v, fmt.Errorf("nested: %w", err)
	}))
	v, err := vm.Eval(ctx, `function fail_here() {return 1/0;}
try {bounce();}catch(DivisionByZeroError $e) {
    return $e->getMessage()!=='host/private' && $e->getTrace()[0]['function']==='fail_here';
}`)
	want(t, v, err, php.Bool(true))
	_, err = vm.Eval(ctx, `function chain($n) {
    if ($n>0) return chain($n-1);
    $e=null;
    for($i=0;$i<100;$i++) $e=new Exception('chain',$i,$e);
    throw $e;
} chain(64);`)
	var e *php.Error
	if !errors.As(err, &e) || len(e.Trace) != 32 {
		t.Fatal(err)
	}
	for i := 99; i >= 35; i-- {
		if e == nil || e.Code != int64(i) {
			t.Fatal(i, e)
		}
		e = e.Previous
	}
	if e != nil {
		t.Fatal("unbounded previous chain")
	}
}

func TestThrowableNestedBudget(t *testing.T) {
	vm := php.New(php.WithLimits(php.Limits{MaxMemory: 8192}))
	must(t, vm.Bind("repeat_failure", func(c *php.Call) {
		for i := 0; i < 64; i++ {
			_, _ = c.Call("unknown")
		}
	}))
	_, err := vm.Eval(ctx, `try {repeat_failure();}catch(Throwable $e){return 1;}finally{return 2;}`)
	if !errors.Is(err, php.ErrLimit) {
		t.Fatal(err)
	}
}
