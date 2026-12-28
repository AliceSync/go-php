package php

import "context"

// A closed group can share immutable method/field descriptors. Instance
// storage and function-local statics are still allocated by their own VM.
// Never put a lazy initializer, enum case or static property in this plan.
type classPlan struct {
	types         map[string]*class
	steps, memory int64
}

// Bound optional link work even for a large module image. Rejecting the
// plan leaves the normal linker, diagnostics and accepted program unchanged.
const classPlanReserve = 128 << 10

func (p *Program) prepareClasses() {
	if len(p.classes) == 0 || len(p.classes) > 16 {
		return
	}
	remaining := 64
	for _, d := range p.classes {
		remaining -= len(d.members) + len(d.interfaces) + len(d.traits)
		if remaining < 0 || d.kind == "enum" || len(d.name) > 128 || len(d.parent) > 128 {
			return
		}
		for _, deps := range [][]string{d.interfaces, d.traits} {
			for _, name := range deps {
				if len(name) > 128 {
					return
				}
			}
		}
		for _, m := range d.members {
			if m.init != nil || m.enumCase || m.constant || m.method == nil && m.static || len(m.name) > 128 {
				return
			}
		}
	}

	// Metadata only. An empty VM cannot resolve dependencies from a caller.
	// Keep failures (including forward dependencies on another module) at
	// their usual runtime location and keep link-time allocation bounded.
	const steps, memory = 256, 24 << 10
	r := run{vm: &VM{}, ctx: context.Background(), steps: steps, memory: memory}
	defer func() {
		if x := recover(); x != nil {
			if _, ok := x.(*Error); !ok {
				panic(x)
			}
		}
	}()
	r.declareClasses(p.classes)
	p.classesPlan = &classPlan{r.vm.classes, steps - r.steps, memory - r.memory}
}

func (q *classPlan) install(r *run) bool {
	// Let ordinary linking handle conflicts, errors, and any cancellation
	// checkpoint in the middle of the group, with exact partial accounting.
	if r.memory < q.memory || r.steps < q.steps || r.steps>>8 != (r.steps-q.steps)>>8 {
		return false
	}
	vm := r.vm
	for key := range q.types {
		if vm.classes[key] != nil {
			return false
		}
	}
	r.steps -= q.steps
	r.memory -= q.memory
	for key, typ := range q.types {
		table(&vm.classes)[key] = typ
	}
	return true
}
