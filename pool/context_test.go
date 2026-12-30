package pool_test

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"

	php "github.com/AliceSync/go-php"
	"github.com/AliceSync/go-php/pool"
)

// Probe each method separately, including the second Err check just after
// a slot becomes available, and the final check after reading the result.
type faultContext struct {
	context.Context
	cause error
	at    int32
	count atomic.Int32
}

func (c *faultContext) Err() error {
	if c.at > 0 && c.count.Add(1) == c.at {
		panic(c.cause)
	}
	return c.Context.Err()
}
func (c *faultContext) Value(key any) any {
	if c.at == 0 {
		panic(c.cause)
	}
	return c.Context.Value(key)
}
func (c *faultContext) Done() <-chan struct{} {
	if c.at == -1 {
		panic(c.cause)
	}
	return c.Context.Done()
}

func TestPoolContextFailures(t *testing.T) {
	cause := errors.New("host context failure")
	for _, at := range []int32{2, 0, 1, -1, -2} {
		p := newPool(t, pool.Config{Size: 1, MaxWaiting: 1, Program: program(t, "return 1;")})
		c := &faultContext{Context: context.Background(), cause: cause, at: at}
		check := func() {
			t.Helper()
			defer func() {
				if x := recover(); x != nil {
					t.Errorf("case %d escaped: %v", at, x)
				}
			}()
			r, err := p.Run(c, php.Null(), func(php.Value) error { c.at = c.count.Load() + 1; return nil })
			if !errors.Is(err, php.ErrAborted) || !errors.Is(err, cause) || (r.Slot != 0) != (at == -2) {
				t.Errorf("case %d: %+v: %v", at, r, err)
			}
		}
		if at == -1 {
			if _, err := p.Run(nil, php.Null(), func(php.Value) error { check(); return nil }); err != nil {
				t.Fatal(err)
			}
		} else {
			check()
		}
		if s := p.Stats(); s.Idle != 1 || s.Waiting != 0 {
			t.Fatalf("case %d: lost capacity: %+v", at, s)
		}
		if _, err := p.Run(nil, php.Null(), nil); err != nil {
			t.Fatal(err)
		}
		s := p.Stats()
		if at == -2 {
			if s.Failed != 1 || s.Rebuilt != 1 {
				t.Fatal(s)
			}
		} else if s.Failed != 0 || s.Rebuilt != 0 || s.Canceled != 1 {
			t.Fatal(at, s)
		}
	}
}

func TestDeploymentContextFailure(t *testing.T) {
	var d pool.Deployments
	cause := errors.New("host context failure")
	for _, publish := range []bool{true, false} {
		ctx := &faultContext{Context: context.Background(), cause: cause, at: 1}
		var err error
		if publish {
			err = d.Publish(ctx, 1, pool.Config{}, pool.Probe{})
		} else {
			err = d.Rollback(ctx, 2, 1)
		}
		if !errors.Is(err, php.ErrAborted) || !errors.Is(err, cause) {
			t.Fatal(err)
		}
	}
}
