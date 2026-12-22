package inline

import (
	"slices"
	"strings"

	cf "github.com/barteo/kotlin-compiler-go/internal/classfile"
)

// A Regen is a template that a body's function-typed parameters are
// passed to the constructor of: a lambda or object of the function's
// class that keeps them in fields, which its methods only invoke, as
// thenBy's comparator its selector. kotlinc's inliner regenerates such a
// class for each call, Caller$f$$inlined$name$N, with the lambdas
// inlined in place of the fields' invokes, and the lambdas' captures in
// fields of their own; a copy does it too.
type Regen struct {
	*Template
	Info *cf.Info
	// Init is the index of the body's invokespecial of the constructor,
	// and Ctor its descriptor.
	Init int
	Ctor string
	// Args are the parameters of the body passed to the constructor, by
	// the constructor's parameters' indexes, and Fields the fields that
	// keep them.
	Args   map[int]int
	Fields map[int]string
	// Stores are the constructor's stores of its other parameters in
	// fields, in order, Super the instructions that call the
	// superclass's constructor, after this is loaded: constants and
	// loads of the other parameters, and After those that initialize
	// properties then: loads of this, of the other parameters and
	// constants, and stores in the class's fields.
	Stores []CtorStore
	Super  []cf.Insn
	After  []cf.Insn
	// Methods are the class's other methods, whose bodies have a field
	// parameter for each of Fields.
	Methods []RegenMethod
}

// CtorStore is a constructor's store of its parameter Param, in local
// Slot, in field Field.
type CtorStore struct {
	Param, Slot int
	Field, Desc string
}

// RegenMethod is a method of a Regen's class.
type RegenMethod struct {
	cf.Member
	Body *Body
}

// LambdaField reports whether a field of the class is one that keeps a
// lambda, which a regenerated class doesn't have.
func (r *Regen) LambdaField(name string) bool {
	for _, f := range r.Fields {
		if f == name {
			return true
		}
	}
	return false
}

// regens finds the templates that the body's function-typed parameters
// are passed to, whose classes can be regenerated, and marks the
// parameters that are passed only to those, and otherwise only invoked,
// IntoTemplate.
func (b *Body) regens(read func(class string) ([]byte, error)) {
	type ctorCall struct {
		new, init int
		args      map[int]int
	}
	calls := map[int]*ctorCall{}
	for pi, p := range b.Params {
		for _, u := range p.into {
			c := calls[u.new]
			if c == nil {
				c = &ctorCall{new: u.new, init: u.init, args: map[int]int{}}
				calls[u.new] = c
			}
			if c.init != u.init || u.new < 0 {
				c.init = -1 // created where kc can't follow
			}
			c.args[u.arg] = pi
		}
	}
	failed := map[int]bool{}
	for _, c := range calls {
		var r *Regen
		t := b.Copies[c.new]
		if name, ok := b.anon[c.new]; ok && c.init >= 0 {
			if a, err := loadTemplate(name, read, nil); err == nil && len(a.ops) == 0 {
				t = a
			}
		}
		if t != nil && c.init >= 0 {
			r = b.regen(t, c.init, c.args)
		}
		if r == nil {
			for _, pi := range c.args {
				failed[pi] = true
			}
			continue
		}
		if b.Regens == nil {
			b.Regens = map[int]*Regen{}
		}
		b.Regens[c.new] = r
	}
	for pi, p := range b.Params {
		if len(p.into) == 0 {
			continue
		}
		if failed[pi] {
			p.Why = "the body passes it to a class's constructor"
			p.Loads, p.Invokes, p.Swaps, p.InTry, p.into = nil, nil, nil, nil, nil
			continue
		}
		p.IntoTemplate = true
	}
	// A template a failed parameter is passed to with another is created
	// with both as it is.
	for n, r := range b.Regens {
		for _, pi := range r.Args {
			if failed[pi] {
				delete(b.Regens, n)
				break
			}
		}
	}
	for _, p := range b.Params {
		if !p.IntoTemplate {
			continue
		}
		for _, u := range p.into {
			if b.Regens[u.new] == nil {
				p.IntoTemplate = false
				p.Loads, p.Invokes, p.Swaps, p.InTry = nil, nil, nil, nil
				break
			}
		}
	}
}

// regen returns the Regen of template t, whose constructor the body's
// instruction init calls with its parameters args, by the constructor's
// parameters, or nil if kc can't regenerate it: its code must keep each
// of them in a field that its methods only invoke, and it may create no
// classes of its own nor operate on reified type parameters.
func (b *Body) regen(t *Template, init int, args map[int]int) *Regen {
	if len(t.nested) > 0 || len(t.drop) > 0 || len(t.copied) > 0 || len(t.ops) > 0 {
		return nil
	}
	// The class appears in the body only where it is created.
	for i, in := range b.Insns {
		if in.Class == t.Name && in.Op != cf.NEW || in.Owner == t.Name && i != init {
			return nil
		}
	}
	for _, f := range b.Frames {
		for _, v := range slices.Concat(f.Locals, f.Stack) {
			if v.Tag() == cf.VObject && v.Class() == t.Name {
				return nil
			}
		}
	}
	info, err := cf.Parse(t.data)
	if err != nil {
		return nil
	}
	methods, err := cf.ReadMethods(t.data)
	if err != nil {
		return nil
	}
	r := &Regen{Template: t, Info: info, Init: init, Ctor: b.Insns[init].Desc, Args: args, Fields: map[int]string{}}
	var ctor *cf.Method
	for _, m := range methods {
		switch {
		case m.Name == "<init>" && m.Desc == r.Ctor:
			ctor = m
		case m.Name == "<init>" || m.Name == "<clinit>":
			return nil
		}
	}
	if ctor == nil || !r.readCtor(ctor) {
		return nil
	}
	var fields []templateField
	for k := range args {
		f := r.Fields[k]
		i := slices.IndexFunc(info.Fields, func(m cf.Member) bool { return m.Name == f })
		if i < 0 || info.Fields[i].Access&cf.AccStatic != 0 {
			return nil
		}
		fields = append(fields, templateField{f, info.Fields[i].Desc})
	}
	slices.SortFunc(fields, func(a, b templateField) int { return strings.Compare(a.name, b.name) })
	reader, err := cf.NewMethodReader(t.data)
	if err != nil {
		return nil
	}
	for _, m := range methods {
		if m.Name == "<init>" {
			continue
		}
		mi := slices.IndexFunc(info.Methods, func(e cf.Member) bool { return e.Name == m.Name && e.Desc == m.Desc })
		if mi < 0 {
			return nil
		}
		mb, err := analyzeWith(m, reader.ReadMethod, 0, fields)
		if err != nil || len(mb.reify) > 0 || len(mb.copy) > 0 || len(mb.Suspends) > 0 {
			return nil
		}
		for _, p := range mb.Params {
			if p.Field != "" && !p.Inlinable {
				return nil
			}
		}
		if usesFields(mb, t.Name, r) {
			return nil
		}
		r.Methods = append(r.Methods, RegenMethod{Member: info.Methods[mi], Body: mb})
	}
	return r
}

// usesFields reports whether the private methods that body b inlines,
// or b itself other than through its field parameters, use the fields
// that keep r's lambdas.
func usesFields(b *Body, class string, r *Regen) bool {
	for i, in := range b.Insns {
		if (in.Op == cf.GETFIELD || in.Op == cf.PUTFIELD) && in.Owner == class && r.LambdaField(in.Name) && b.fieldParam(i) < 0 {
			return true
		}
	}
	for _, c := range b.Calls {
		for _, in := range c.Insns {
			if (in.Op == cf.GETFIELD || in.Op == cf.PUTFIELD) && in.Owner == class && r.LambdaField(in.Name) {
				return true
			}
		}
		if usesFields(c, class, r) {
			return true
		}
	}
	return false
}

// readCtor reads the constructor m of a lambda or object, as kotlinc
// writes them: stores of its parameters in fields, this.f = p, then the
// call of the superclass's constructor with constants and parameters,
// and a return. It reports whether the constructor is so.
func (r *Regen) readCtor(m *cf.Method) bool {
	insns, err := m.Decode()
	if err != nil || len(m.Handlers) > 0 {
		return false
	}
	ds := cf.DescParams(m.Desc)
	slots := make([]int, len(ds)) // the parameters' slots
	byslot := map[int]int{}
	s := 1
	for k, d := range ds {
		slots[k] = s
		byslot[s] = k
		s += cf.KindOf(d).Size
	}
	i := 0
	for i+2 < len(insns) && insns[i].Op == cf.ALOAD && insns[i].Local == 0 && isLoad(insns[i+1].Op) && insns[i+2].Op == cf.PUTFIELD {
		k, ok := byslot[insns[i+1].Local]
		put := &insns[i+2]
		if !ok || put.Owner != m.Class || put.Desc != ds[k] {
			return false
		}
		if _, ok := r.Args[k]; ok {
			if _, dup := r.Fields[k]; dup {
				return false
			}
			r.Fields[k] = put.Name
		} else {
			r.Stores = append(r.Stores, CtorStore{Param: k, Slot: slots[k], Field: put.Name, Desc: put.Desc})
		}
		i += 3
	}
	if len(r.Fields) != len(r.Args) || i >= len(insns) || insns[i].Op != cf.ALOAD || insns[i].Local != 0 {
		return false
	}
	super := r.Info.Super
	if super == "" {
		super = "java/lang/Object"
	}
	for i++; i < len(insns); i++ {
		in := insns[i]
		switch {
		case in.Op == cf.INVOKESPECIAL && in.Name == "<init>" && in.Owner == super:
			r.Super = append(r.Super, in)
			return r.readAfter(insns[i+1:], m.Class, byslot)
		case isLoad(in.Op):
			k, ok := byslot[in.Local]
			if _, lambda := r.Args[k]; !ok || lambda {
				return false
			}
		case constOp(in.Op):
		default:
			return false
		}
		r.Super = append(r.Super, in)
	}
	return false
}

// readAfter reads the instructions of a constructor after its call of the
// superclass's, into r.After, and reports whether they are as readCtor
// says, ending in a return.
func (r *Regen) readAfter(insns []cf.Insn, class string, byslot map[int]int) bool {
	for i, in := range insns {
		switch {
		case in.Op == cf.RETURN:
			return i == len(insns)-1
		case in.Op == cf.ALOAD && in.Local == 0:
		case isLoad(in.Op):
			k, ok := byslot[in.Local]
			if _, lambda := r.Args[k]; !ok || lambda {
				return false
			}
		case in.Op == cf.PUTFIELD:
			if in.Owner != class || r.LambdaField(in.Name) {
				return false
			}
		case constOp(in.Op):
		default:
			return false
		}
		r.After = append(r.After, in)
	}
	return false
}

// constOp reports whether op pushes a constant that it holds.
func constOp(op byte) bool {
	return op == cf.ACONST_NULL || cf.ICONST_M1 <= op && op <= cf.ICONST_5 || op == cf.BIPUSH || op == cf.SIPUSH
}

// isLoad reports whether op loads a local.
func isLoad(op byte) bool {
	return cf.ILOAD <= op && op <= cf.ALOAD
}
