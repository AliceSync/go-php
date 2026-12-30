package pool_test

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	php "github.com/AliceSync/go-php"
	"github.com/AliceSync/go-php/pool"
)

func TestPoolSessionReuse(t *testing.T) {
	const src = `
        if (isset($seen)) throw new Exception('dirty');
        $seen=$input;
        class Counter{
            function __construct(public int $n){}
            function add(int $x):int{return $this->n+=$x;}
        }
        return new Counter($input);
    `
	mods, err := php.CompileModules(map[string]string{"app.php": src})
	if err != nil {
		t.Fatal(err)
	}
	for _, discard := range []bool{true, false} {
		for _, cfg := range []pool.Config{{Program: program(t, src)}, {Entry: "app.php", Modules: mods}} {
			cfg.Size = 1
			cfg.DiscardBuffers = discard
			p := newPool(t, cfg)
			if r, e := p.RunSession(nil, php.Null(), nil); !errors.Is(e, php.ErrNilSession) || r.Slot != 0 {
				t.Fatal(r, e)
			}
			var old php.Value
			var token *php.Call
			var base php.Stats
			for i := range 32 {
				c, h := php.WithExecution(nil)
				r, err := p.RunSession(c, php.Int(int64(i)), func(call *php.Call, obj php.Value) error {
					if token != nil {
						if token.Context() != nil {
							return errors.New("previous call retained control")
						}
						if _, e := call.CallMethod(old, "add", php.Int(1)); !errors.Is(e, php.ErrorKind("TypeError")) {
							return fmt.Errorf("old object: %v", e)
						}
					}
					for n := 1; n <= 3; n++ {
						v, e := call.CallMethod(obj, "add", php.Int(1))
						if e != nil || v != php.Int(int64(i+n)) {
							return fmt.Errorf("add: %v %v", v, e)
						}
					}
					token, old = call, obj
					return nil
				})
				if err != nil || r.Slot != 1 || r.LastError != nil || r.Stats.PeakDepth < 2 || r.Stats.Steps == 0 {
					t.Fatal(r, err)
				}
				if i == 1 {
					base = r.Stats
				}
				if i > 1 && r.Stats != base {
					t.Fatalf("inconsistent accounting: %+v vs %+v", base, r.Stats)
				}
				if token.Context() != nil || !errors.Is(h.InjectError(errors.New("stale")), php.ErrNotRunning) {
					t.Fatal("retained access")
				}
			}
			if s := p.Stats(); s.Idle != 1 || s.Completed != 32 || s.Failed+s.Rebuilt != 0 {
				t.Fatal(s)
			}
		}
	}
}

func TestPoolSessionFailureAndCancellation(t *testing.T) {
	cause := errors.New("stop")
	p := newPool(t, pool.Config{Size: 1, Program: program(t, `$dirty=false; function failNow(){throw new LogicException("failed",7);} return true;`)})
	for _, tc := range []struct {
		mode string
		want error
	}{
		{"failure", php.ErrorKind("LogicException")}, {"panic", php.ErrAborted}, {"abort", php.ErrAborted}, {"cancel", context.Canceled},
	} {
		req, e := php.NewRequest(nil, php.RequestLimits{MaxExecutions: 1})
		if e != nil {
			t.Fatal(e)
		}
		c, h := php.WithExecution(req.Context())
		r, e := p.RunSession(c, php.Null(), func(call *php.Call, _ php.Value) error {
			switch tc.mode {
			case "failure":
				_, err := call.Call("failNow")
				return err
			case "panic":
				panic(cause)
			case "abort":
				if err := h.InjectError(php.Abort(cause)); err != nil {
					return err
				}
				_, _ = call.Call("failNow")
			case "cancel":
				req.Close()
			}
			return nil
		})
		req.Close()
		if !errors.Is(e, tc.want) || r.LastError == nil || !errors.Is(r.LastError, tc.want) || req.Stats().Executions != 1 {
			t.Fatal(tc.mode, e, r, req.Stats())
		}
		if _, e = p.Run(nil, php.Null(), nil); e != nil {
			t.Fatal(e)
		}
	}
	if s := p.Stats(); s.Failed != 4 || s.Rebuilt != 4 || s.Completed != 4 || s.Idle != 1 {
		t.Fatal(s)
	}
}

func TestDeploymentSessionPin(t *testing.T) {
	var d pool.Deployments
	config := func(n int) pool.Config {
		return pool.Config{Size: 2, Program: program(t, fmt.Sprintf(`function rate(){return %d;} return $input;`, n))}
	}
	assertRate := func(rate int64) php.SessionFunc {
		return func(c *php.Call, v php.Value) error {
			if v != php.Int(3) {
				return fmt.Errorf("input: %v", v)
			}
			got, err := c.Call("rate")
			if err != nil || got != php.Int(rate) {
				return fmt.Errorf("got %v %v, want %d", got, err, rate)
			}
			return nil
		}
	}
	probe := func(rate int64) pool.Probe { return pool.Probe{Input: php.Int(3), Session: assertRate(rate)} }
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	both := probe(1)
	both.Check = func(php.Value) error { return nil }
	if e := d.Publish(ctx, 1, config(1), both); e == nil {
		t.Fatal("ambiguous probe")
	}
	if e := d.Publish(ctx, 1, config(1), probe(1)); e != nil {
		t.Fatal(e)
	}
	if e := d.Publish(ctx, 2, config(2), probe(999)); e == nil {
		t.Fatal("failed probe published")
	}
	if v, s := d.Stats(); v.Number != 1 || s.Completed != 0 || s.Idle != 2 {
		t.Fatal(v, s)
	}
	entered, resume := make(chan struct{}), make(chan struct{})
	done := make(chan error, 1)
	go func() {
		ver, _, e := d.RunSession(ctx, php.Int(3), func(c *php.Call, v php.Value) error {
			close(entered)
			if err := assertRate(1)(c, v); err != nil {
				return err
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-resume:
			}
			return assertRate(1)(c, v)
		})
		if ver.Number != 1 {
			e = fmt.Errorf("changed session version: %v", ver)
		}
		done <- e
	}()
	select {
	case <-entered:
	case e := <-done:
		t.Fatal(e)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if e := d.Publish(ctx, 2, config(2), probe(2)); e != nil {
		t.Fatal(e)
	}
	if ver, _, e := d.RunSession(ctx, php.Int(3), assertRate(2)); e != nil || ver.Number != 2 {
		t.Fatal(ver, e)
	}
	if e := d.Publish(ctx, 3, config(3), probe(3)); !errors.Is(e, pool.ErrDraining) {
		t.Fatal(e)
	}
	close(resume)
	if e := <-done; e != nil {
		t.Fatal(e)
	}
	if e := d.Rollback(ctx, 3, 1); e != nil {
		t.Fatal(e)
	}
	if ver, _, e := d.RunSession(ctx, php.Int(3), assertRate(1)); e != nil || ver.Number != 3 || ver.Source != 1 {
		t.Fatal(ver, e)
	}
}

func TestPoolSessionIsolation(t *testing.T) {
	const workers = 12
	p := newPool(t, pool.Config{Size: 4, MaxWaiting: workers, Program: program(t, `
        if (isset($id)) throw new Exception("dirty");
        $id=$input;
        function stream(){ global $id; yield $id; yield $id+1; }
        return stream();`)})
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	var wg sync.WaitGroup
	for w := range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range 100 {
				id := int64(w*100 + i)
				_, e := p.RunSession(ctx, php.Int(id), func(c *php.Call, g php.Value) error {
					for j := range 2 {
						_, v, ok, err := c.Next(g)
						if err != nil || !ok || v != php.Int(id+int64(j)) {
							return fmt.Errorf("%d %v %v", id, v, err)
						}
					}
					return c.CloseGenerator(g)
				})
				if e != nil {
					t.Error(e)
					return
				}
			}
		}()
	}
	wg.Wait()
	if s := p.Stats(); s.Idle != 4 || s.Completed != workers*100 || s.Failed+s.Rebuilt != 0 {
		t.Fatal(s)
	}
}
