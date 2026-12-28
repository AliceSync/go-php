package php

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestContextDeadlinePropagation(t *testing.T) {
	type requestKey struct{}
	for _, outerFirst := range []bool{false, true} {
		parent := context.WithValue(context.Background(), requestKey{}, 42)
		parent, cancel := context.WithTimeout(parent, time.Minute)
		timeout := 10 * time.Second
		if outerFirst {
			timeout = 2 * time.Minute
		}
		parentEnd, _ := parent.Deadline()
		vm := New(WithTimeout(timeout))
		var received, nested context.Context
		if err := vm.Bind("inner", func(ctx context.Context) int64 {
			nested = ctx
			return 1
		}); err != nil {
			t.Fatal(err)
		}
		if err := vm.Register("outer", func(c *Call, args []Value) (Value, error) {
			received = c.Context()
			if c.Context() != received || received.Value(requestKey{}) != 42 || received.Err() != nil {
				return Null(), errors.New("context was replaced or lost its value")
			}
			return c.Call("inner")
		}); err != nil {
			t.Fatal(err)
		}
		p, err := Compile("return outer();")
		if err != nil {
			t.Fatal(err)
		}
		start := time.Now()
		got, err := vm.Run(parent, p)
		end := time.Now()
		if err != nil || got != Int(1) || received == nil || received != nested {
			t.Fatal(got, err)
		}
		d, ok := received.Deadline()
		if !ok || outerFirst && !d.Equal(parentEnd) || !outerFirst && (d.Before(start.Add(timeout)) || d.After(end.Add(timeout))) {
			t.Fatal("unexpected deadline", d, parentEnd)
		}
		if received.Err() != context.Canceled || parent.Err() != nil {
			t.Fatal("completion must cancel only the child")
		}
		cancel()
	}
}

func TestContextDoneInCallback(t *testing.T) {
	vm := New(WithTimeout(30 * time.Millisecond))
	var observed error
	if err := vm.Bind("blocking", func(ctx context.Context) int64 {
		select {
		case <-ctx.Done():
			observed = ctx.Err()
		case <-time.After(3 * time.Second):
			observed = errors.New("missing timeout signal")
		}
		return 1
	}); err != nil {
		t.Fatal(err)
	}
	got, err := vm.Call(context.Background(), "blocking")
	if !errors.Is(err, context.DeadlineExceeded) || observed != context.DeadlineExceeded || !got.IsNull() {
		t.Fatal(got, observed, err)
	}
}

func TestDeadlineCheckpoints(t *testing.T) {
	p, err := Compile("return 42;")
	if err != nil {
		t.Fatal(err)
	}
	for _, ctx := range []context.Context{context.Background(), context.TODO()} {
		vm := New(WithTimeout(time.Second))
		if _, err := vm.execute(ctx, func(r *run) Value {
			if !r.mustPoll() || r.deadline.IsZero() || r.cancel != nil || r.ctx != ctx {
				t.Fatal("missing deadline or unexpected eager timer")
			}
			r.deadline = time.Now().Add(-time.Second)
			r.step(256)
			t.Fatal("ignored the deadline")
			return Null()
		}); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatal(err)
		}
		if got, err := vm.Run(ctx, p); err != nil || got != Int(42) {
			t.Fatal("timed out session leaked", got, err)
		}
	}
}

type noDeadline struct{ context.Context }

func (noDeadline) Deadline() (time.Time, bool) { return time.Unix(1, 0), false }

func TestOptionalContextDeadline(t *testing.T) {
	ctx := noDeadline{context.Background()}
	p, err := CompileContext(ctx, "return 42;")
	if err != nil {
		t.Fatal(err)
	}
	wire, err := p.MarshalBinary()
	if err != nil {
		t.Fatal(err)
	}
	p, err = LoadProgramContext(ctx, wire)
	if err != nil {
		t.Fatal(err)
	}
	for _, vm := range []*VM{New(), New(WithTimeout(time.Second))} {
		x, e := vm.Run(ctx, p)
		if e != nil || x != Int(42) {
			t.Fatal(x, e)
		}
	}
}

type expiredDeadline struct{ context.Context }

func (expiredDeadline) Deadline() (time.Time, bool) { return time.Time{}, true }

func TestExplicitZeroDeadline(t *testing.T) {
	ctx := expiredDeadline{context.Background()}
	p, e := Compile("return 42;")
	if e != nil {
		t.Fatal(e)
	}
	wire, e := p.MarshalBinary()
	if e != nil {
		t.Fatal(e)
	}
	if _, e = CompileContext(ctx, "return 42;"); !errors.Is(e, context.DeadlineExceeded) {
		t.Fatal(e)
	}
	if _, e = LoadProgramContext(ctx, wire); !errors.Is(e, context.DeadlineExceeded) {
		t.Fatal(e)
	}
	if _, e = New(WithTimeout(time.Minute)).Run(ctx, p); !errors.Is(e, context.DeadlineExceeded) {
		t.Fatal(e)
	}
}
