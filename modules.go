package php

import (
	"context"
	"fmt"
	"io/fs"
	"path"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/AliceSync/go-php/internal/hostfault"
)

// Modules is an immutable set of precompiled scripts. It can be shared across
// VMs. Loaded-file state, globals and declarations live in individual VMs.
type Modules struct{ files map[string]*Program }

func validFile(name string) bool {
	return len(name) <= 4096 && name != "." && fs.ValidPath(name) && !strings.ContainsAny(name, "\\:\x00")
}

// CompileModules snapshots the supplied source strings. Names are canonical
// slash-separated paths relative to the virtual root, never host paths.
func CompileModules(files map[string]string) (*Modules, error) {
	names := make([]string, 0, len(files))
	for n := range files {
		names = append(names, n)
	}
	sort.Strings(names)
	return compileSet(names, func(n string) (string, error) { return files[n], nil })
}

// CompileFS reads only the explicitly listed files at setup time. Prefer
// embed.FS. The host must trust fsys and how it handles symlinks. Neither
// the filesystem nor file handles are retained in the returned Modules.
func CompileFS(fsys fs.FS, names ...string) (*Modules, error) {
	if fsys == nil {
		return nil, fmt.Errorf("nil module filesystem")
	}
	return compileSet(names, func(n string) (string, error) {
		src, found, err := readModule(context.Background(), fsys, n, maxSource, nil)
		if err != nil {
			return "", fmt.Errorf("%s: %w", n, hostfault.Checked(err))
		}
		if !found {
			return "", &fs.PathError{Op: "open", Path: n, Err: fs.ErrNotExist}
		}
		return src, nil
	})
}
func compileSet(names []string, read func(string) (string, error)) (*Modules, error) {
	m := &Modules{files: make(map[string]*Program, len(names))}
	for _, name := range names {
		if !validFile(name) || m.files[name] != nil {
			return nil, fmt.Errorf("invalid or duplicate module path %q", name)
		}
		src, err := read(name)
		if err != nil {
			return nil, err
		}
		p, err := CompileFile(name, src)
		if err != nil {
			return nil, err
		}
		p.main.module = true
		m.files[name] = p
	}
	return m, nil
}

// WithModules grants access to a fixed set of precompiled modules.
// Only WithFS can grant access to additional files at execution time.
func WithModules(m *Modules) Option { return func(vm *VM) { vm.project = nil; vm.modules = m } }

// RunFile loads a named entry point from WithModules or WithFS. As with require, a
// module that completes without an explicit return produces integer 1.
func (vm *VM) RunFile(ctx context.Context, name string) (Value, error) {
	return vm.execute(ctx, func(r *run) Value { return r.runFile(name) })
}

func (r *run) runFile(name string) Value {
	if !validFile(name) {
		fail("Error", "invalid module name")
	}
	return r.load(nil, name, false)
}
func (r *run) load(caller *frame, name string, once bool) Value {
	return r.loadModule(caller, name, once, false)
}

// Resolve canonical root names without normalization. These keys have
// already been validated both at compilation and during image loading.
func (r *run) loadModule(caller *frame, name string, once, optional bool) Value {
	r.poll()
	if len(name) == 0 || len(name) > 4096 {
		fail("Error", "invalid require path")
	}
	mods := r.vm.modules
	var p *Program
	if mods != nil {
		p = mods.files[name]
	}
	// Cached source keys passed the same canonical path validation as
	// static modules. A hit needs no path cleaning or directory join.
	if p == nil && r.vm.fsys != nil {
		p = r.vm.fsys.files[name]
	}
	if p == nil {
		p = r.findModule(caller, name)
		if p == nil {
			if optional {
				r.diagnose(DiagnosticMissingInclude)
				return Bool(false)
			}
			if mods == nil && r.vm.fsys == nil {
				fail("Error", "require is disabled without WithModules or WithFS")
			}
			fail("Error", "required module %q was not registered", name)
		}
	}
	resolved := p.main.file
	if once && r.vm.included[resolved] {
		return Bool(true)
	}
	r.checkDepth()
	r.link(p)
	if r.vm.included == nil {
		r.vm.included = map[string]bool{}
	}
	r.vm.included[resolved] = true
	r.loaded++
	var sc scope
	if caller != nil {
		sc = scope{self: caller.self, class: caller.class, called: caller.called}
	}
	return r.invoke(p.main, sc, arguments{}, caller, true)
}

// Bare paths search the virtual root first and then the caller's
// directory. Explicit relative paths only search the caller's directory.
// Reject prohibited syntax before Clean can erase it.
func modulePaths(file, name string) (first, relative string, valid bool) {
	if !utf8.ValidString(name) || strings.HasPrefix(name, "/") || strings.ContainsAny(name, "\\:\x00") {
		return "", "", false
	}
	root := path.Clean(name)
	relative = root
	if validFile(file) {
		relative = path.Join(path.Dir(file), name)
	}
	if relative != root && !strings.HasPrefix(name, "./") && !strings.HasPrefix(name, "../") && validFile(root) {
		first = root
	}
	return first, relative, true
}

func (r *run) findModule(caller *frame, name string) *Program {
	var file string
	if caller != nil {
		file = caller.fn.file
	}
	first, relative, valid := modulePaths(file, name)
	if !valid {
		fail("Error", "invalid require path")
	}
	if first != "" {
		if p := r.moduleAt(first); p != nil {
			return p
		}
	}
	if !validFile(relative) {
		fail("Error", "require path outside the module set")
	}
	return r.moduleAt(relative)
}

func (r *run) moduleAt(name string) *Program {
	if mods := r.vm.modules; mods != nil {
		if p := mods.files[name]; p != nil {
			return p
		}
	}
	if src := r.vm.fsys; src != nil {
		return src.compile(r, name)
	}
	return nil
}

// Including a file borrows the calling scope. Variables not present in
// the caller's static slot list are kept for subsequent nested includes.
func (f *frame) includeRef(name string) Value {
	if slot, ok := f.fn.vars[name]; ok {
		cell := &f.slots[slot]
		if cell.kind != kindRef {
			val := *cell
			*cell = Value{kind: kindRef, data: &val}
		}
		return *cell
	}
	if f.parent != nil {
		return f.parent.includeRef(name)
	}
	if f.main {
		return f.r.vm.global(name)
	}
	if f.extra == nil {
		f.extra = map[string]Value{}
	}
	if v, ok := f.extra[name]; ok {
		return v
	}
	f.r.alloc(96)
	v := Value{kind: kindRef, data: &Value{kind: kindUndefined}}
	f.extra[name] = v
	return v
}
func (f *frame) includeBind(name string, v Value) Value {
	if v.kind != kindRef {
		tmp := v
		v = Value{kind: kindRef, data: &tmp}
	}
	if slot, ok := f.fn.vars[name]; ok {
		f.rebind(slot, v)
		return v
	}
	if f.parent != nil {
		return f.parent.includeBind(name, v)
	}
	if f.main {
		f.r.vm.globals.lookup(name).dropBinding()
		f.r.vm.globals.bind(name, v)
		return v
	}
	if f.extra == nil {
		f.extra = map[string]Value{}
	}
	f.extra[name].dropBinding()
	f.extra[name] = v
	return v
}
