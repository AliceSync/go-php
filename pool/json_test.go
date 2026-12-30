package pool_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	php "github.com/AliceSync/go-php"
	"github.com/AliceSync/go-php/pool"
)

// Force all slots to hold a different JSON error at the same time, then
// check again through a PHP call before allowing the pool to reset them.
func TestPoolJSONState(t *testing.T) {
	prog := program(t, `
        if (json_last_error() !== JSON_ERROR_NONE) throw new LogicException("stale JSON state");
        if ($input === 1) json_validate('[]', 1);
        if ($input === 4) json_decode('{');
        if ($input === 5) json_encode("\xff");
        if ($input === 7) json_encode(NAN);
        return json_last_error();
    `)
	for _, discard := range []bool{false, true} {
		p := newPool(t, pool.Config{Program: prog, Size: 4, DiscardBuffers: discard})
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		for round := range 8 {
			ready, release, done := make(chan struct{}, 4), make(chan struct{}), make(chan error, 4)
			for _, code := range []int64{1, 4, 5, 7} {
				go func() {
					_, e := p.RunSession(ctx, php.Int(code), func(c *php.Call, v php.Value) error {
						ready <- struct{}{}
						select {
						case <-release:
						case <-ctx.Done():
							return ctx.Err()
						}
						if _, err := c.Call("json_decode", php.String("true"), php.Null(), php.Int(512), php.Int(1<<22)); err != nil {
							return err
						}
						got, err := c.Call("json_last_error")
						if err != nil || got != php.Int(code) || v != got {
							return fmt.Errorf("slot state %v -> %v, want %d (%v)", v, got, code, err)
						}
						return nil
					})
					done <- e
				}()
			}
			for range 4 {
				select {
				case <-ready:
				case err := <-done:
					cancel()
					t.Fatalf("round %d: entry failed: %v", round, err)
				case <-ctx.Done():
					cancel()
					t.Fatal(ctx.Err())
				}
			}
			close(release)
			for range 4 {
				if err := <-done; err != nil {
					cancel()
					t.Fatal(err)
				}
			}
		}
		cancel()
		if got := p.Stats(); got.Idle != 4 || got.Completed != 32 || got.Rebuilt+got.Failed != 0 {
			t.Fatal(got)
		}
	}
}
