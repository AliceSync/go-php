// Package pool runs one immutable PHP program on a bounded set of independent
// VMs. Each successful run starts and ends with an empty PHP session.
package pool

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"time"

	php "github.com/AliceSync/go-php"
)

// ErrFull means that neither a VM nor a queue position was available.
// No PHP or result callback was run.
var ErrFull = errors.New("PHP VM pool full")

// Config is copied by New. Program and Modules may be shared across pools.
type Config struct {
	Program *php.Program
	Modules *php.Modules
	Limits  php.Limits // Zero fields select VM defaults. Negative limits are invalid.

	Size       int // Number of VM slots, from 1 to 65,536.
	MaxWaiting int // Zero rejects immediately when all slots are busy.

	// DiscardBuffers uses VM.Reset after success. The default keeps a
	// bounded number of cleared buffers with VM.ResetForReuse. Neither
	// mode preserves PHP state or changes the next execution's budget.
	DiscardBuffers bool

	// Bind installs synchronous, request-independent Go functions. It runs
	// once per VM, including replacements, possibly concurrently. Do not
	// retain vm. Read request state from the call context, not a closure.
	Bind func(vm *php.VM) error
}

// Pool can be used concurrently. Do not copy it. It has no worker goroutines
// or background resources. Stop admission at the caller before draining.
type Pool struct {
	cfg      Config
	idle     chan *slot
	waiters  chan struct{}
	ok       atomic.Uint64
	failed   atomic.Uint64
	full     atomic.Uint64
	canceled atomic.Uint64
	rebuilt  atomic.Uint64
}

type slot struct {
	id int
	vm *php.VM
}

// Report describes a single attempt. Slot is one-based, or zero if the
// request never acquired a slot. Execution only measures VM.Run.
type Report struct {
	Slot      int
	Wait      time.Duration
	Execution time.Duration
	Stats     php.Stats
}

// Stats is a concurrent snapshot. Failed counts acquired slots that did
// not complete successfully. Canceled only counts pre-admission cancellation.
type Stats struct {
	Size, Idle, Waiting, MaxWaiting                int
	Completed, Failed, Rejected, Canceled, Rebuilt uint64
}

// New constructs and binds every slot. It never executes the program.
func New(cfg Config) (*Pool, error) {
	if cfg.Program.IsZero() {
		return nil, errors.New("pool requires a compiled program")
	}
	if cfg.Size < 1 || cfg.Size > 65536 || cfg.MaxWaiting < 0 {
		return nil, errors.New("pool size must be 1..65536 and MaxWaiting must be nonnegative")
	}
	l := cfg.Limits
	if l.Timeout < 0 || l.MaxSteps < 0 || l.MaxMemory < 0 || l.MaxDepth < 0 || l.MaxOutput < 0 || l.MaxArray < 0 {
		return nil, errors.New("pool limits must be nonnegative")
	}
	p := &Pool{cfg: cfg, idle: make(chan *slot, cfg.Size), waiters: make(chan struct{}, cfg.MaxWaiting)}
	for i := 1; i <= cfg.Size; i++ {
		vm, err := p.newVM()
		if err != nil {
			return nil, fmt.Errorf("pool slot %d: %w", i, err)
		}
		p.idle <- &slot{id: i, vm: vm}
	}
	return p, nil
}

func (p *Pool) newVM() (*php.VM, error) {
	vm := php.New(php.WithLimits(p.cfg.Limits), php.WithModules(p.cfg.Modules))
	if p.cfg.Bind != nil {
		if err := p.cfg.Bind(vm); err != nil {
			return nil, err
		}
		// First use and reuse must see the same globals and declarations.
		if err := vm.Reset(); err != nil {
			return nil, err
		}
	}
	return vm, nil
}

// Stats reports a snapshot. Counters and channel lengths may reflect
// slightly different instants while other goroutines are running.
func (p *Pool) Stats() Stats {
	return Stats{
		Size: cap(p.idle), Idle: len(p.idle), Waiting: len(p.waiters), MaxWaiting: cap(p.waiters),
		Completed: p.ok.Load(), Failed: p.failed.Load(), Rejected: p.full.Load(),
		Canceled: p.canceled.Load(), Rebuilt: p.rebuilt.Load(),
	}
}

func (p *Pool) acquire(ctx context.Context) (*slot, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	select {
	case s := <-p.idle:
		return s, nil
	default:
	}
	select {
	case p.waiters <- struct{}{}:
		defer func() { <-p.waiters }()
	case s := <-p.idle:
		return s, nil
	default:
		return nil, ErrFull
	}
	select {
	case s := <-p.idle:
		return s, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// Run gives the program a single $input value and calls read synchronously
// with its return value, before resetting the VM. Use plain data as input.
// Copy the fields you need in read; do not retain handles or reenter the pool.
// A nil read discards the result. The context also bounds waiting for a VM.
// As with VM.Run, nil means context.Background(). Bind, Go callbacks
// and read must cooperate with cancellation.
//
// On an execution, decoding or reset failure the VM is discarded. The next
// borrower rebuilds the slot. A panic in read propagates after releasing it.
func (p *Pool) Run(ctx context.Context, input php.Value, read func(php.Value) error) (report Report, err error) {
	if ctx == nil {
		ctx = context.Background()
	}
	start := time.Now()
	s, err := p.acquire(ctx)
	report.Wait = time.Since(start)
	if err != nil {
		if err == ErrFull {
			p.full.Add(1)
		} else {
			p.canceled.Add(1)
		}
		return report, err
	}
	// If a slot and cancellation became ready together, keep the clean VM.
	if err = ctx.Err(); err != nil {
		p.idle <- s
		p.canceled.Add(1)
		return report, err
	}
	report.Slot = s.id
	complete := false
	defer func() {
		if complete {
			p.ok.Add(1)
		} else {
			s.vm = nil
			p.failed.Add(1)
		}
		p.idle <- s
	}()
	if s.vm == nil {
		s.vm, err = p.newVM()
		if err != nil {
			return report, err
		}
		p.rebuilt.Add(1)
	}
	if err = s.vm.Set("input", input); err != nil {
		return report, err
	}
	start = time.Now()
	result, err := s.vm.Run(ctx, p.cfg.Program)
	report.Execution = time.Since(start)
	stats, statsErr := s.vm.LastStats()
	report.Stats = stats
	if err != nil {
		return report, err
	}
	if statsErr != nil {
		return report, statsErr
	}
	if read != nil {
		if err = read(result); err != nil {
			return report, err
		}
	}
	if err = ctx.Err(); err != nil {
		return report, err
	}
	if p.cfg.DiscardBuffers {
		err = s.vm.Reset()
	} else {
		err = s.vm.ResetForReuse()
	}
	if err != nil {
		return report, err
	}
	complete = true
	return report, nil
}
