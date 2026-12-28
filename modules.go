package php

import (
	"context"
	"fmt"
	"io"
	"io/fs"
	"path"
	"sort"
	"strings"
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
		f, err := fsys.Open(n)
		if err != nil {
			return "", err
		}
		defer f.Close()
		b, err := io.ReadAll(io.LimitReader(f, maxSource+1))
		if err != nil {
			return "", err
		}
		if len(b) > maxSource {
			return "", fmt.Errorf("%s: %w: source too large", n, ErrLimit)
		}
		return string(b), nil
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

// WithModules grants access to this fixed set of source modules. The VM
// never opens paths supplied by PHP or falls back to the operating system.
func WithModules(m *Modules) Option { return func(vm *VM) { vm.modules = m } }

// RunFile loads a named entry point from WithModules. As with require, a
// module that completes without an explicit return produces integer 1.
func (vm *VM) RunFile(ctx context.Context, name string) (Value, error) {
	return vm.execute(ctx, func(r *run) Value {
		if !validFile(name) {
			fail("Error", "invalid module name")
		}
		return r.load(nil, name, false)
	})
}
func (r *run) load(caller *frame, name string, once bool) Value {
	r.poll()
	if len(name) == 0 || len(name) > 4096 || strings.HasPrefix(name, "/") || strings.ContainsAny(name, "\\:\x00") {
		fail("Error", "invalid require path")
	}
	mods := r.vm.modules
	if mods == nil {
		fail("Error", "require is disabled without WithModules")
	}
	// Logical root names win for bare paths, including __DIR__ expansions.
	// Explicit ./ and ../ are always relative to the requesting module.
	direct := path.Clean(name)
	local := direct
	if caller != nil && validFile(caller.fn.file) {
		local = path.Join(path.Dir(caller.fn.file), name)
	}
	explicit := strings.HasPrefix(name, "./") || strings.HasPrefix(name, "../")
	resolved := direct
	if explicit || mods.files[direct] == nil {
		resolved = local
	}
	if !validFile(resolved) {
		fail("Error", "require path outside the module set")
	}
	p := mods.files[resolved]
	if p == nil {
		fail("Error", "required module %q was not registered", resolved)
	}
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
