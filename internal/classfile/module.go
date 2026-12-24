package classfile

import "errors"

// A Module is what a module-info class file's Module attribute says of
// the module: its name, the modules it requires and the packages it
// exports. Names are as the class file has them: modules dotted
// (java.base), packages by internal name (java/util).
type Module struct {
	Name     string
	Requires []ModuleRequire
	Exports  []ModuleExport
}

// ModuleRequire is a requires directive of a module.
type ModuleRequire struct {
	Module string
	// Transitive is set for requires transitive: the modules that read
	// this one read Module too.
	Transitive bool
	// Static is set for requires static, a dependency at compile time
	// only.
	Static bool
}

// ModuleExport is an exports directive of a module: a package, and the
// modules it is exported to, or none if to all.
type ModuleExport struct {
	Package string
	To      []string
}

// The flags of a module's requires directive.
const (
	accTransitive  = 0x0020
	accStaticPhase = 0x0040
)

// ReadModule reads the Module attribute of a module-info class file.
func ReadModule(data []byte) (*Module, error) {
	r := &reader{b: data}
	p, err := readPool(r)
	if err != nil {
		return nil, err
	}
	// name_index of a Module or Package entry.
	named := func(i uint16, tag byte) (string, error) {
		if int(i) >= len(p.tags) || p.tags[i] != tag {
			return "", errors.New("bad module-info constant")
		}
		return p.utf8(uint16(p.b[p.offs[i]])<<8 | uint16(p.b[p.offs[i]+1]))
	}
	r.skip(6) // access, this_class, super_class
	if r.u2() != 0 {
		return nil, errors.New("module-info with interfaces")
	}
	for range 2 { // fields and methods
		for range r.u2() {
			r.skip(6)
			for range r.u2() {
				r.skip(2)
				r.skip(int(r.u4()))
			}
		}
	}
	for range r.u2() {
		attr, err := p.utf8(r.u2())
		if err != nil {
			return nil, err
		}
		size := int(r.u4())
		if attr != "Module" {
			r.skip(size)
			continue
		}
		m := &Module{}
		if m.Name, err = named(r.u2(), 19); err != nil {
			return nil, err
		}
		r.skip(4) // flags, version
		for range r.u2() {
			req := ModuleRequire{}
			if req.Module, err = named(r.u2(), 19); err != nil {
				return nil, err
			}
			flags := r.u2()
			req.Transitive = flags&accTransitive != 0
			req.Static = flags&accStaticPhase != 0
			r.skip(2) // version
			m.Requires = append(m.Requires, req)
		}
		for range r.u2() {
			e := ModuleExport{}
			if e.Package, err = named(r.u2(), 20); err != nil {
				return nil, err
			}
			r.skip(2) // flags
			for range r.u2() {
				to, err := named(r.u2(), 19)
				if err != nil {
					return nil, err
				}
				e.To = append(e.To, to)
			}
			m.Exports = append(m.Exports, e)
		}
		if r.err != nil {
			return nil, r.err
		}
		return m, nil
	}
	if r.err != nil {
		return nil, r.err
	}
	return nil, errors.New("no Module attribute")
}

// ModuleExports reads a module-info class file: the module's name, and
// the packages it exports to all modules, by internal name (java/util).
// Exports to named modules only aren't listed.
func ModuleExports(data []byte) (string, []string, error) {
	m, err := ReadModule(data)
	if err != nil {
		return "", nil, err
	}
	var exports []string
	for _, e := range m.Exports {
		if len(e.To) == 0 {
			exports = append(exports, e.Package)
		}
	}
	return m.Name, exports, nil
}
