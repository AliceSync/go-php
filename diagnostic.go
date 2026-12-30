package php

import "context"

// DiagnosticLevel is a bit mask. These are interpreter events, not PHP
// error_reporting constants.
type DiagnosticLevel uint8

const (
	DiagnosticWarning DiagnosticLevel = 1 << iota
	DiagnosticNotice
)

func (l DiagnosticLevel) String() string {
	switch l {
	case DiagnosticWarning:
		return "Warning"
	case DiagnosticNotice:
		return "Notice"
	}
	return "Unknown"
}

// DiagnosticCategory is a bit mask. An individual event has one category.
type DiagnosticCategory uint32

const (
	DiagnosticUndefinedVariable DiagnosticCategory = 1 << iota
	DiagnosticUndefinedKey
	DiagnosticInvalidOffset
	DiagnosticUndefinedProperty
	DiagnosticMissingInclude
	DiagnosticArrayToString
	DiagnosticDynamicProperty
	DiagnosticCountRecursion
	DiagnosticNonNumeric
	DiagnosticTrimRange
	DiagnosticInvalidArrayValue
	DiagnosticIndirectModification
	DiagnosticByReference
	DiagnosticLossyConversion
	DiagnosticDeprecatedNull
	DiagnosticFormatPrecision
	DiagnosticNumericCast
)

func (c DiagnosticCategory) String() string {
	switch c {
	case DiagnosticUndefinedVariable:
		return "Undefined variable"
	case DiagnosticUndefinedKey:
		return "Undefined array key"
	case DiagnosticInvalidOffset:
		return "Invalid offset"
	case DiagnosticUndefinedProperty:
		return "Undefined property"
	case DiagnosticMissingInclude:
		return "Included file not found"
	case DiagnosticArrayToString:
		return "Array to string conversion"
	case DiagnosticDynamicProperty:
		return "Dynamic property created"
	case DiagnosticCountRecursion:
		return "Recursion detected"
	case DiagnosticNonNumeric:
		return "Non-numeric value encountered"
	case DiagnosticTrimRange:
		return "Invalid character range"
	case DiagnosticInvalidArrayValue:
		return "Unsupported array member type"
	case DiagnosticIndirectModification:
		return "Indirect modification has no effect"
	case DiagnosticByReference:
		return "Argument should be passed by reference"
	case DiagnosticLossyConversion:
		return "Lossy scalar conversion"
	case DiagnosticDeprecatedNull:
		return "Null passed to a non-nullable scalar parameter"
	case DiagnosticNumericCast:
		return "Value cannot be represented in numeric format"
	case DiagnosticFormatPrecision:
		return "Floating-point precision truncated"
	}
	return "Unknown diagnostic"
}

// Diagnostic is an immutable-by-value, redacted notification. File is
// empty unless explicitly enabled. Error never includes a path or data.
type Diagnostic struct {
	Level    DiagnosticLevel
	Category DiagnosticCategory
	Line     int
	File     string `json:"-"`
}

func (d Diagnostic) Error() string { return d.Level.String() + ": " + d.Category.String() }

// DiagnosticConfig controls optional interpreter notifications.
// A zero Levels or Categories mask accepts all. Promote raises a catchable
// RuntimeException for selected levels after filtering. MaxEvents limits
// calls to Observe, never promotions. Values <=0 select 64, capped at 4096.
// The observer runs synchronously without access to the active Call.
// Do not reenter the VM or block. A panic causes a hard stop.
type DiagnosticConfig struct {
	Levels      DiagnosticLevel
	Categories  DiagnosticCategory
	Promote     DiagnosticLevel
	MaxEvents   int
	IncludeFile bool
	Observe     func(context.Context, Diagnostic)
}

// DiagnosticStats counts selected diagnostics from the latest execution.
// Warnings and Notices include all matching events, even dropped callbacks.
// Promoted counts conversions to PHP exceptions.
type DiagnosticStats struct {
	Warnings int64
	Notices  int64
	Dropped  int64
	Promoted int64
}

type diagnosticState struct {
	config DiagnosticConfig
	stats  DiagnosticStats
}

// WithDiagnostics enables PHP diagnostics and selects baseline execution
// to preserve each read. An empty configuration only counts events.
func WithDiagnostics(cfg DiagnosticConfig) Option {
	if cfg.MaxEvents <= 0 {
		cfg.MaxEvents = 64
	}
	cfg.MaxEvents = min(cfg.MaxEvents, 4096)
	return func(vm *VM) {
		vm.diagnostics = &diagnosticState{config: cfg}
	}
}

// LastDiagnostics returns the latest execution's counters. When diagnostics
// are disabled or the VM has been reset, all counters are zero.
func (vm *VM) LastDiagnostics() (DiagnosticStats, error) {
	if !vm.acquire() {
		return DiagnosticStats{}, ErrBusy
	}
	defer vm.release()
	if d := vm.diagnostics; d != nil {
		return d.stats, nil
	}
	return DiagnosticStats{}, nil
}

func (r *run) diagnose(category DiagnosticCategory) {
	d := r.vm.diagnostics
	if d == nil {
		return
	}
	cfg := &d.config
	level := DiagnosticWarning
	if category == DiagnosticDynamicProperty || category == DiagnosticIndirectModification || category == DiagnosticLossyConversion || category == DiagnosticDeprecatedNull || category == DiagnosticFormatPrecision {
		level = DiagnosticNotice
	}
	if cfg.Levels != 0 && cfg.Levels&level == 0 || cfg.Categories != 0 && cfg.Categories&category == 0 {
		return
	}
	s := &d.stats
	if level == DiagnosticWarning {
		s.Warnings++
	} else {
		s.Notices++
	}
	notify := cfg.Observe != nil
	if notify && s.Notices+s.Warnings > int64(cfg.MaxEvents) {
		s.Dropped++
		notify = false
	}
	if !notify && cfg.Promote&level == 0 {
		return
	}
	event := Diagnostic{Level: level, Category: category}
	if f := r.current; f != nil {
		event.Line = f.line
		if cfg.IncludeFile {
			event.File = f.fn.file
		}
	}
	if notify {
		r.poll()
		r.notifyDiagnostic(cfg.Observe, event)
		r.poll()
	}
	if cfg.Promote&level != 0 {
		r.alloc(256)
		s.Promoted++
		panic(&Error{Kind: "RuntimeException", Code: int64(category), Message: category.String(), Cause: event})
	}
}

func (r *run) notifyDiagnostic(observe func(context.Context, Diagnostic), event Diagnostic) {
	active := r.active
	r.active = nil
	defer func() {
		r.active = active
		if x := recover(); x != nil {
			panic(hostPanic("HostError", "Go diagnostic observer panic", x))
		}
	}()
	observe(r.context(), event)
}

// Local slots start as null on the fast path. Only diagnostics need to
// distinguish a never-assigned variable from an explicitly assigned null.
func (f *frame) markUndefined() {
	for _, slot := range f.fn.vars {
		f.slots[slot] = Value{kind: kindUndefined}
	}
}

func (f *frame) diagnoseReads(x *instruction) {
	check := func(slot int) {
		if f.slots[slot].target().kind == kindUndefined {
			f.r.diagnose(DiagnosticUndefinedVariable)
		}
	}
	switch x.op {
	case opLoad:
		if !x.quiet {
			check(x.b)
		}
	case opCount:
		check(x.b)
	case opBranchLT, opBranchLE:
		check(x.b)
		if x.c >= 0 {
			check(x.c)
		}
	case opAddSlot:
		check(x.b)
		check(x.a)
	case opIncSlot:
		check(x.a)
	case opInc:
		if l := x.aux.(*place); len(l.path) == 0 {
			check(l.base)
		}
	case opUpdate:
		if l := x.aux.(*updateSite).target; len(l.path) == 0 {
			check(l.base)
		}
	}
}

// Plain LOAD has no serialized quiet flag. Recover it from the consuming
// instruction for both compiled programs and verified version-1 images.
// Temporaries are allocated in increasing order. empty($x) reserves its
// result before evaluating its operand, while !$x allocates it afterwards.
// A reverse pass carries the flag only to the most recent producer.
func (f *function) markQuietLoads(g *compileGuard) {
	var local [64]bool
	var quiet []bool
	for pc := len(f.code) - 1; pc >= 0; pc-- {
		if pc&255 == 0 {
			g.poll()
		}
		x := &f.code[pc]
		if quiet != nil && (operandShape[x.op][0] == 't' || x.op == opMove) {
			if x.op == opLoad {
				x.quiet = quiet[x.a]
			}
			quiet[x.a] = false
		}
		switch {
		case x.op == opIsset || x.op == opNotNull || x.op == opPropTest,
			x.op == opIndex && x.aux == true, x.op == opProp && x.c != 0,
			x.op == opUnary && x.aux == "!" && x.a < x.b:
			if quiet == nil {
				if f.size <= len(local) {
					quiet = local[:f.size]
				} else {
					quiet = make([]bool, f.size)
				}
			}
			quiet[x.b] = true
		}
	}
}
