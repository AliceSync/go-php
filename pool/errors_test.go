package pool_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"sync"
	"sync/atomic"
	"testing"

	php "github.com/AliceSync/go-php"
	"github.com/AliceSync/go-php/pool"
)

func TestPoolReportLastError(t *testing.T) {
	source := program(t, `
 function stopHere($id) {
    throw new RuntimeException('private diagnostic', $id, new Exception('inner', 12));
 }
 if($input === 0) return 0;
 if($input < 0) stopHere($input);
 try {stopHere($input);}
 catch(RuntimeException $e){return $e->getCode()+$e->getPrevious()->getCode();}
 `)
	for _, discard := range []bool{false, true} {
		var events []php.ErrorEvent
		p := newPool(t, pool.Config{Size: 1, DiscardBuffers: discard, Program: source, OnError: func(ctx context.Context, e php.ErrorEvent) {
			events = append(events, e)
			// Observer snapshots belong to their recipient. They cannot affect
			// the PHP exception, the returned error, or the report.
			if e.Error == nil || e.Error.Previous == nil || len(e.Error.Trace) == 0 || len(e.Error.Previous.Trace) == 0 {
				t.Errorf("incomplete event: %+v", e.Error)
				return
			}
			e.Error.Code = 99
			e.Error.Previous.Code = 98
			e.Error.Trace[0].Function = "changed"
			e.Error.Previous.Trace[0].Function = "changed"
		}})
		var got php.Value
		caught, err := p.Run(nil, php.Int(5), func(v php.Value) error { got = v; return nil })
		if err != nil || got != php.Int(17) || len(events) != 1 || !events[0].Caught {
			t.Fatal(got, err, events)
		}
		check := func(e *php.Error, id int64) {
			t.Helper()
			if e == nil || e.Kind != "RuntimeException" || e.Code != id || e.Previous == nil || e.Previous.Code != 12 ||
				len(e.Trace) == 0 || e.Trace[0].Function != "stopHere" || len(e.Previous.Trace) == 0 || e.Previous.Trace[0].Function != "stopHere" {
				t.Fatalf("wrong snapshot for %d: %+v", id, e)
			}
		}
		check(caught.LastError, 5)
		data, err := json.Marshal(caught)
		if err != nil || bytes.Contains(data, []byte("private diagnostic")) || bytes.Contains(data, []byte("LastError")) {
			t.Fatal(string(data), err)
		}
		clean, err := p.Run(nil, php.Int(0), nil)
		if err != nil || clean.LastError != nil || len(events) != 1 {
			t.Fatal(clean, err, events)
		}
		failed, err := p.Run(nil, php.Int(-1), nil)
		var unhandled *php.Error
		if !errors.As(err, &unhandled) || len(events) != 2 || events[1].Caught {
			t.Fatal(err, events)
		}
		check(unhandled, -1)
		check(failed.LastError, -1)
		unhandled.Code = 20
		unhandled.Previous.Code = 21
		unhandled.Trace[0].Function = "changed"
		unhandled.Previous.Trace[0].Function = "changed"
		check(failed.LastError, -1)
		rebuilt, err := p.Run(nil, php.Int(6), nil)
		if err != nil || len(events) != 3 || !events[2].Caught {
			t.Fatal(err, events)
		}
		check(rebuilt.LastError, 6)
		check(caught.LastError, 5)
		if s := p.Stats(); s.Completed != 3 || s.Failed != 1 || s.Rebuilt != 1 || s.Idle != 1 {
			t.Fatal(s)
		}
	}
}

func TestPoolEntryWithoutObserver(t *testing.T) {
	modules, err := php.CompileModules(map[string]string{"main.php": `
 if($input) {
    try {throw new Exception('first');} catch (Exception) {}
    try {throw new LogicException('second');} catch (Throwable) {}
 }
 return 42;`})
	if err != nil {
		t.Fatal(err)
	}
	p := newPool(t, pool.Config{Size: 1, Modules: modules, Entry: "main.php"})
	r, err := p.Run(nil, php.Bool(true), nil)
	if err != nil || r.LastError == nil || r.LastError.Message != "second" || r.LastError.File != "main.php" {
		t.Fatal(r, err)
	}
	// A result decoder failure is a Go-side error, not a VM error.
	decoder := errors.New("unexpected response")
	r, err = p.Run(nil, php.Bool(false), func(php.Value) error { return decoder })
	if !errors.Is(err, decoder) || r.LastError != nil {
		t.Fatal(r, err)
	}
}

func TestPoolObserverConcurrent(t *testing.T) {
	const workers = 12
	const rounds = 36
	var calls atomic.Int64
	p := newPool(t, pool.Config{Size: 4, MaxWaiting: workers, Program: program(t, `
   if($input%2===0)return $input;
   try{throw new Exception('id', $input);}catch(Exception $e){return $e->getCode();}
 `), OnError: func(ctx context.Context, e php.ErrorEvent) {
		if !e.Caught || e.Error == nil || ctx.Value(requestID{}) != e.Error.Code {
			t.Errorf("wrong event %v %v", ctx.Value(requestID{}), e)
		}
		calls.Add(1)
	}})
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			for j := 0; j < rounds; j++ {
				id := int64(worker*rounds + j)
				ctx := context.WithValue(context.Background(), requestID{}, id)
				var got php.Value
				r, err := p.Run(ctx, php.Int(id), func(v php.Value) error { got = v; return nil })
				if err != nil || got != php.Int(id) || (r.LastError == nil) != (id%2 == 0) || r.LastError != nil && r.LastError.Code != id {
					t.Errorf("request %d: %v %v %v", id, r.LastError, err, got)
					return
				}
			}
		}(i)
	}
	wg.Wait()
	if n := calls.Load(); n != workers*rounds/2 {
		t.Fatal(n)
	}
}

func TestPoolObserverPanic(t *testing.T) {
	cause := errors.New("private reason")
	var events int
	p := newPool(t, pool.Config{Size: 1, Program: program(t, `try {bad();} catch(Throwable $e){ return 71; }`),
		Bind: func(vm *php.VM) error { return vm.Bind("bad", func() error { return cause }) },
		OnError: func(context.Context, php.ErrorEvent) {
			events++
			if events == 1 {
				panic("private observer detail")
			}
		}})
	r, err := p.Run(nil, php.Null(), func(php.Value) error { t.Error("read called after observer panic"); return nil })
	if !errors.Is(err, php.ErrAborted) || !errors.Is(err, cause) || r.LastError == nil || r.LastError.Catchable() || events != 1 {
		t.Fatal(err, r.LastError, events)
	}
	r, err = p.Run(nil, php.Null(), nil)
	if err != nil || r.LastError == nil || !errors.Is(r.LastError, cause) || events != 2 || p.Stats().Rebuilt != 1 {
		t.Fatal(err, r.LastError, events, p.Stats())
	}
}
