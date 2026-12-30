package pool

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"

	php "github.com/AliceSync/go-php"
)

var (
	// ErrUnpublished means there is no active pool yet.
	ErrUnpublished = errors.New("no published PHP pool")
	// ErrVersion covers stale, superseded and unavailable release numbers.
	ErrVersion = errors.New("invalid PHP deployment version")
	// ErrPublishing bounds the build to one unpublished candidate at a time.
	ErrPublishing = errors.New("another PHP pool is warming up")
	// ErrDraining prevents accumulating older pools behind stuck requests.
	ErrDraining = errors.New("earlier PHP requests are still draining")
)

// Version identifies a publication and the publication that supplied its
// pool. A rollback always advances Number and restores an earlier Source.
type Version struct {
	Number uint64
	Source uint64
}

// Probe runs the real entry with one plain input on every candidate slot.
// Set exactly one of Check (Run) and Session (RunSession). Caught exceptions
// fail a probe unless AllowCaught is set. Only use safe external effects.
type Probe struct {
	Input       php.Value
	Check       func(php.Value) error
	Session     php.SessionFunc
	AllowCaught bool
}

type release struct {
	version Version
	pool    *Pool
	users   *atomic.Int64
}

type deployment struct {
	current, previous release
	// After a rollback keep only the counter of the withdrawn version.
	draining *atomic.Int64
}

// Deployments atomically publishes warmed pools. The zero value is ready
// to use. Never copy a Deployments after first use. Keep every version's
// callbacks and filesystem immutable for as long as it can serve requests.
type Deployments struct {
	active   atomic.Pointer[deployment]
	building atomic.Bool
}

// Versions returns the active and rollback versions in one snapshot.
// A zero version denotes an empty slot.
func (d *Deployments) Versions() (current, previous Version) {
	if s := d.active.Load(); s != nil {
		return s.current.version, s.previous.version
	}
	return
}

// Publish checks a strictly increasing number, builds a private pool and
// warms every slot. A failure leaves the live pool untouched. A concurrent
// rollback supersedes an in-progress publication even if its number is lower.
// Bind and probe callbacks run synchronously and must cooperate with cancellation.
func (d *Deployments) Publish(ctx context.Context, number uint64, cfg Config, probe Probe) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := contextError(ctx); err != nil {
		return err
	}
	if (probe.Check == nil) == (probe.Session == nil) {
		return errors.New("PHP deployment requires exactly one of probe Check or Session")
	}
	if !d.building.CompareAndSwap(false, true) {
		return ErrPublishing
	}
	defer d.building.Store(false)
	old := d.active.Load()
	if number == 0 || old != nil && number <= old.current.version.Number {
		return ErrVersion
	}

	// Keep at most two serving pools plus the private candidate. A
	// retired version can no longer acquire a new validated admission.
	if old != nil && (old.previous.busy() || old.draining != nil && old.draining.Load() != 0) {
		return ErrDraining
	}

	// Permit cancellation between Bind calls even during construction.
	// Never retain the publishing context on a rebuilt production slot.
	bind := cfg.Bind
	cfg.Bind = func(vm *php.VM) error {
		if err := contextError(ctx); err != nil {
			return err
		}
		if bind != nil {
			return bind(vm)
		}
		return nil
	}
	p, err := New(cfg)
	if err != nil {
		return err
	}
	p.cfg.Bind = bind
	// No other goroutine can acquire from this private pool. The FIFO
	// returns each initially filled slot once before a slot is reused.
	for i := 1; i <= cfg.Size; i++ {
		report, err := p.run(ctx, probe.Input, probe.Check, probe.Session)
		if err == nil && !probe.AllowCaught && report.LastError != nil {
			err = report.LastError
		}
		if err != nil {
			return fmt.Errorf("PHP deployment %d probe %d: %w", number, i, err)
		}
		if report.Slot != i {
			return errors.New("unexpected PHP probe slot order")
		}
	}
	if err := contextError(ctx); err != nil {
		return err
	}
	p.ok.Store(0) // probes are not production requests
	next := &deployment{current: release{Version{number, number}, p, new(atomic.Int64)}}
	if old != nil {
		next.previous = old.current
	}
	if !d.active.CompareAndSwap(old, next) {
		return ErrVersion
	}
	return nil
}

// Rollback consumes the previous verified pool without blocking in-flight
// calls. target is the previous publication Number, not its Source. The new
// publication number must be strictly higher than the active one.
func (d *Deployments) Rollback(ctx context.Context, number, target uint64) error {
	if ctx != nil {
		if err := contextError(ctx); err != nil {
			return err
		}
	}
	old := d.active.Load()
	if old == nil {
		return ErrUnpublished
	}
	if number <= old.current.version.Number || target == 0 || old.previous.version.Number != target {
		return ErrVersion
	}
	next := &deployment{current: old.previous, draining: old.current.users}
	next.current.version.Number = number
	if !d.active.CompareAndSwap(old, next) {
		return ErrVersion
	}
	return nil
}

func (r release) busy() bool { return r.users != nil && r.users.Load() != 0 }

// Run pins one version before admission to the pool.
// A request already queued keeps its version even across a rollback.
func (d *Deployments) Run(ctx context.Context, input php.Value, read func(php.Value) error) (Version, Report, error) {
	return d.run(ctx, input, read, nil)
}

// RunSession pins one publication across queuing, entry and all nested
// calls. The lifetime and error rules are the same as Pool.RunSession.
func (d *Deployments) RunSession(ctx context.Context, input php.Value, fn php.SessionFunc) (Version, Report, error) {
	if fn == nil {
		return Version{}, Report{}, php.ErrNilSession
	}
	return d.run(ctx, input, nil, fn)
}

func (d *Deployments) run(ctx context.Context, input php.Value, read func(php.Value) error, fn php.SessionFunc) (Version, Report, error) {
	var r release
	for {
		s := d.active.Load()
		if s == nil {
			return Version{}, Report{}, ErrUnpublished
		}
		r = s.current
		r.users.Add(1)
		if s == d.active.Load() {
			break
		}
		// Publication won the race. The stale pool is not entered.
		r.users.Add(-1)
		if ctx != nil {
			if err := contextError(ctx); err != nil {
				return Version{}, Report{}, err
			}
		}
	}
	defer r.users.Add(-1)
	report, err := r.pool.run(ctx, input, read, fn)
	return r.version, report, err
}

// Stats returns counters for the selected pool, excluding warmup calls.
// Rolling back to an existing pool restores that pool's existing counters.
func (d *Deployments) Stats() (Version, Stats) {
	if s := d.active.Load(); s != nil {
		return s.current.version, s.current.pool.Stats()
	}
	return Version{}, Stats{}
}
