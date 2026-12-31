package pool_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	php "github.com/AliceSync/go-php"
	"github.com/AliceSync/go-php/pool"
)

// Check the error chain without interpolating private panic text in reports.
func expectHostStop(t *testing.T, cause error, operation func() error) {
	t.Helper()
	defer func() {
		if recover() != nil {
			t.Error("host panic escaped pool")
		}
	}()
	err := operation()
	if !errors.Is(err, php.ErrAborted) || !errors.Is(err, php.ErrHostPanic) || !errors.Is(err, cause) || strings.Contains(err.Error(), cause.Error()) {
		t.Errorf("missing or public host failure: %v", err)
	}
}

func TestPoolHostBoundaries(t *testing.T) {
	cause := errors.New("internal credentials unavailable")
	cfg := pool.Config{Size: 1, Program: program(t, "return 42;")}
	t.Run("bind", func(t *testing.T) {
		c := cfg
		c.Bind = func(*php.VM) error { panic(cause) }
		expectHostStop(t, cause, func() error { _, e := pool.New(c); return e })
	})
	t.Run("read and rebuild", func(t *testing.T) {
		c := cfg
		n := 0
		c.Bind = func(*php.VM) error {
			n++
			if n == 2 {
				panic(cause)
			}
			return nil
		}
		p := newPool(t, c)
		expectHostStop(t, cause, func() error { _, e := p.Run(nil, php.Null(), func(v php.Value) error { panic(cause) }); return e })
		expectHostStop(t, cause, func() error { _, e := p.Run(nil, php.Null(), nil); return e })
		report, err := p.Run(nil, php.Null(), nil)
		s := p.Stats()
		if err != nil || report.LastError != nil || s.Completed != 1 || s.Failed != 2 || s.Idle != 1 || s.Rebuilt != 1 || n != 3 {
			t.Fatal(s, err)
		}
	})
	t.Run("deployment", func(t *testing.T) {
		d := new(pool.Deployments)
		ctx := context.Background()
		if err := d.Publish(ctx, 1, cfg, probeInt(42)); err != nil {
			t.Fatal(err)
		}
		expectHostStop(t, cause, func() error { return d.Publish(ctx, 2, cfg, pool.Probe{Check: func(php.Value) error { panic(cause) }}) })
		now, prior := d.Versions()
		if now.Number != 1 || prior.Number != 0 {
			t.Fatal(now, prior)
		}
		if err := d.Publish(ctx, 2, cfg, probeInt(42)); err != nil {
			t.Fatal(err)
		}
	})
}

type timerlessContext struct {
	context.Context
	end time.Time
}

func (c timerlessContext) Deadline() (time.Time, bool) { return c.end, true }

func TestQueueChecksAbsoluteDeadline(t *testing.T) {
	p := newPool(t, pool.Config{Size: 1, MaxWaiting: 1, Program: program(t, "return 1;")})
	check := func(ctx context.Context) error {
		report, err := p.Run(ctx, php.Null(), nil)
		if report.Slot != 0 || report.Execution != 0 {
			t.Errorf("expired caller admitted: %+v", report)
		}
		return err
	}
	if err := check(timerlessContext{context.Background(), time.Time{}}); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
	inUse, release, done := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	go func() {
		_, e := p.Run(nil, php.Null(), func(php.Value) error { close(inUse); <-release; return nil })
		done <- e
	}()
	<-inUse
	func() {
		defer close(release)
		ch := make(chan error, 1)
		go func() { ch <- check(timerlessContext{context.Background(), time.Now().Add(20 * time.Millisecond)}) }()
		select {
		case err := <-ch:
			if !errors.Is(err, context.DeadlineExceeded) {
				t.Error(err)
			}
		case <-time.After(3 * time.Second):
			t.Error("pool ignored absolute deadline")
		}
	}()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	s := p.Stats()
	if s.Waiting != 0 || s.Idle != 1 || s.Canceled != 2 || s.Completed != 1 {
		t.Fatal(s)
	}
}
