// Package pool runs a PHP program or file entry on a bounded set of independent
// VMs. Each successful run starts and ends with an empty PHP session.
package pool

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"strings"
	"sync/atomic"
	"time"

	php "github.com/AliceSync/go-php"
	"github.com/AliceSync/go-php/internal/requestctx"
)

// ErrFull means that neither a VM nor a queue position was available.
// No PHP or result callback was run.
var ErrFull = errors.New("PHP VM pool full")

// Config selects exactly one Program or Entry. New copies the configuration.
// Immutable programs, modules and projects may be shared across pools.
type Config struct {
	Program *php.Program
	Entry   string // Canonical virtual path to execute via VM.RunFile.

	// Select at most one precompiled source. Project also provides class autoloading.
	Modules *php.Modules
	Project *php.Project
	// FS is an optional fallback for trusted PHP source. The host must
	// confine file access and support concurrent reads. New does not open it.
	FS fs.FS
	// PSR4 maps namespace prefixes to virtual directories, as in php.PSR4.
	// New validates and snapshots the map before creating any VMs.
	PSR4 map[string]string

	Limits php.Limits // Zero fields select VM defaults. Negative limits are invalid.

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

	// OnError receives VM error events synchronously. It may run on
	// multiple slots at once. Keep it short and do not reenter this pool.
	// A panic stops the execution and the slot is discarded.
	OnError func(context.Context, php.ErrorEvent)

	// Optional instrumentation selects baseline instructions. The profiler
	// aggregates all slots. Observers may be called concurrently. Never
	// expose a debugger directly to an untrusted client.
	Profiler    *php.Profiler
	Debugger    *php.Debugger
	Diagnostics *php.DiagnosticConfig
}

// Pool can be used concurrently. Do not copy it. It has no worker goroutines
// or background resources. Stop admission at the caller before draining.
type Pool struct {
	cfg      Config
	options  []php.Option
	diagnose bool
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
// request never acquired a slot. Execution only measures VM.Run or VM.RunFile.
type Report struct {
	Slot      int
	Wait      time.Duration
	Execution time.Duration
	Stats     php.Stats

	// LastError is the last caught exception or the final unhandled VM
	// error, detached from the session. A successful Run can have a caught
	// exception. Check the returned error to decide whether the run failed.
	// Omit diagnostics from JSON to protect host causes and PHP traces.
	LastError *php.Error `json:"-"`
	// Diagnostics is copied before resetting the slot. Zero when disabled.
	Diagnostics php.DiagnosticStats
}

// Stats is a concurrent snapshot. Failed counts acquired slots that did
// not complete successfully. Canceled only counts pre-admission cancellation.
type Stats struct {
	Size, Idle, Waiting, MaxWaiting                int
	Completed, Failed, Rejected, Canceled, Rebuilt uint64
}

// New constructs and binds every slot. It never executes the program.
func New(cfg Config) (*Pool, error) {
	if cfg.Modules != nil && cfg.Project != nil {
		return nil, errors.New("pool cannot use both Modules and Project")
	}
	if cfg.Entry == "" {
		if cfg.Program.IsZero() {
			return nil, errors.New("pool requires a compiled Program or Entry")
		}
	} else {
		if cfg.Program != nil {
			return nil, errors.New("pool cannot use both Program and Entry")
		}
		name := cfg.Entry
		if len(name) > 4096 || name == "." || !fs.ValidPath(name) || strings.ContainsAny(name, "\\:\x00") {
			return nil, errors.New("pool Entry must be a canonical virtual path")
		}
		// Only static sources can be checked without host I/O. A dynamic
		// entry is resolved in the request context, under the VM's limits.
		if cfg.FS == nil && !cfg.Project.HasFile(name) && !cfg.Modules.HasFile(name) {
			return nil, errors.New("pool Entry requires a registered file or FS")
		}
	}
	if cfg.Size < 1 || cfg.Size > 65536 || cfg.MaxWaiting < 0 {
		return nil, errors.New("pool size must be 1..65536 and MaxWaiting must be nonnegative")
	}
	l := cfg.Limits
	if l.Timeout < 0 || l.MaxSteps < 0 || l.MaxMemory < 0 || l.MaxDepth < 0 || l.MaxOutput < 0 || l.MaxArray < 0 {
		return nil, errors.New("pool limits must be nonnegative")
	}
	diagnose := cfg.Diagnostics != nil
	opts := []php.Option{php.WithLimits(l)}
	if cfg.Profiler != nil {
		opts = append(opts, php.WithProfiler(cfg.Profiler))
	}
	if cfg.Debugger != nil {
		opts = append(opts, php.WithDebugger(*cfg.Debugger))
		cfg.Debugger = nil
	}
	if cfg.Diagnostics != nil {
		opts = append(opts, php.WithDiagnostics(*cfg.Diagnostics))
		cfg.Diagnostics = nil
	}
	if cfg.OnError != nil {
		opts = append(opts, php.WithErrorObserver(cfg.OnError))
	}
	if cfg.Project != nil {
		opts = append(opts, php.WithProject(cfg.Project))
	} else if cfg.Modules != nil {
		opts = append(opts, php.WithModules(cfg.Modules))
	}
	if cfg.FS != nil {
		opts = append(opts, php.WithFS(cfg.FS))
	}
	if len(cfg.PSR4) > 0 {
		o, err := php.PSR4(cfg.PSR4)
		if err != nil {
			return nil, fmt.Errorf("pool PSR4: %w", err)
		}
		opts = append(opts, o)
	}
	cfg.PSR4 = nil // Keep only the private snapshot, including for rebuilt VMs.
	p := &Pool{cfg: cfg, options: opts, diagnose: diagnose, idle: make(chan *slot, cfg.Size), waiters: make(chan struct{}, cfg.MaxWaiting)}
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
	vm := php.New(p.options...)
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
	if ctx != context.Background() && ctx != context.TODO() {
		var cleanup context.CancelFunc
		ctx, cleanup = requestctx.Guard(ctx)
		if cleanup != nil {
			defer func() {
				if failure := requestctx.Stop(cleanup); failure != nil {
					cause, _ := failure.(error)
					err = php.Abort(errors.Join(err, cause))
				}
			}()
		}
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
	if err = s.vm.SetValue("input", input); err != nil {
		return report, err
	}
	start = time.Now()
	var result php.Value
	if p.cfg.Program != nil {
		result, err = s.vm.Run(ctx, p.cfg.Program)
	} else {
		result, err = s.vm.RunFile(ctx, p.cfg.Entry)
	}
	report.Execution = time.Since(start)
	stats, statsErr := s.vm.LastStats()
	report.Stats = stats
	last, lastErr := s.vm.LastError()
	report.LastError = last
	if p.diagnose {
		var diagnosticErr error
		report.Diagnostics, diagnosticErr = s.vm.LastDiagnostics()
		if err == nil && diagnosticErr != nil {
			return report, diagnosticErr
		}
	}
	if err != nil {
		return report, err
	}
	if statsErr != nil {
		return report, statsErr
	}
	if lastErr != nil {
		return report, lastErr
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
