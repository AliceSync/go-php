package hostfault

import (
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// Reading a saved exception can be a one-shot operation. A repeated read
// must show up as a lost match even if the caller recovers host panics.
type singleRead struct {
	reads atomic.Int32
	cause error
	fail  bool
}

func (*singleRead) Error() string { panic("private cause") }
func (e *singleRead) Unwrap() error {
	if e.reads.Add(1) != 1 || e.fail {
		panic("cause read failed")
	}
	return e.cause
}

type singleJoin struct {
	reads  atomic.Int32
	causes []error
	fail   bool
}

func (*singleJoin) Error() string { panic("private group") }
func (e *singleJoin) Unwrap() []error {
	if e.reads.Add(1) != 1 || e.fail {
		panic("group read failed")
	}
	return e.causes
}

func TestNestedPanicOrder(t *testing.T) {
	for _, order := range []string{"inner", "middle", "outer"} {
		t.Run(order, func(t *testing.T) {
			marker := errors.New("marker")
			left, right := &alias{marker: marker}, &alias{marker: errors.New("right")}
			leaf := &singleRead{cause: left}
			group := &singleJoin{causes: []error{leaf, right}}
			inner := Recovered(group)
			middle := Recovered(fmt.Errorf("relay: %w", inner))
			outer := Recovered(errors.Join(middle, inner))
			if group.reads.Load() != 0 || leaf.reads.Load() != 0 {
				t.Fatal("eager unwrap")
			}
			first := map[string]error{"inner": inner, "middle": middle, "outer": outer}[order]
			if !errors.Is(first, marker) {
				t.Fatal("first lookup lost the original cause")
			}
			for _, err := range []error{inner, middle, outer, Checked(errors.Join(outer, inner))} {
				var got *alias
				if !errors.Is(err, ErrPanic) || !errors.Is(err, ErrAborted) || errors.Is(err, ErrInvalid) ||
					!errors.Is(err, marker) || !errors.Is(err, right) || !errors.As(err, &got) || got != left {
					t.Error("lost cause or changed traversal order")
				}
			}
			if group.reads.Load() != 1 || leaf.reads.Load() != 1 {
				t.Fatalf("group=%d leaf=%d", group.reads.Load(), leaf.reads.Load())
			}
		})
	}
}

func TestConcurrentPanicQueries(t *testing.T) {
	marker := errors.New("marker")
	leaf := &singleRead{cause: marker}
	inner := Recovered(leaf)
	const n = 32
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		var err error = inner
		if i%2 == 0 {
			err = Recovered(errors.Join(inner, Recovered(inner)))
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			for range 8 {
				var got *singleRead
				if !errors.Is(err, marker) || !errors.As(err, &got) || got != leaf || errors.Is(err, ErrInvalid) {
					t.Error("concurrent lookup lost the original error")
					return
				}
			}
		}()
	}
	close(start)
	wg.Wait()
	if n := leaf.reads.Load(); n != 1 {
		t.Fatalf("Unwrap called %d times", n)
	}
}

func TestPanicCycleTerminates(t *testing.T) {
	// Create a cycle using valid pointer links before the first query.
	// Two callers can start at opposite ends of the cycle.
	a, b := &singleRead{}, &singleRead{}
	first, second := Recovered(a), Recovered(b)
	a.cause, b.cause = second, first
	done := make(chan bool, 2)
	for _, err := range []error{first, second} {
		go func() { done <- errors.Is(err, ErrInvalid) && errors.Is(err, ErrAborted) }()
	}
	for range 2 {
		select {
		case ok := <-done:
			if !ok {
				t.Fatal("expected invalid chain")
			}
		case <-time.After(3 * time.Second):
			t.Fatal("cycle blocked a query")
		}
	}
	if a.reads.Load() != 1 || b.reads.Load() != 1 {
		t.Fatal("read cycle more than once")
	}
}

// The budget is per lookup. A too-large outer tree must not invalidate
// its inner panic. A warm cache must not hide the cost of a subtree.
func TestPanicReplayBounds(t *testing.T) {
	for _, kind := range []string{"depth", "nodes", "snapshot", "shared"} {
		for _, first := range []string{"valid", "oversize"} {
			t.Run(kind+"/"+first, func(t *testing.T) {
				marker := errors.New("marker")
				leaf := &singleRead{cause: marker}
				inner := Recovered(leaf)
				valid := inner
				switch kind {
				case "depth":
					// The singleRead and marker already take two levels.
					for range maxDepth - 2 {
						valid = Recovered(valid)
					}
				case "nodes", "snapshot":
					// The group, inner panic, singleRead and marker take four nodes.
					items := make([]error, maxNodes-3)
					for i := range items {
						items[i] = ErrAborted
					}
					items[len(items)-1] = inner
					var group error = &singleJoin{causes: items}
					if kind == "snapshot" {
						group = Checked(group)
						if group.Error() != "PHP host error" {
							t.Fatal("unprintable error was not redacted")
						}
					}
					valid = Recovered(group)
				case "shared":
					// Group + 341 visits to the same three-node subtree.
					items := make([]error, (maxNodes-1)/3)
					for i := range items {
						items[i] = inner
					}
					valid = Recovered(errors.Join(items...))
				}
				oversize := Recovered(valid)
				checkValid := func() {
					t.Helper()
					if !errors.Is(valid, marker) || errors.Is(valid, ErrInvalid) {
						t.Fatal("valid chain rejected")
					}
				}
				checkOversize := func() {
					t.Helper()
					if !errors.Is(oversize, ErrInvalid) || !errors.Is(oversize, ErrAborted) || errors.Is(oversize, marker) {
						t.Fatal("oversized chain accepted")
					}
				}
				if first == "valid" {
					checkValid()
				}
				checkOversize()
				checkValid()
				if !errors.Is(inner, marker) || leaf.reads.Load() != 1 {
					t.Fatalf("inner cause lost or replayed, reads=%d", leaf.reads.Load())
				}
			})
		}
	}
}

func TestPanicFailedRead(t *testing.T) {
	for _, group := range []bool{false, true} {
		t.Run(fmt.Sprintf("group=%t", group), func(t *testing.T) {
			leaf := &singleRead{fail: true}
			batch := &singleJoin{fail: true}
			var cause error = leaf
			reads := &leaf.reads
			if group {
				cause, reads = batch, &batch.reads
			}
			inner := Recovered(cause)
			outer := Recovered(inner)
			for _, err := range []error{outer, inner, Recovered(inner), outer} {
				if !errors.Is(err, ErrInvalid) || !errors.Is(err, ErrPanic) || !errors.Is(err, ErrAborted) || errors.Is(err, cause) {
					t.Error("failed Unwrap was treated as a valid leaf")
				}
			}
			if calls := reads.Load(); calls != 1 {
				t.Fatalf("Unwrap called %d times", calls)
			}
		})
	}
}

func TestPanicWithoutCause(t *testing.T) {
	if err := Inspect(nil, func(error) { t.Fatal("nil visited") }); err != nil {
		t.Fatal(err)
	}
	for _, value := range []any{nil, "private", []byte("private")} {
		inner := Recovered(value)
		outer := Recovered(inner)
		if inner.Unwrap() != nil || !errors.Is(outer, inner) || !errors.Is(outer, ErrPanic) ||
			!errors.Is(outer, ErrAborted) || errors.Is(outer, ErrInvalid) || outer.Error() != ErrPanic.Error() {
			t.Fatal("unexpected diagnostic for non-error panic")
		}
	}
}

// Model the size of the expanded error tree without walking it. Sharing
// an inner panic saves Unwrap calls, but never discounts its node count.
func FuzzPanicReplay(f *testing.F) {
	f.Add([]byte{})
	f.Add([]byte{0, 1, 6, 3, 1})
	f.Add([]byte{2, 2, 2, 2, 2, 2, 2, 2})
	f.Add(make([]byte, maxDepth-2))
	f.Add(make([]byte, maxDepth-1))
	f.Fuzz(func(t *testing.T, ops []byte) {
		marker := errors.New("leaf")
		leaf := &singleRead{cause: marker}
		inner := Recovered(leaf)
		root := inner
		nodes, depth := 2, 2
		for _, op := range ops {
			if op&4 != 0 && !errors.Is(root, marker) {
				t.Fatal("intermediate lookup failed")
			}
			switch op % 4 {
			case 0:
				root = Recovered(root)
				nodes++
				depth++
			case 1:
				root = Recovered(&singleRead{cause: root})
				nodes += 2
				depth += 2
			case 2:
				root = Recovered(errors.Join(root, root))
				nodes = 2*nodes + 3
				depth += 2
			case 3:
				root = Recovered(&singleJoin{causes: []error{ErrAborted, root}})
				nodes += 3
				depth += 2
			}
			if nodes > maxNodes || depth > maxDepth {
				break
			}
		}
		valid := nodes <= maxNodes && depth <= maxDepth
		if errors.Is(root, marker) != valid || errors.Is(root, ErrInvalid) == valid ||
			!errors.Is(inner, marker) || leaf.reads.Load() != 1 {
			t.Fatalf("nodes=%d depth=%d reads=%d", nodes, depth, leaf.reads.Load())
		}
	})
}
