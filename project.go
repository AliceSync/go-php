package php

import (
	"context"
	"fmt"
	"io/fs"
	"strings"

	"github.com/AliceSync/go-php/internal/hostfault"
)

// Project is an immutable class index and a set of optional link plans.
// Share it between VMs. No file is executed during preparation.
type Project struct {
	modules *Modules
	classes map[string]string
	units   map[*Program]*projectUnit
	linked  int
}

type projectUnit struct {
	deps []projectDep
	plan *classPlan
}
type projectDep struct {
	name, key string
	expected  *class
}

// ProjectStats describes the immutable index. A prelinked type can still
// fall back to runtime linking if an autoloader supplies a different base.
type ProjectStats struct{ Files, Types, PrelinkedTypes int }

func (p *Project) Stats() ProjectStats {
	if p == nil || p.modules == nil {
		return ProjectStats{}
	}
	return ProjectStats{len(p.modules.files), len(p.classes), p.linked}
}

// Modules returns the original portable module set for storage or sealing.
// Call Prepare after loading it to rebuild the process-local index.
func (p *Project) Modules() *Modules {
	if p == nil {
		return nil
	}
	return p.modules
}

// HasFile checks the exact canonical path without opening a filesystem.
func (m *Modules) HasFile(name string) bool { return m != nil && m.files[name] != nil }
func (p *Project) HasFile(name string) bool { return p.Modules().HasFile(name) }

// ClassFile looks up top-level class, interface, trait and enum declarations.
func (p *Project) ClassFile(name string) (string, bool) {
	if p == nil {
		return "", false
	}
	file, ok := p.classes[lower(strings.TrimPrefix(name, "\\"))]
	return file, ok
}

// WithProject installs the project's modules and class index. The last
// WithModules or WithProject option wins. PHP autoloaders run first.
func WithProject(p *Project) Option {
	return func(vm *VM) { vm.project = p; vm.modules = p.Modules() }
}

const (
	maxProjectFiles  = 16384
	maxProjectSource = 32 << 20
	maxProjectTypes  = 1 << 17
)

// CompileProject snapshots all regular .php files below the root of a
// trusted FS, without following directory-entry symlinks. Use CompileFS
// and Modules.Prepare for an explicit allowlist or other extensions.
func CompileProject(ctx context.Context, fsys fs.FS) (*Project, error) {
	if fsys == nil {
		return nil, fmt.Errorf("nil project filesystem")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := contextStatus(ctx); err != nil {
		return nil, err
	}
	m := &Modules{files: map[string]*Program{}}
	left := int64(maxProjectSource)
	err := walkProject(fsys, func(name string, d fs.DirEntry, err error) error {
		if err != nil {
			return hostfault.Checked(err)
		}
		if err = contextStatus(ctx); err != nil {
			return err
		}
		if d.IsDir() {
			if len(name) > 4096 || strings.Count(name, "/") > 128 {
				return fmt.Errorf("project directory depth or length: %w", ErrLimit)
			}
			return nil
		}
		if !d.Type().IsRegular() || !strings.HasSuffix(name, ".php") {
			return nil
		}
		if !validFile(name) || m.HasFile(name) {
			return fmt.Errorf("invalid or duplicate project path %q", name)
		}
		if len(m.files) >= maxProjectFiles {
			return fmt.Errorf("project file count: %w", ErrLimit)
		}
		src, found, err := readModule(ctx, fsys, name, min(left, int64(maxSource)), nil)
		if err != nil {
			return fmt.Errorf("%s: %w", name, hostfault.Checked(err))
		}
		if !found {
			return fmt.Errorf("%s: %w", name, fs.ErrNotExist)
		}
		left -= int64(len(src))
		p, err := CompileFileContext(ctx, name, src)
		if err != nil {
			return err
		}
		p.main.module = true
		m.files[name] = p
		return nil
	})
	if err != nil {
		return nil, err
	}
	return m.Prepare(ctx)
}

// A custom FS may panic during Stat, ReadDir or entry inspection.
func walkProject(fsys fs.FS, visit fs.WalkDirFunc) (err error) {
	defer func() {
		if x := recover(); x != nil {
			err = hostPanic("HostError", "project filesystem panic", x)
		}
	}()
	return fs.WalkDir(fsys, ".", visit)
}

// Prepare builds the class map in path order. Ambiguous class names are
// rejected. External dependencies can be supplied later by SPL or WithFS.
func (m *Modules) Prepare(ctx context.Context) (*Project, error) {
	if m == nil {
		return nil, fmt.Errorf("nil modules")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := contextStatus(ctx); err != nil {
		return nil, err
	}
	if len(m.files) > maxProjectFiles {
		return nil, fmt.Errorf("project file count: %w", ErrLimit)
	}
	names := m.names()
	p := &Project{modules: m, classes: make(map[string]string), units: make(map[*Program]*projectUnit)}
	left := maxProjectTypes
	for _, name := range names {
		if err := contextStatus(ctx); err != nil {
			return nil, err
		}
		file := m.files[name]
		// Keep delayed, unconditional declarations in the autoload
		// index, but never publish them in the file's initial batch.
		defs := file.classes
		for i, ins := range file.main.code {
			if i&1023 == 1023 {
				if err := contextStatus(ctx); err != nil {
					return nil, err
				}
			}
			if ins.op == opDeclareType {
				if len(defs) == len(file.classes) {
					defs = append([]*classDef(nil), defs...)
				}
				defs = append(defs, ins.aux.(*classDef))
			}
		}
		for _, d := range defs {
			key := lower(d.name)
			if prev, ok := p.classes[key]; ok {
				return nil, &Error{Kind: "CompileError", File: name, Line: d.line, Message: fmt.Sprintf("duplicate type %s (also in %s)", d.name, prev)}
			}
			if builtinClasses[key] != nil || reservedType(key) {
				return nil, &Error{Kind: "CompileError", File: name, Line: d.line, Message: "reserved type " + d.name}
			}
			left -= 1 + len(d.interfaces) + len(d.traits)
			if left < 0 {
				return nil, fmt.Errorf("project dependency count: %w", ErrLimit)
			}
			p.classes[key] = name
		}
		if len(file.classes) == 0 {
			continue
		}
		p.units[file] = &projectUnit{deps: dependencies(file.classes), plan: file.classesPlan}
	}
	// Limit speculative work independently from the input's opcode budget.
	// Visiting a cycle or an open graph simply disables sharing for that path.
	left = 32 << 20
	seen := make(map[*Program]bool, len(p.units))
	var visit func(*Program, int) *classPlan
	visit = func(file *Program, depth int) *classPlan {
		u := p.units[file]
		if u == nil || depth > 128 || contextStatus(ctx) != nil {
			return nil
		}
		if u.plan != nil || seen[file] {
			return u.plan
		}
		seen[file] = true
		if left <= 0 || !file.shareable(false) {
			return nil
		}
		for i := range u.deps {
			dep := &u.deps[i]
			parent := visit(m.files[p.classes[dep.key]], depth+1)
			if parent == nil {
				return nil
			}
			if parent.singleKey == dep.key {
				dep.expected = parent.single
			} else {
				dep.expected = parent.types[dep.key]
			}
			if dep.expected == nil {
				return nil
			}
		}
		if left > 0 {
			u.plan = file.linkPlan(ctx, u.deps)
			if u.plan != nil {
				left -= int(u.plan.memory) + 256 + 64*len(u.deps)
			}
		}
		return u.plan
	}
	for _, name := range names {
		if q := visit(m.files[name], 0); q != nil {
			p.linked += len(m.files[name].classes)
		}
		if err := contextStatus(ctx); err != nil {
			return nil, err
		}
	}
	return p, nil
}

// Preserve declaration order and the first spelling of every dependency.
// Internal forward references are resolved by the ordinary file linker.
func dependencies(defs []*classDef) []projectDep {
	seen := make(map[string]bool, len(defs))
	for _, d := range defs {
		seen[lower(d.name)] = true
	}
	var deps []projectDep
	add := func(name string) {
		key := lower(name)
		if seen[key] || builtinClasses[key] != nil {
			return
		}
		seen[key] = true
		deps = append(deps, projectDep{name: name, key: key})
	}
	for _, d := range defs {
		if d.parent != "" {
			add(d.parent)
		}
		for _, s := range d.interfaces {
			add(s)
		}
		for _, s := range d.traits {
			add(s)
		}
	}
	return deps
}

// Resolve the entire external set before publishing any declaration. SPL
// callbacks may execute arbitrary PHP, including another load of this file.
func (r *run) resolveDeps(file *Program, defs []*classDef) *classPlan {
	var deps []projectDep
	var plan *classPlan
	var u *projectUnit
	if file != nil {
		plan = file.classesPlan
		if p := r.vm.project; p != nil {
			u = p.units[file]
		}
	}
	if u != nil {
		deps, plan = u.deps, u.plan
	} else if plan == nil {
		deps = dependencies(defs)
	}
	if len(deps) == 0 {
		return plan
	}
	if file != nil && r.linking[file] {
		fail("Error", "cyclic module dependency %s", file.main.file)
	}
	active := false
	for _, dep := range deps {
		actual := r.vm.classNamed(dep.key)
		if actual == nil {
			if !active {
				// Do not run a loader for a batch which already conflicts. The
				// normal linker will diagnose the original failure. It rechecks
				// before publication even if a loader declares conflicting symbols.
				if file != nil {
					for _, fn := range file.funcs {
						key := lower(fn.name)
						if r.vm.hasFunction(key) {
							return nil
						}
					}
				}
				for _, d := range defs {
					key := lower(d.name)
					if r.vm.classNamed(key) != nil || reservedType(key) {
						return nil
					}
				}
			}
			if !active && file != nil {
				table(&r.linking)[file] = true
				active = true
				defer delete(r.linking, file)
			}
			actual = r.autoload(dep.name, dep.key)
			if actual == nil {
				return nil
			}
		}
		if actual != dep.expected {
			plan = nil
		}
	}
	return plan
}
