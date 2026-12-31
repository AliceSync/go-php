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
	"github.com/AliceSync/go-php/internal/hostfault"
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
	waiting  atomic.Int64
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
// request never acquired a slot. Execution measures the VM entry, including
// any RunSession callback. A Run result reader is outside that measurement.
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
// not complete successfully. Canceled counts pre-admission cancellation
// and context failures.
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
	if err := l.Validate(); err != nil {
		return nil, err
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
	p := &Pool{cfg: cfg, options: opts, diagnose: diagnose, idle: make(chan *slot, cfg.Size)}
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
	vm, err := php.NewChecked(p.options...)
	if err != nil {
		return nil, err
	}
	if p.cfg.Bind != nil {
		if err := callBind(p.cfg.Bind, vm); err != nil {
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
		Size: cap(p.idle), Idle: len(p.idle), Waiting: int(p.waiting.Load()), MaxWaiting: p.cfg.MaxWaiting,
		Completed: p.ok.Load(), Failed: p.failed.Load(), Rejected: p.full.Load(),
		Canceled: p.canceled.Load(), Rebuilt: p.rebuilt.Load(),
	}
}

// Keep recovery next to the external operation. The pool's own cleanup
// must always see a failed attempt and retire the affected VM.
func hostFailure(err *error) {
	if x := recover(); x != nil {
		*err = hostfault.Recovered(x)
	}
}

func callBind(bind func(*php.VM) error, vm *php.VM) (err error) {
	defer hostFailure(&err)
	return hostfault.Checked(bind(vm))
}

func readResult(read func(php.Value) error, v php.Value) (err error) {
	defer hostFailure(&err)
	return hostfault.Checked(read(v))
}

func contextError(ctx context.Context) (err error) {
	defer hostFailure(&err)
	if err = ctx.Err(); err == nil {
		if d, ok := ctx.Deadline(); ok && !time.Now().Before(d) {
			return context.DeadlineExceeded
		}
	}
	return hostfault.Checked(err)
}

func guardRequest(ctx context.Context) (bound context.Context, cleanup context.CancelFunc, err error) {
	defer hostFailure(&err)
	bound, cleanup = requestctx.Guard(ctx)
	return
}

func (p *Pool) acquire(ctx context.Context) (selected *slot, err error) {
	defer hostFailure(&err)
	if err := contextError(ctx); err != nil {
		return nil, err
	}
	select {
	case s := <-p.idle:
		return s, nil
	default:
	}
	// Reserve only after the fast receive fails. The counter limits
	// blocked callers. The channel still transfers exclusive slot ownership.
	for {
		n := p.waiting.Load()
		if n >= int64(p.cfg.MaxWaiting) {
			// A slot could have been returned while checking the bound.
			select {
			case s := <-p.idle:
				return s, nil
			default:
				return nil, ErrFull
			}
		}
		if p.waiting.CompareAndSwap(n, n+1) {
			break
		}
	}
	defer p.waiting.Add(-1) // also release on a panic in ctx.Done or ctx.Err
	done := ctx.Done()
	// Deadline is authoritative even when Done is nil or a context
	// timer is delayed. Allocate a timer only for queued callers.
	var expired <-chan time.Time
	if end, ok := ctx.Deadline(); ok {
		left := time.Until(end)
		if left <= 0 {
			return nil, context.DeadlineExceeded
		}
		timer := time.NewTimer(left)
		defer timer.Stop()
		expired = timer.C
	}
	select {
	case <-expired:
		return nil, context.DeadlineExceeded
	case s := <-p.idle:
		return s, nil
	case <-done:
		if err := ctx.Err(); err != nil {
			return nil, hostfault.Checked(err)
		}
		// A nonconforming Context must never produce a nil slot and nil error.
		return nil, context.Canceled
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
// borrower rebuilds the slot. Panics in Bind and read return an error
// matching both php.ErrHostPanic and php.ErrAborted.
func (p *Pool) Run(ctx context.Context, input php.Value, read func(php.Value) error) (Report, error) {
	return p.run(ctx, input, read, nil)
}

// RunSession gives fn synchronous access to objects and functions loaded
// by the entry. Entry and fn belong to one execution on the same VM.
// Do not reenter the pool or retain the Call or any session handles.
// Callback errors follow php.VM.RunSession. Panic becomes php.ErrAborted.
// Results are usable only after RunSession has returned nil.
func (p *Pool) RunSession(ctx context.Context, input php.Value, fn php.SessionFunc) (Report, error) {
	if fn == nil {
		return Report{}, php.ErrNilSession
	}
	return p.run(ctx, input, nil, fn)
}

func (p *Pool) run(ctx context.Context, input php.Value, read func(php.Value) error, fn php.SessionFunc) (report Report, err error) {
	if ctx == nil {
		ctx = context.Background()
	}
	var cleanup context.CancelFunc
	if ctx != context.Background() && ctx != context.TODO() {
		ctx, cleanup, err = guardRequest(ctx)
		if err != nil {
			p.canceled.Add(1)
			return report, err
		}
	}
	var s *slot
	complete := false
	defer func() {
		if cleanup != nil {
			if failure := requestctx.Stop(cleanup); failure != nil {
				err = errors.Join(hostfault.Recovered(failure), err)
			}
		}
		if s == nil {
			return
		}
		switch {
		case report.Slot == 0:
			// Cancellation won just after acquisition. The VM is clean.
			p.canceled.Add(1)
		case complete && err == nil:
			p.ok.Add(1)
		default:
			s.vm = nil
			p.failed.Add(1)
		}
		p.idle <- s
	}()
	start := time.Now()
	s, err = p.acquire(ctx)
	report.Wait = time.Since(start)
	if err != nil {
		if err == ErrFull {
			p.full.Add(1)
		} else {
			p.canceled.Add(1)
		}
		return report, err
	}
	if err = contextError(ctx); err != nil {
		return report, err
	}
	report.Slot = s.id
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
	switch {
	case fn != nil && p.cfg.Program != nil:
		err = s.vm.RunSession(ctx, p.cfg.Program, fn)
	case fn != nil:
		err = s.vm.RunFileSession(ctx, p.cfg.Entry, fn)
	case p.cfg.Program != nil:
		result, err = s.vm.Run(ctx, p.cfg.Program)
	default:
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
		if err = readResult(read, result); err != nil {
			return report, err
		}
	}
	if err = contextError(ctx); err != nil {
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
