package php

import (
	"sort"
	"strings"
	"sync"
	"time"
)

// ProfileStats accumulates completed activations. Total and MemoryCharged
// include nested PHP calls. Only Self and SelfMemoryCharged are additive.
// Resumes includes close, send and throw operations on live generators.
type ProfileStats struct {
	Calls, Resumes                   uint64
	Total, Self                      time.Duration
	MemoryCharged, SelfMemoryCharged int64
}

// ProfileEntry identifies a definition. Class and file aggregates omit
// Function and Line. Functions starting on the same line with the same
// class and name (e.g. two closures) share a row.
type ProfileEntry struct {
	File, Class, Function string
	Line                  int
	ProfileStats
}

// Profile is detached from the collector. Overflow combines symbols beyond
// capacity or longer than 1024 bytes. They do not appear in the slices.
type Profile struct {
	Functions, Classes, Files []ProfileEntry
	Overflow                  ProfileStats
}

type profileKey struct {
	file, class, name string
	line              int
}

// Profiler is a bounded collector shared by any number of VMs. Do not
// copy it after first use. Its zero value collects up to 4096 symbols.
type Profiler struct {
	mu       sync.Mutex
	capacity int
	rows     map[profileKey]*ProfileStats
	overflow ProfileStats
}

// NewProfiler selects a maximum number of distinct definitions. A value
// below 1 uses the default. The collector never stores PHP arguments.
func NewProfiler(maxFunctions int) *Profiler { return &Profiler{capacity: maxFunctions} }

// WithProfiler records every PHP activation on an unoptimized VM. It
// includes time spent in host callbacks, attributed to the PHP caller.
func WithProfiler(p *Profiler) Option {
	return func(vm *VM) {
		if p != nil {
			vm.observation().prof = p
		}
	}
}

func (s *ProfileStats) add(d ProfileStats) {
	s.Calls += d.Calls
	s.Resumes += d.Resumes
	s.Total += d.Total
	s.Self += d.Self
	s.MemoryCharged += d.MemoryCharged
	s.SelfMemoryCharged += d.SelfMemoryCharged
}

func (p *Profiler) record(f *frame, cost ProfileStats) {
	key := profileKey{file: f.fn.file, name: f.fn.name, line: f.fn.line}
	if f.class != nil {
		key.class = f.class.name
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(key.file) > 1024 || len(key.class) > 1024 || len(key.name) > 1024 {
		p.overflow.add(cost)
		return
	}
	row := p.rows[key]
	if row == nil {
		capacity := p.capacity
		if capacity <= 0 {
			capacity = 4096
		}
		if len(p.rows) >= capacity {
			p.overflow.add(cost)
			return
		}
		// A name may be a short substring of a much larger source file.
		key.file, key.class, key.name = strings.Clone(key.file), strings.Clone(key.class), strings.Clone(key.name)
		row = new(ProfileStats)
		table(&p.rows)[key] = row
	}
	row.add(cost)
}

// Reset discards the accumulated samples. In-flight activations are
// accounted at exit. Resetting a VM does not reset its collector.
func (p *Profiler) Reset() {
	p.mu.Lock()
	p.rows = nil
	p.overflow = ProfileStats{}
	p.mu.Unlock()
}

// Snapshot returns a consistent copy ordered by file, class, function and
// line. Pending frames are excluded until they exit or suspend.
func (p *Profiler) Snapshot() Profile {
	p.mu.Lock()
	s := Profile{Functions: make([]ProfileEntry, 0, len(p.rows)), Overflow: p.overflow}
	for k, v := range p.rows {
		s.Functions = append(s.Functions, ProfileEntry{File: k.file, Class: k.class, Function: k.name, Line: k.line, ProfileStats: *v})
	}
	p.mu.Unlock()
	sort.Slice(s.Functions, func(i, j int) bool {
		a, b := s.Functions[i], s.Functions[j]
		if a.File != b.File {
			return a.File < b.File
		}
		if a.Class != b.Class {
			return a.Class < b.Class
		}
		if a.Function != b.Function {
			return a.Function < b.Function
		}
		return a.Line < b.Line
	})
	for _, e := range s.Functions {
		if n := len(s.Files); n == 0 || s.Files[n-1].File != e.File {
			s.Files = append(s.Files, ProfileEntry{File: e.File})
		}
		s.Files[len(s.Files)-1].add(e.ProfileStats)
		if e.Class != "" {
			if n := len(s.Classes); n == 0 || s.Classes[n-1].File != e.File || s.Classes[n-1].Class != e.Class {
				s.Classes = append(s.Classes, ProfileEntry{File: e.File, Class: e.Class})
			}
			s.Classes[len(s.Classes)-1].add(e.ProfileStats)
		}
	}
	return s
}

// The stack is private to a VM even when its collector or option is shared.
// It must not retain a frame or a context across yield, Reset or pool reuse.
type inspection struct {
	prof   *Profiler
	debug  *debugConfig
	stack  []activation
	action DebugAction
	depth  int
}

type activation struct {
	start              time.Time
	child              time.Duration
	memory, childBytes int64
	lastLine, lastPC   int
}

func (vm *VM) observation() *inspection {
	if vm.inspect == nil {
		vm.inspect = new(inspection)
	}
	return vm.inspect
}

func (i *inspection) enter(memory int64) {
	a := activation{lastPC: -1, memory: memory}
	if i.prof != nil {
		a.start = time.Now()
	}
	if len(i.stack) == 0 {
		i.action = DebugContinue
		if i.debug != nil && i.debug.entry {
			i.action = DebugStep
		}
	}
	i.stack = append(i.stack, a)
}

func (i *inspection) leave(f *frame) {
	n := len(i.stack) - 1
	a := i.stack[n]
	i.stack = i.stack[:n]
	if i.prof == nil {
		return
	}
	total := time.Since(a.start)
	memory := a.memory - f.r.memory
	if n > 0 {
		i.stack[n-1].child += total
		i.stack[n-1].childBytes += memory
	}
	cost := ProfileStats{
		Total: total, Self: total - a.child,
		MemoryCharged: memory, SelfMemoryCharged: memory - a.childBytes,
	}
	if f.gen == nil {
		cost.Calls = 1
	} else {
		cost.Resumes = 1
	}
	i.prof.record(f, cost)
}
