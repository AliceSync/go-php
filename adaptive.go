package php

// WithAdaptive controls VM-local inline caches for repeated object
// operations. WithOptimizations(false) always disables them.
func WithAdaptive(enabled bool) Option {
	return func(vm *VM) { vm.noAdaptive = !enabled }
}

// AdaptiveStats counts guarded hits and installed specializations since
// the last Reset. A miss always uses ordinary dispatch or resolution.
type AdaptiveStats struct {
	Methods, Properties, TypeChecks, Installs uint64
}

func (vm *VM) AdaptiveStats() (AdaptiveStats, error) {
	if !vm.acquire() {
		return AdaptiveStats{}, ErrBusy
	}
	defer vm.release()
	if vm.adaptive == nil {
		return AdaptiveStats{}, nil
	}
	return vm.adaptive.stats, nil
}

// Never patch a shared function or its instruction stream. Only VM-local
// metadata may contain class pointers. Bounded and cleared at session exit.
type adaptiveCache struct {
	entries [16]adaptiveEntry
	stats   AdaptiveStats
}

type adaptiveEntry struct {
	site                 *instruction
	class, scope, called *class
	field                *field
	index                int
}

func (vm *VM) adaptiveSite(pc int) *adaptiveEntry {
	if vm.noAdaptive || vm.noFast || vm.typeRollback {
		return nil
	}
	bucket := pc & 15
	if vm.heat[bucket] < 7 {
		vm.heat[bucket]++
		return nil
	}
	if vm.adaptive == nil {
		vm.adaptive = new(adaptiveCache)
	}
	return &vm.adaptive.entries[bucket]
}

func (f *frame) cachedProperty(v Value, name string, quiet bool, site *instruction, pc int) Value {
	if v.kind == KindObject {
		vm := f.r.vm
		if e := vm.adaptiveSite(pc + 5); e != nil {
			o := v.obj()
			if e.site == site && e.class == o.class && e.scope == f.class && e.index < len(o.order) {
				cell := o.order[e.index]
				// An unset may have shifted slots or detached aliases. Never retain
				// the cell or the object itself. Uninitialized reads need normal errors.
				if cell.name == e.field.storage && cell.cell.kind != kindUndefined {
					vm.adaptive.stats.Properties++
					return cell.cell.read()
				}
			}
			if len(name) > 0 && name[0] != 0 {
				if m := propertyField(o, name, f); m != nil && !m.static && m.access == "public" {
					// Only probe short layouts. Larger objects already have a slot map.
					for i := 0; i < min(len(o.order), 8); i++ {
						cell := o.order[i]
						if cell.name == m.storage && cell.cell.kind != kindUndefined {
							*e = adaptiveEntry{site: site, class: o.class, scope: f.class, field: m, index: i}
							vm.adaptive.stats.Installs++
							return cell.cell.read()
						}
					}
				}
			}
		}
	}
	return f.r.property(v, name, f, quiet)
}

// Resolve a fixed, accessible public method only. Dynamic names, hooks,
// generators and enums retain their original resolution and diagnostics.
func (f *frame) cachedMethod(v Value, name string, site *instruction, pc int) *field {
	if v.kind != KindObject || name == "" {
		return nil
	}
	vm := f.r.vm
	e := vm.adaptiveSite(pc)
	if e == nil {
		return nil
	}
	c := v.obj().class
	if e.site == site && e.class == c && e.scope == f.class {
		vm.adaptive.stats.Methods++
		return e.field
	}
	if c.enum != nil || v.obj().gen != nil || c.throwable {
		return nil
	}
	m := instanceMethod(c, name, f)
	if m == nil || m.access != "public" || m.method == nil || m.static {
		return nil
	}
	*e = adaptiveEntry{site: site, class: c, scope: f.class, field: m}
	vm.adaptive.stats.Installs++
	return m
}

// Only cache positive literal instanceof tests. A missing class may be
// supplied later by an autoloader. Also guard late-static binding.
func (f *frame) cachedInstance(v Value, name string, site *instruction, pc int) bool {
	if v.kind != KindObject || pc < 2 {
		return f.r.instance(v, name, f)
	}
	prev := &f.fn.code[pc-2]
	if prev.op != opConst || prev.a != site.c {
		return f.r.instance(v, name, f)
	}
	lit := prev.aux.(Value)
	if lit.kind != KindString || lit.str() != name {
		return f.r.instance(v, name, f)
	}
	vm := f.r.vm
	e := vm.adaptiveSite(pc + 11)
	if e == nil {
		return f.r.instance(v, name, f)
	}
	c := v.obj().class
	if e.site == site && e.class == c && e.scope == f.class && e.called == f.called {
		vm.adaptive.stats.TypeChecks++
		return true
	}
	if !f.r.instance(v, name, f) {
		return false
	}
	*e = adaptiveEntry{site: site, class: c, scope: f.class, called: f.called}
	vm.adaptive.stats.Installs++
	return true
}
