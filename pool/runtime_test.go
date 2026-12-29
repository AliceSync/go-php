package pool_test

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"

	php "github.com/AliceSync/go-php"
	"github.com/AliceSync/go-php/pool"
)

func TestPoolRuntimeOptions(t *testing.T) {
	var hits, notices atomic.Int64
	prof := php.NewProfiler(16)
	cfg := pool.Config{
		Size: 1, Program: program(t, `
     function get($input) {
        if ($input) return 5;
        try { return $missing->x; }
        catch (RuntimeException $e) {return 10;}
     }
     return get($input);`),
		Profiler: prof,
		Debugger: &php.Debugger{Entry: true, Watch: []string{"input"},
			OnPause: func(c context.Context, event php.DebugEvent) php.DebugAction {
				if len(event.Variables) != 1 || event.Variables[0].Name != "input" || !event.Variables[0].Defined {
					t.Error(event)
				}
				hits.Add(1)
				return php.DebugContinue
			}},
		Diagnostics: &php.DiagnosticConfig{
			Promote: php.DiagnosticWarning, Categories: php.DiagnosticUndefinedVariable,
			Observe: func(_ context.Context, d php.Diagnostic) { notices.Add(1) },
		},
	}
	p := newPool(t, cfg)
	cfg.Debugger.Watch[0] = "secret"
	cfg.Diagnostics.Promote = 0
	for i := 0; i < 4; i++ {
		warn := i%2 == 0
		var val php.Value
		r, err := p.Run(nil, php.Bool(!warn), func(v php.Value) error { val = v; return nil })
		if err != nil {
			t.Fatal(err)
		}
		if warn {
			var d php.Diagnostic
			if !errors.As(r.LastError, &d) || d.Category != php.DiagnosticUndefinedVariable ||
				r.Diagnostics.Promoted != 1 || r.Diagnostics.Warnings != 1 || val.Int() != 10 {
				t.Fatal(r, val)
			}
		} else if r.Diagnostics != (php.DiagnosticStats{}) || r.LastError != nil || val.Int() != 5 {
			t.Fatal(r, val)
		}
	}
	if hits.Load() != 4 || notices.Load() != 2 || len(prof.Snapshot().Functions) != 2 {
		t.Fatal(hits.Load(), notices.Load(), prof.Snapshot())
	}
}

func TestPoolProfilerAndScopedInjection(t *testing.T) {
	c, h := php.WithExecution(context.Background())
	cause := errors.New("paused")
	prof := new(php.Profiler)
	p := newPool(t, pool.Config{Size: 1, Program: program(t, `return 1;`),
		Profiler: prof, Debugger: &php.Debugger{Entry: true, OnPause: func(context.Context, php.DebugEvent) php.DebugAction {
			if err := h.InjectError(cause); err != nil && !errors.Is(err, php.ErrNotRunning) {
				t.Error(err)
			}
			return php.DebugContinue
		}}})
	if r, e := p.Run(c, php.Null(), nil); !errors.Is(e, cause) || !errors.Is(r.LastError, cause) {
		t.Fatal(r, e)
	}
	if _, e := p.Run(nil, php.Null(), nil); e != nil {
		t.Fatal(e)
	}
	if prof.Snapshot().Functions[0].Calls != 2 {
		t.Fatal(prof.Snapshot())
	}
}
