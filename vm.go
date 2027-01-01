package php

import (
	"context"
	"fmt"
	"io"
	"strings"
	"sync/atomic"
	"time"

	"github.com/AliceSync/go-php/internal/hostfault"
	"github.com/AliceSync/go-php/internal/requestctx"
)

// Limits apply per top-level execution, including module and generator APIs. Zero selects
// the default for that field. MaxMemory is a cumulative allocation budget,
// not an OS-enforced heap cap. Native Go functions must impose their own limits.
type Limits struct {
	// Timeout bounds a top-level execution, including nested calls. Zero uses only the supplied context.
	Timeout   time.Duration
	MaxSteps  int64
	MaxDepth  int
	MaxMemory int64
	MaxOutput int64
	MaxArray  int
}

func DefaultLimits() Limits {
	return Limits{
		MaxSteps: 10_000_000, MaxDepth: 256, MaxMemory: 64 << 20, MaxOutput: 1 << 20, MaxArray: 250000,
	}
}

type Option func(*VM)

func WithLimits(l Limits) Option {
	return func(v *VM) {
		if err := l.Validate(); err != nil {
			v.setupErr = err
			return
		}
		if l.Timeout > 0 {
			v.limits.Timeout = l.Timeout
		}
		if l.MaxSteps > 0 {
			v.limits.MaxSteps = l.MaxSteps
		}
		if l.MaxDepth > 0 {
			v.limits.MaxDepth = min(1024, l.MaxDepth)
		}
		if l.MaxMemory > 0 {
			v.limits.MaxMemory = l.MaxMemory
		}
		if l.MaxOutput > 0 {
			v.limits.MaxOutput = l.MaxOutput
		}
		if l.MaxArray > 0 {
			v.limits.MaxArray = l.MaxArray
		}
	}
}

// WithOutput receives echo and print output. By default it is discarded.
func WithOutput(w io.Writer) Option {
	return func(v *VM) {
		if w != nil {
			v.out = w
		}
	}
}

type owner struct{ marker byte }
type staticKey struct {
	fn         *function
	slot       int
	ownerClass *class
}

// VM is a persistent, single-session interpreter. Use New to construct it.
// Do not copy it. Only InjectError is designed for concurrent use with
// execution. Use the Call passed to a native function for reentry.
type VM struct {
	lastFn         *function // most recently resolved PHP function, never a caller-provided string
	projections    []projection
	orderBuf       []fieldPair
	memoBuf        *recursionCache
	modules        *Modules
	project        *Project
	prefixes       map[string]string
	loaders        []Value
	fsys           *moduleFS
	included       map[string]bool
	lastError      *Error
	observe        func(context.Context, ErrorEvent)
	diagnostics    *diagnosticState
	gate           atomic.Pointer[errorRequest]
	last           Stats
	state          run
	noFast         bool
	noAdaptive     bool
	typeRollback   bool // failed class or enum initialization may shrink a large map
	jsonError      jsonCode
	heat           [16]uint8
	adaptive       *adaptiveCache
	id             *owner
	limits         Limits
	setupErr       error
	beforeRun      Limits
	out            io.Writer
	globals        globalTable
	consts         map[string]Value
	funcs          map[string]*function
	native         map[string]*nativeBinding
	initialClasses *classPlan // first immutable group, never used as a write target
	classes        map[string]*class
	enums          map[*class]*enumState
	fieldValues    map[*field]*fieldState
	statics        map[staticKey]*Value
	scratch        []*frame
	finished       [2]*genFrame  // cleared storage from fully finished generators
	cleared        *reuseBuffers // opt-in, outside the current session and its high-water marks
	sortBuf        []int64
	spare          *array
	inspect        *inspection
}

// New creates an isolated VM. If an option fails, execution and Limits
// return that error. Use NewChecked to fail during configuration instead.
func New(options ...Option) *VM {
	vm, err := NewChecked(options...)
	if err != nil {
		vm = newVM()
		vm.setupErr = err
	}
	return vm
}
func newVM() *VM { return &VM{id: &owner{}, limits: DefaultLimits(), out: io.Discard} }

// Delay empty table allocation until the first declaration of each kind.
func table[K comparable, V any](p *map[K]V) map[K]V {
	if *p == nil {
		*p = make(map[K]V)
	}
	return *p
}

// Many embedded programs need only one global (the host-supplied input).
// Keep that binding inline, but never put the referenced cell in the VM:
// closures, arrays and objects can retain the cell after a session ends.
type globalTable struct {
	first   string
	binding Value
	more    map[string]Value
}

func (g *globalTable) lookup(name string) Value {
	if name == g.first {
		return g.binding
	}
	return g.more[name]
}
func (g *globalTable) bind(name string, ref Value) {
	if g.binding.kind != kindRef || name == g.first {
		g.first, g.binding = name, ref
		return
	}
	table(&g.more)[name] = ref
}
func (vm *VM) global(name string) Value {
	p := vm.globals.lookup(name)
	if p.kind != kindRef {
		p = vm.newGlobalCell()
		vm.globals.bind(name, p)
	}
	return p
}

// A reusable cell remains a separate allocation. No alias may pin other
// globals, and no pointer into the VM itself is stored in a PHP value.
func (vm *VM) newGlobalCell() Value {
	b := vm.cleared
	if b == nil || b.active == len(b.globals) {
		return Value{kind: kindRef, data: &Value{kind: kindUndefined}}
	}
	cell := b.globals[b.active]
	if cell == nil {
		cell = new(bindingCell)
		b.globals[b.active] = cell
	}
	b.active++
	cell.bindings = 1
	cell.value.kind = kindUndefined
	return Value{kind: kindRef, n: 1, data: cell}
}
func (vm *VM) define(name string, v Value) {
	if _, ok := builtinConstants[name]; ok {
		fail("Error", "constant %s already defined", name)
	}
	if _, ok := vm.consts[name]; ok {
		fail("Error", "constant %s already defined", name)
	}
	table(&vm.consts)[name] = v.share()
}

// Callers supply a case-folded function name, without a leading slash.
func (vm *VM) hasFunction(key string) bool {
	return vm.native[key] != nil || vm.funcs[key] != nil || builtins[key] != nil
}

func (vm *VM) function(f *function) {
	n := lower(f.name)
	if vm.hasFunction(n) {
		fail("Error", "function %s already defined", f.name)
	}
	table(&vm.funcs)[n] = f
}
func (vm *VM) acquire() bool { return vm.gate.CompareAndSwap(nil, &exclusive) }
func (vm *VM) release()      { vm.gate.Store(nil) }

// Set stores a Go or PHP value as a global. The leading $ is optional.
func (vm *VM) Set(name string, x any) error {
	if err := vm.ready(); err != nil {
		return err
	}
	if !vm.acquire() {
		return ErrBusy
	}
	defer vm.release()
	return vm.set(name, x)
}

// SetValue stores an existing PHP value without converting it through any.
// It applies the same name, ownership and size checks as Set.
func (vm *VM) SetValue(name string, v Value) error {
	if err := vm.ready(); err != nil {
		return err
	}
	if !vm.acquire() {
		return ErrBusy
	}
	defer vm.release()
	name = strings.TrimPrefix(name, "$")
	if !validName(name) || name == "this" {
		return fmt.Errorf("invalid PHP variable name %q", name)
	}
	return vm.storeGlobal(name, v.share())
}

func (vm *VM) set(name string, x any) error {
	name = strings.TrimPrefix(name, "$")
	if !validName(name) || name == "this" {
		return fmt.Errorf("invalid PHP variable name %q", name)
	}
	b := converter(vm.limits)
	v, err := b.value(x, 0)
	if err != nil {
		return err
	}
	return vm.storeGlobal(name, v)
}

// The caller holds the VM and has checked the variable name.
func (vm *VM) storeGlobal(name string, v Value) error {
	if err := vm.accept(v); err != nil {
		return err
	}
	vm.writeGlobal(name, v)
	return nil
}
func (vm *VM) writeGlobal(name string, v Value) {
	binding := vm.global(name)
	*binding.target() = v.share()
}
func (vm *VM) Get(name string) (Value, bool) {
	if !vm.acquire() {
		return Null(), false
	}
	defer vm.release()
	return vm.get(name)
}
func (vm *VM) get(name string) (Value, bool) {
	binding := vm.globals.lookup(strings.TrimPrefix(name, "$"))
	p := binding.target()
	if binding.kind != kindRef || p.kind == kindUndefined {
		return Null(), false
	}
	return p.read().share(), true
}

// Define installs a case-sensitive scalar or array constant.
func (vm *VM) Define(name string, x any) error {
	if err := vm.ready(); err != nil {
		return err
	}
	if !vm.acquire() {
		return ErrBusy
	}
	defer vm.release()
	if !qualifiedName(name) {
		return fmt.Errorf("invalid constant name")
	}
	if _, ok := builtinConstants[name]; ok {
		return fmt.Errorf("reserved constant %s", name)
	}
	if _, ok := vm.consts[name]; ok {
		return fmt.Errorf("duplicate constant %s", name)
	}
	v, err := vm.convert(x)
	if err != nil {
		return err
	}
	table(&vm.consts)[name] = v.share()
	return nil
}

// accept rejects foreign object handles, including nested ones.
func (vm *VM) accept(v Value) error {
	if v.kind < KindArray {
		return nil
	}
	// Most calls pass a previously validated, immutable data tree.
	if v.kind == KindArray && v.arr().fits(0, vm.limits.MaxArray) {
		return nil
	}
	_, err := vm.checkValue(v, 0, make(map[*array]dataShape))
	return err
}

func (a *array) fits(depth, limit int) bool {
	return len(a.items) <= limit && dataShape(a.shape.Load()).fits(depth, limit)
}

// A reference cell, object, closure or back edge invalidates the proof for
// every ancestor. Such values are rechecked on every host boundary. Store
// only a shape, never VM/owner pointers, and only on copy-on-write arrays.
func (vm *VM) checkValue(x Value, d int, seen map[*array]dataShape) (dataShape, error) {
	if d > 256 {
		return 0, fmt.Errorf("host value too deep")
	}
	switch x.kind {
	case KindObject:
		if x.obj().id != vm.id {
			return 0, fmt.Errorf("object belongs to another VM")
		}
	case KindClosure:
		if x.data.(*closure).id != vm.id {
			return 0, fmt.Errorf("closure belongs to another VM")
		}
	case KindArray:
		a := x.arr()
		// A suspended by-reference loop can bind another element after
		// the current one has been removed. No foreign session may adopt
		// this array, even if all its visible elements are scalars now.
		if a.byRef && a.id != vm.id {
			return 0, fmt.Errorf("reference traversal belongs to another VM")
		}
		if len(a.items) > vm.limits.MaxArray {
			return 0, denied("host array too large", LimitArray, int64(vm.limits.MaxArray), 0, int64(len(a.items)), false)
		}
		if shape := dataShape(a.shape.Load()); shape.fits(d, vm.limits.MaxArray) {
			return shape, nil
		}
		if s, ok := seen[a]; ok {
			if s != 0 && !s.fits(d, vm.limits.MaxArray) {
				return 0, fmt.Errorf("host value too deep")
			}
			return s, nil
		}
		seen[a] = 0
		shape := dataShape(1)
		// A live reference traversal can attach new cells after suspension.
		if a.byRef {
			shape = 0
		} else if a.hasEmptyHistory() {
			shape |= emptyHistoryBit
		}
		for i := range a.items {
			v := a.items[i].Value
			if v.kind < KindArray {
				continue
			}
			if v.kind == kindRef && a.id != vm.id {
				return 0, fmt.Errorf("reference belongs to another VM")
			}
			child, err := vm.checkValue(v.read(), d+1, seen)
			if err != nil {
				return 0, err
			}
			if v.kind == KindArray {
				shape = shape.nested(child, len(v.arr().items))
			} else {
				shape = 0
			}
		}
		if shape != 0 {
			seen[a] = shape
			if a.shared.Load() {
				a.shape.Store(uint64(shape))
			}
		}
		return shape, nil
	}
	return 0, nil
}

// Eval compiles and runs a snippet under one cooperative deadline.
func (vm *VM) Eval(ctx context.Context, src string) (Value, error) {
	return vm.execute(ctx, func(r *run) Value { return r.eval(src) })
}
func (r *run) eval(src string) Value {
	p, err := CompileContext(r.context(), src)
	if err != nil {
		panic(err)
	}
	r.poll()
	r.link(p)
	return r.invoke(p.main, scope{}, arguments{}, nil, true)
}

// Run executes a precompiled program with a fresh per-call budget.
func (vm *VM) Run(ctx context.Context, p *Program) (Value, error) {
	return vm.runProgram(ctx, p, nil)
}

func (vm *VM) runProgram(ctx context.Context, p *Program, fn SessionFunc) (Value, error) {
	if p.IsZero() {
		return Null(), fmt.Errorf("uninitialized PHP program")
	}
	return vm.execute(ctx, func(r *run) Value {
		r.link(p)
		v := r.invoke(p.main, scope{}, arguments{}, nil, true)
		if fn != nil {
			return r.session(fn, v)
		}
		return v
	})
}
func (r *run) link(p *Program) {
	vm := r.vm
	plan := p.classesPlan
	if len(p.classes) > 0 && vm.autoEnabled() {
		plan = r.resolveDeps(p, p.classes)
	}
	// Resolve external dependencies before checking or publishing this batch. A conflict
	// during linking must not partially register a batch in the VM.
	if n := len(p.funcs); n != 0 {
		r.step(int64(n))
		r.alloc(96 * n)
	}
	for i, fn := range p.funcs {
		if i&255 == 255 {
			r.poll()
		}
		n := lower(fn.name)
		if vm.hasFunction(n) {
			panic(&Error{Kind: "Error", File: fn.file, Line: fn.line, Message: "function " + fn.name + " already defined"})
		}
	}
	if plan == nil || vm.noFast || !plan.install(r) {
		r.declareClasses(p.classes)
	}
	for _, fn := range p.funcs {
		table(&vm.funcs)[lower(fn.name)] = fn
	}

}

// Call invokes a registered Go function or a PHP function in this VM.
func (vm *VM) Call(ctx context.Context, name string, args ...Value) (Value, error) {
	if err := vm.ready(); err != nil {
		return Null(), err
	}
	if !vm.acquire() {
		return Null(), ErrBusy
	}
	// A proven integer leaf on a warmed VM cannot observe execution
	// state, make calls, allocate PHP values, or block. Custom contexts,
	// deadlines, coercions and insufficient budgets use full execution.
	if len(args) > 0 && len(args) <= 3 && args[0].kind == KindInt && !vm.noFast && vm.limits.Timeout == 0 &&
		(ctx == nil || ctx == context.Background() || ctx == context.TODO()) && len(vm.scratch) > 0 {
		fn := vm.lastFn
		if fn != nil && fn.name == name && fn.hasScalar() &&
			vm.scratch[0] != nil && int(vm.scratch[0].charged) >= fn.size && vm.limits.MaxDepth > 0 {
			if y, cost, ok := fn.scalarResult(args, vm.limits.MaxSteps); ok {
				vm.lastError = nil
				vm.last = Stats{Steps: cost, PeakDepth: 1}
				vm.release()
				return Int(y), nil
			}
		}
	}
	return vm.executeAcquired(ctx, func(r *run) Value {
		a := r.hostArgs(args)
		// Declarations cannot be replaced in a session. Only an exact
		// spelling can reuse this pointer. Other spellings use PHP name
		// resolution as usual. Reset discards the entry with the table.
		if fn := vm.lastFn; fn != nil && fn.name == name && !vm.noFast {
			return mustResult(r.invokeNamed(fn, a, nil))
		}
		raw := strings.TrimPrefix(name, "\\")
		n := lower(raw)
		if c, m, ok := strings.Cut(raw, "::"); ok {
			m = lower(m)
			return r.callStatic(String(c), m, a, nil)
		}
		if fn := vm.funcs[n]; fn != nil {
			if !vm.noFast {
				vm.lastFn = fn
			}
			return mustResult(r.invokeNamed(fn, a, nil))
		}
		return r.builtinOrHost(n, a)
	})
}
func (vm *VM) Invoke(ctx context.Context, callable Value, args ...Value) (Value, error) {
	return vm.execute(ctx, func(r *run) Value {
		r.validate(callable)
		return r.callValue(callable, r.hostArgs(args), nil)
	})
}
func (vm *VM) CallMethod(ctx context.Context, obj Value, name string, args ...Value) (Value, error) {
	return vm.execute(ctx, func(r *run) Value {
		r.validate(obj)
		return r.callMethod(obj, name, r.hostArgs(args), nil)
	})
}

// NewObject instantiates a loaded PHP class and runs its constructor.
func (vm *VM) NewObject(ctx context.Context, name string, args ...Value) (Value, error) {
	return vm.execute(ctx, func(r *run) Value { return r.construct(name, args) })
}

// NewObject instantiates a PHP class within the active callback's budget.
func (c *Call) NewObject(name string, args ...Value) (Value, error) {
	return c.capture(func(r *run) Value { return r.construct(name, args) })
}

func (r *run) construct(name string, args []Value) Value {
	a := r.hostArgs(args)
	return r.newObject(r.resolve(String(name), nil), a, nil)
}
func (vm *VM) execute(ctx context.Context, fn func(*run) Value) (v Value, err error) {
	if err := vm.ready(); err != nil {
		return Null(), err
	}
	if ctx == nil || ctx == context.Background() || ctx == context.TODO() {
		if !vm.gate.CompareAndSwap(nil, &acceptingErrors) {
			return Null(), ErrBusy
		}
		return vm.executeOwned(ctx, fn, nil, nil)
	}
	if !vm.acquire() {
		return Null(), ErrBusy
	}
	return vm.executeAcquired(ctx, fn)
}

func (vm *VM) executeAcquired(ctx context.Context, fn func(*run) Value) (Value, error) {
	if ctx == nil || ctx == context.Background() || ctx == context.TODO() {
		vm.gate.Store(&acceptingErrors)
		return vm.executeOwned(ctx, fn, nil, nil)
	}
	ctx, cleanup, req, handle, err := vm.admit(ctx)
	if err != nil {
		vm.release()
		if cleanup != nil {
			if failure := requestctx.Stop(cleanup); failure != nil {
				return Null(), hostPanic("HostError", "Go context cleanup panic", failure)
			}
		}
		return Null(), err
	}
	vm.state.releaseRequest = cleanup
	return vm.executeOwned(ctx, fn, req, handle)
}

// The caller holds the single-session guard for the whole invocation.
func (vm *VM) executeOwned(ctx context.Context, fn func(*run) Value, req *Request, handle *Execution) (v Value, err error) {
	if ctx == nil {
		ctx = context.Background()
	}
	r := &vm.state
	// The deferred exit clears the entire run before releasing the VM,
	// including on failure. Avoid clearing the same storage twice.
	r.vm, r.ctx, r.request = vm, ctx, req
	r.steps, r.memory, r.remaining = vm.limits.MaxSteps, vm.limits.MaxMemory, vm.limits.MaxOutput
	vm.lastError = nil
	if vm.diagnostics != nil {
		vm.diagnostics.stats = DiagnosticStats{}
	}
	defer func() {
		x := recover()
		// A successful call with no observer work closes admission and
		// releases ownership with one CAS. Clear all state before releasing.
		vm.last = r.stats()
		if x == nil && r.cancel == nil && r.lastCaught == nil && req == nil && handle == nil && !r.restricted {
			deadline := r.deadline
			*r = run{}
			if vm.gate.CompareAndSwap(&acceptingErrors, nil) {
				return
			}
			// An injection won the race. We still own the VM. Reconstitute
			// only the context and budget needed to report the late error.
			r.vm, r.ctx, r.deadline = vm, ctx, deadline
			r.memory = vm.limits.MaxMemory - vm.last.MemoryCharged
		}
		pending := vm.gate.Swap(&exclusive)
		if x != nil || pending.cause != nil {
			v = Null()
			err = r.finishError(x, pending)
		} else if r.lastCaught != nil {
			vm.lastError = r.lastCaught.snapshot()
		}
		vm.last.MemoryCharged = vm.limits.MaxMemory - r.memory
		if r.cancel != nil || r.releaseRequest != nil {
			if failure := r.stopContexts(err); failure != nil {
				v, err = Null(), failure
				vm.lastError = failure.snapshot()
			}
		}
		if r.restricted {
			vm.limits, vm.beforeRun = vm.beforeRun, Limits{}
		}
		*r = run{}
		if req != nil {
			req.finish(vm)
		}
		vm.release()
		if handle != nil {
			handle.finish()
		}
	}()
	r.deadline = contextDeadline(ctx)
	if req != nil && (vm.limits.Timeout > 0 || !req.directContext(ctx)) {
		r.checkRequest = true
		if end := contextDeadline(req.ctx); !end.IsZero() && (r.deadline.IsZero() || end.Before(r.deadline)) {
			r.deadline = end
		}
	}
	if d := vm.limits.Timeout; d > 0 || !r.deadline.IsZero() {
		start := time.Now()
		if d > 0 {
			if end := start.Add(d); r.deadline.IsZero() || end.Before(r.deadline) {
				r.deadline = end
			}
		}
		r.timeout = r.deadline.Sub(start)
	}
	r.poll()
	if r.narrowedArrays() {
		r.checkRunArrays()
	}
	v = fn(r).share()
	r.poll()
	return v, nil
}

func (r *run) stats() Stats {
	l := r.vm.limits
	return Stats{Steps: l.MaxSteps - max(0, r.steps), PeakDepth: r.peak, MemoryCharged: l.MaxMemory - r.memory, OutputBytes: l.MaxOutput - r.remaining, ModulesLoaded: r.loaded}
}

type run struct {
	concatBuf                strings.Builder
	columns                  [16]uint8
	fixed                    [5]constantEntry
	argv                     [3]Value
	memo                     *function
	frameBytes               int64
	deadline                 time.Time
	timeout                  time.Duration // effective allowance at admission, shared by nested calls
	active                   *Call
	nativeArgs               callbackRefs
	peak, loaded             int
	hooks                    map[magicKey]bool
	transient                transientRoots
	selfCycles               map[Value]bool // direct PHP cycles deferred to the end of this invocation
	loading                  map[string]bool
	linking                  map[*Program]bool
	vm                       *VM
	ctx                      context.Context
	cancel                   context.CancelFunc
	releaseRequest           context.CancelFunc
	steps, memory, remaining int64
	depth                    int
	regions                  int
	current                  *frame
	aborted                  *Error
	replay                   *pollReplay
	lastCaught               *Error
	request                  *Request
	observerFailed           bool
	checkRequest             bool
	restricted               bool
	argvBusy                 bool
	jsonNesting              uint16 // bounded by maxJSONNesting
	listHints                uint16 // total slots speculatively reserved for longer projections
	activeSerializer         *object
	nestedSerializers        map[*object]bool
}

// PHP polls the absolute deadline directly. Only compilation and Go
// callbacks that actually request a Context need a timer and Done channel.
// A nested callback must see the original deadline, never a fresh timeout.
func (r *run) context() context.Context {
	if r.vm.limits.Timeout > 0 && r.cancel == nil {
		r.ctx, r.cancel = newDeadlineContext(r.ctx, r.deadline)
	}
	return r.ctx
}

func newDeadlineContext(ctx context.Context, end time.Time) (context.Context, context.CancelFunc) {
	defer func() {
		if x := recover(); x != nil {
			panic(hostPanic("HostError", "Go context panic", x))
		}
	}()
	return requestctx.WithDeadline(ctx, end)
}

func (r *run) mustPoll() bool {
	return !r.deadline.IsZero() || r.ctx != context.Background() && r.ctx != context.TODO()
}

func (r *run) poll() {
	if p := r.replay; p != nil {
		p.left--
		if p.left == 0 {
			r.replay = nil
			if p.err != nil {
				panic(p.err)
			}
		}
		return
	}
	if e := r.pollFailure(); e != nil {
		panic(e)
	}
}

func (r *run) pollFailure() *Error {
	if r.aborted != nil {
		return r.aborted
	}
	err := contextStatusAt(r.ctx, r.deadline)
	if err == nil && r.checkRequest {
		err = contextStatusAt(r.request.ctx, r.deadline)
	}
	if err != nil {
		return cancelled(err)
	}
	return nil
}

// The time returned by a custom Context has no meaning when ok is false.
// Keep the zero value reserved for the absence of a deadline.
func contextDeadline(ctx context.Context) time.Time {
	d, err := readDeadline(ctx)
	if err != nil {
		panic(err)
	}
	return d
}

func contextPanic(err *error) {
	if x := recover(); x != nil {
		*err = hostPanic("HostError", "Go context panic", x)
	}
}

func readDeadline(ctx context.Context) (deadline time.Time, err error) {
	defer contextPanic(&err)
	d, ok := ctx.Deadline()
	if !ok {
		return time.Time{}, nil
	}
	if d.IsZero() {
		return time.Unix(0, 0), nil
	}
	return d, nil
}

func readContextError(ctx context.Context) (err error) {
	defer contextPanic(&err)
	return hostfault.Checked(ctx.Err())
}

// Checking the absolute deadline also works if a CPU-bound execution has
// not yielded a processor to the goroutine responsible for the context timer.
func contextStatus(ctx context.Context) error {
	if ctx == nil {
		return nil
	}
	d, err := readDeadline(ctx)
	if err != nil {
		return err
	}
	return contextStatusAt(ctx, d)
}

func contextStatusAt(ctx context.Context, deadline time.Time) error {
	if ctx != context.Background() && ctx != context.TODO() {
		if err := readContextError(ctx); err != nil {
			return err
		}
	}
	if !deadline.IsZero() && !time.Now().Before(deadline) {
		return context.DeadlineExceeded
	}
	return nil
}

func cancelled(err error) *Error {
	if _, ok := err.(*hostfault.Panic); ok {
		return &Error{Kind: "HostError", Message: "Go context panic", Cause: err, forced: true}
	}
	if e, ok := err.(*Error); ok && e != nil && e.forced {
		return e
	}
	// Only standard cancellation messages are public. Never call a custom
	// Err().Error() while reporting a context failure.
	message := context.Canceled.Error()
	if err == context.DeadlineExceeded {
		message = context.DeadlineExceeded.Error()
	}
	return &Error{Kind: "Cancelled", Message: message, Cause: err}
}

func checkContext(ctx context.Context, deadline time.Time) {
	if err := contextStatusAt(ctx, deadline); err != nil {
		panic(cancelled(err))
	}
}
func (r *run) step(n int64) {
	old := r.steps
	if n < 0 || n > old {
		r.steps = 0
		panic(r.budgetError(LimitSteps, old, n))
	}
	r.steps = old - n
	if old>>8 != r.steps>>8 {
		r.poll()
	}
}
func (r *run) alloc(n int) {
	if n < 0 || int64(n) > r.memory {
		panic(r.budgetError(LimitMemory, r.memory, int64(n)))
	}
	r.memory -= int64(n)
}

// Check multiplication before converting a count to bytes, especially
// on 32-bit hosts. A charge that cannot fit an int cannot be allocated.
func (r *run) allocItems(n, unit, base int) {
	if n < 0 || n > (int(^uint(0)>>1)-base)/unit {
		panic(r.budgetError(LimitMemory, r.memory, 1<<63-1))
	}
	r.alloc(n*unit + base)
}
func (r *run) entries(n int) {
	if n < 0 || n > r.vm.limits.MaxArray {
		r.arrayLimit("array size exceeded", 0, int64(n))
	}
	r.allocItems(n, 128, 64)
}
func (r *run) grow(a *array, k key) {
	if _, exists := a.find(k); !exists {
		r.newEntry(a)
	}
}

func (r *run) newEntry(a *array) {
	if len(a.items) >= r.vm.limits.MaxArray {
		r.arrayLimit("array size exceeded", int64(len(a.items)), 1)
	}
	r.alloc(128)
}
func (r *run) validate(v Value) {
	if err := r.vm.accept(v); err != nil {
		if e, ok := err.(*Error); ok && e.fatal() {
			panic(e)
		}
		fail("TypeError", "%v", err)
	}
	// Go may hold the only reference to a handle from a previous call.
	if v.kind >= KindArray && r.narrowedArrays() {
		scan := arrayScan{r: r}
		scan.value(v)
		scan.drain()
	}
}
func (r *run) output(s string) {
	if int64(len(s)) > r.remaining {
		panic(r.budgetError(LimitOutput, r.remaining, int64(len(s))))
	}
	r.remaining -= int64(len(s))
	n, err := writeOutput(r.vm.out, s)
	r.poll()
	if err == nil && n != len(s) {
		err = io.ErrShortWrite
	}
	if err != nil {
		panic(hostFailure("OutputError", "output write failed", err))
	}
	r.deliverError()
}

func writeOutput(w io.Writer, s string) (int, error) {
	defer func() {
		if cause := recover(); cause != nil {
			panic(hostPanic("OutputError", "output writer panic", cause))
		}
	}()
	return io.WriteString(w, s)
}

// Reset discards all PHP declarations, globals, constants and cached frames.
// Go function bindings, limits and output configuration are preserved. Old
// object and closure handles must not be passed to the reset VM.
func (vm *VM) Reset() error { return vm.reset(false) }

// ResetForReuse starts a new PHP session just like Reset. It may retain
// cleared storage for eight ordinary frames (up to 256 slots each, 1024
// in total), two completed generator frames (up to 32 slots each), up to
// 16 unaliased global cells and small session tables. The next execution
// is charged as a cold session.
// Use Reset to release this storage. Neither method resets Go callbacks.
func (vm *VM) ResetForReuse() error { return vm.reset(true) }

func (vm *VM) reset(reuse bool) error {
	if err := vm.ready(); err != nil {
		return err
	}
	if !vm.acquire() {
		return ErrBusy
	}
	defer vm.release()
	vm.last = Stats{}
	vm.resetAdaptive(reuse)
	vm.jsonError = jsonOK
	vm.lastError = nil
	if vm.diagnostics != nil {
		vm.diagnostics.stats = DiagnosticStats{}
	}
	vm.id = &owner{}
	// A failed link or case initializer may have deleted entries from
	// a much larger backing table. Reuse only monotone, small tables.
	// Project VMs repeatedly publish the same bounded subset of types
	// and paths. Reuse only cleared buckets, never declaration values.
	vm.initialClasses = nil
	if reuse && vm.project != nil && !vm.typeRollback && len(vm.classes) <= 1024 {
		clear(vm.classes)
	} else {
		vm.classes = resetTable(vm.classes, reuse && !vm.typeRollback)
	}
	vm.enums = resetTable(vm.enums, reuse && !vm.typeRollback)
	vm.typeRollback = false
	if reuse && vm.project != nil && len(vm.included) <= 1024 {
		clear(vm.included)
	} else {
		vm.included = resetTable(vm.included, reuse)
	}
	vm.loaders = nil
	if vm.fsys != nil {
		vm.fsys.files, vm.fsys.bytes = nil, 0
	}
	vm.globals = globalTable{more: resetTable(vm.globals.more, reuse)}
	vm.funcs = resetTable(vm.funcs, reuse)
	vm.consts = resetTable(vm.consts, reuse)
	vm.statics = resetTable(vm.statics, reuse)
	if reuse && len(vm.scratch) != 0 {
		vm.keepFrames()
	} else {
		vm.scratch = nil
		vm.cleared = nil
		clear(vm.finished[:])
	}
	vm.resetFields()
	vm.sortBuf = nil
	vm.spare = nil
	vm.memoBuf = nil
	vm.projections = nil
	vm.orderBuf = nil
	vm.lastFn = nil
	return nil
}

func resetTable[K comparable, V any](m map[K]V, reuse bool) map[K]V {
	if !reuse || len(m) > 16 {
		return nil
	}
	clear(m)
	return m
}

// Only ResetForReuse creates this storage. A VM used for a single
// session pays for neither idle frame pointers nor a free field list.
type reuseBuffers struct {
	// Each use starts at zero. Discard the pointer (not the contents)
	// on promotion to a PHP alias, including argument and capture paths.
	globals [16]*bindingCell
	active  int
	frames  [8]*frame
	fields  []*fieldState
}

// Keep only inert allocation buffers. Generators own separate suspended
// frames. Neither an active frame nor a pointer to session data is cached.
func (vm *VM) keepFrames() {
	if vm.cleared == nil {
		vm.cleared = new(reuseBuffers)
	}
	b := vm.cleared
	for i, cell := range b.globals[:b.active] {
		if cell.escaped {
			b.globals[i] = nil
		} else {
			*cell = bindingCell{}
		}
	}
	b.active = 0
	// A shallow invocation may leave deeper buffers untouched. Count
	// those against the same bound as the frames returned by this run.
	remaining := 1024
	for i, f := range vm.cleared.frames {
		if i < len(vm.scratch) && vm.scratch[i] != nil {
			f = vm.scratch[i]
		}
		if f == nil {
			continue
		}
		if f.r != nil || f.fn != nil || len(f.slots) != 0 || cap(f.slots) > min(remaining, 256) {
			vm.cleared.frames[i] = nil
			continue
		}
		// invokePHP clears the frame, live slots and argument scratch
		// space on every exit, including panic.
		remaining -= cap(f.slots)
		f.charged = 0
		vm.cleared.frames[i] = f
	}
	if cap(vm.scratch) <= 8 {
		clear(vm.scratch)
		vm.scratch = vm.scratch[:0]
	} else {
		vm.scratch = nil
	}
}

// Stats describes the most recent top-level execution, including failed runs.
// Steps includes estimated work for bulk operations. MemoryCharged measures
// interpreter budget usage, not Go heap bytes.
type Stats struct {
	Steps         int64
	PeakDepth     int
	MemoryCharged int64
	OutputBytes   int64
	ModulesLoaded int
}

// LastStats returns counters when no call is in progress.
func (vm *VM) LastStats() (Stats, error) {
	if !vm.acquire() {
		return Stats{}, ErrBusy
	}
	defer vm.release()
	return vm.last, nil
}

// WithTimeout sets a cooperative wall-clock deadline for each execution.
func WithTimeout(d time.Duration) Option { return WithLimits(Limits{Timeout: d}) }
func (r *run) checkDepth() {
	if r.depth >= r.vm.limits.MaxDepth {
		r.depthLimit("maximum call depth exceeded")
	}
}
func (r *run) enter() {
	r.depth++
	if r.depth > r.peak {
		r.peak = r.depth
	}
}
