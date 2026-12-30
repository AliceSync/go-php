package requestctx

import (
	"context"
	"testing"
	"time"
)

type request struct{ ctx context.Context }

func (r *request) Context() context.Context { return r.ctx }

func TestDetachedAfterCancellation(t *testing.T) {
	type hostKey struct{}
	for _, expired := range []bool{true, false} {
		var req request
		parent := context.WithValue(context.Background(), Key{}, &req)
		deadline := time.Now().Add(time.Hour)
		want := context.Canceled
		if expired {
			deadline = time.Unix(1, 0)
			want = context.DeadlineExceeded
		}
		c, cancel := context.WithDeadline(parent, deadline)
		req.ctx = c
		cancel()
		detached := context.WithValue(context.WithoutCancel(c), hostKey{}, 42)
		guarded, release := Guard(detached)
		if release == nil {
			t.Fatal("missing cancellation guard")
		}
		if guarded.Err() != want || guarded.Value(hostKey{}) != 42 {
			t.Errorf("detached caller got %v and %v", guarded.Err(), guarded.Value(hostKey{}))
		}
		if next, cleanup := Guard(guarded); next != guarded || cleanup != nil {
			t.Error("nested guard registered another callback")
		}
		release()
		release()
	}
}

type badDeadline struct {
	context.Context
	done  chan struct{}
	stops int
}

func (c *badDeadline) Done() <-chan struct{}       { return c.done }
func (c *badDeadline) Deadline() (time.Time, bool) { panic("original") }
func (c *badDeadline) AfterFunc(func()) func() bool {
	return func() bool {
		c.stops++
		panic("cleanup")
	}
}

// A custom parent can fail after installing a cancellation hook. Cleanup
// must detach it exactly once without replacing the original failure.
func TestStopAfterDeadlineFailure(t *testing.T) {
	c := &badDeadline{Context: context.Background(), done: make(chan struct{})}
	defer func() {
		if failure := recover(); failure != "original" || c.stops != 1 {
			t.Fatalf("failure=%v stops=%d", failure, c.stops)
		}
	}()
	_, cancel := WithDeadline(c, time.Now().Add(time.Hour))
	cancel()
	t.Error("expected deadline to panic")
}
