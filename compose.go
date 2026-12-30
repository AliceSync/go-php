package php

// compose resolves class dependencies at link time. Trait members become
// members of the consuming class, including its visibility scope and statics.
func (c *class) compose(r *run, d *classDef, resolve func(string) *class) {
	c.members = d.members

	if c.parent != nil {
		for name, sig := range c.parent.requirements {
			r.alloc(64)
			table(&c.requirements)[name] = sig
		}
	}
	if len(d.interfaces) > 0 {
		c.interfaces = map[*class]bool{}
		for _, name := range d.interfaces {
			x := resolve(name)
			if x.kind != "interface" {
				fail("Error", "%s is not an interface", name)
			}
			c.interfaces[x] = true
			for parent := range x.interfaces {
				r.alloc(32)
				c.interfaces[parent] = true
			}
			for k, m := range x.requirements {
				r.alloc(64)
				table(&c.requirements)[k] = m
			}
			for k, m := range x.consts {
				r.alloc(64)
				table(&c.consts)[k] = m
			}
		}
	}
	if len(d.traits) == 0 {
		return
	}
	c.members = append([]*member{}, d.members...)
	local := map[string]bool{}
	for _, m := range d.members {
		if m.method != nil {
			local[lower(m.name)] = true
		}
	}
	imported := map[string]bool{}
	for _, name := range d.traits {
		trait := resolve(name)
		if trait.kind != "trait" {
			fail("Error", "%s is not a trait", name)
		}
		r.alloc(128 * len(trait.members))
		for _, m := range trait.members {
			if m.method != nil {
				k := lower(m.name)
				if local[k] {
					continue
				}
				if imported[k] {
					fail("Error", "conflicting trait methods %s", m.name)
				}
				imported[k] = true
			} else if c.readonly && !m.constant && !m.readonly {
				fail("Error", "mutable trait property on readonly class")
			}
			c.members = append(c.members, m)
		}
	}
}
func (c *class) checkRequirements(r *run) {
	for k, m := range c.methods {
		if m.abstract {
			table(&c.requirements)[k] = m.member
		}
	}
	for name, req := range c.requirements {
		r.step(1)
		actual := c.method(name)
		if actual == nil && c.throwable && name == "__tostring" && !req.static && len(req.method.params) == 0 {
			continue
		}
		if actual == nil || actual.abstract {
			if !c.abstract && (c.kind == "class" || c.kind == "enum") {
				fail("Error", "missing implementation %s::%s", c.name, req.name)
			}
			continue
		}
		if actual.static != req.static || actual.access == "private" || actual.access != "public" && req.access == "public" {
			fail("Error", "incompatible access to %s::%s", c.name, name)
		}
		parent, child := req.method, actual.method
		if len(child.params) < len(parent.params) && (len(child.params) == 0 || !child.params[len(child.params)-1].variadic) {
			fail("Error", "missing method parameters in %s::%s", c.name, name)
		}
		for i, p := range child.params {
			if !p.variadic && !p.optional && (i >= len(parent.params) || parent.params[i].optional || parent.params[i].variadic) {
				fail("Error", "extra required parameter in %s::%s", c.name, name)
			}
			if i < len(parent.params) && p.ref != parent.params[i].ref {
				fail("Error", "reference mismatch in %s::%s", c.name, name)
			}
		}
		if parent.ret != "" && child.ret == "" {
			fail("Error", "missing return type in %s::%s", c.name, name)
		}
	}
}
