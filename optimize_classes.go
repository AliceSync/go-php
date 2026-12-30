package php

import "context"

// A closed group can share immutable method/field descriptors. Instance
// storage and function-local statics are still allocated by their own VM.
// No initializer is executed by the planner. Constants, property defaults,
// enum cases and writable static properties have separate session state.
type classPlan struct {
	types         map[string]*class
	singleKey     string
	single        *class
	steps, memory int64
}

// Bound optional link work even for a large module image. Rejecting the
// plan leaves the normal linker, diagnostics and accepted program unchanged.
const classPlanReserve = 128 << 10

// Avoid constructing a throwaway VM and unwinding the linker for the
// common layout of one class per file with dependencies in other files.
// Only an in-file declaration or a built-in can resolve at this stage.
// prepareClasses bounds the search to 16 declarations and 128-byte names.
func (p *Program) localType(name string) bool {
	if len(name) > 128 {
		return false
	}
	key := lower(name)
	if builtinClasses[key] != nil {
		return true
	}
	for _, d := range p.classes {
		if nameIs(d.name, key) {
			return true
		}
	}
	return false
}

func (p *Program) shareable(localOnly bool) bool {
	if len(p.classes) == 0 || len(p.classes) > 16 {
		return false
	}
	remaining := 64
	for _, d := range p.classes {
		remaining -= len(d.members) + len(d.interfaces) + len(d.traits)
		if remaining < 0 || len(d.name) > 128 || len(d.parent) > 128 || localOnly && d.parent != "" && !p.localType(d.parent) {
			return false
		}
		for _, deps := range [][]string{d.interfaces, d.traits} {
			for _, name := range deps {
				if len(name) > 128 || localOnly && !p.localType(name) {
					return false
				}
			}
		}
		for _, m := range d.members {
			if len(m.name) > 128 {
				return false
			}
		}
	}

	return true
}
func (p *Program) prepareClasses() {
	if p.shareable(true) {
		p.classesPlan = p.linkPlan(context.Background(), nil)
	}
}

// Dependency types are visible only while linking. A plan must never
// publish a second module's declarations or retain per-session state.
func (p *Program) linkPlan(ctx context.Context, external []projectDep) *classPlan {
	var deps map[string]*class
	for _, dep := range external {
		table(&deps)[dep.key] = dep.expected
	}
	const steps, memory = 256, 24 << 10
	r := run{vm: &VM{classes: deps}, ctx: ctx, steps: steps, memory: memory}
	defer func() {
		if x := recover(); x != nil {
			if _, ok := x.(*Error); !ok {
				panic(x)
			}
		}
	}()
	r.declareClasses(p.classes)
	for _, dep := range external {
		delete(r.vm.classes, dep.key)
	}
	q := &classPlan{types: r.vm.classes, steps: steps - r.steps, memory: memory - r.memory}
	if len(q.types) == 1 {
		for key, typ := range q.types {
			q.singleKey, q.single = key, typ
		}
		q.types = nil
	}
	return q
}

func (q *classPlan) copyTo(dst map[string]*class) {
	if q.single != nil {
		dst[q.singleKey] = q.single
		return
	}
	for key, typ := range q.types {
		dst[key] = typ
	}
}

func (q *classPlan) install(r *run) bool {
	// Let ordinary linking handle conflicts, errors, and any cancellation
	// checkpoint in the middle of the group, with exact partial accounting.
	if r.memory < q.memory || r.steps < q.steps || r.steps>>8 != (r.steps-q.steps)>>8 && (r.mustPoll() || r.aborted != nil) {
		return false
	}
	vm := r.vm
	if vm.classes == nil && vm.initialClasses == nil {
		vm.initialClasses = q
	} else if q.single != nil {
		if vm.declaredClass(q.singleKey) != nil {
			return false
		}
		vm.writableClasses()[q.singleKey] = q.single
	} else {
		for key := range q.types {
			if vm.declaredClass(key) != nil {
				return false
			}
		}
		q.copyTo(vm.writableClasses())
	}
	r.steps -= q.steps
	r.memory -= q.memory
	return true
}
