package codegen

import (
	"strconv"
	"strings"

	cf "github.com/barteo/kotlin-compiler-go/internal/classfile"
	"github.com/barteo/kotlin-compiler-go/internal/kmeta"
	"github.com/barteo/kotlin-compiler-go/internal/syntax"
	"github.com/barteo/kotlin-compiler-go/internal/types"
)

// HostCompanionStatics makes the members of the program's companion
// blocks top-level declarations of their classes, as code generation
// sees them, before it starts: a block function a top-level function
// whose Facade is its class, and a block property a top-level property
// (Global) of it, with no Owner. kotlinc writes them as it writes a file
// facade's: static methods and fields of the class, private fields with
// static accessors, which the class's code doesn't call, and access$
// accessors for its nested classes. An interface's accessors are static
// methods of the interface (InterfaceStatic), whose fields are those of a
// class beside it, I$$PrivateFieldsN, package-private, which the
// interface's static initializer initializes by calling its init method,
// where its blocks are: one such class for the blocks before the
// interface's companion object, and one for those after it.
//
// It changes the symbols in place, after the checks, which don't see it.
func HostCompanionStatics(files []*syntax.File) {
	var host func(cd *syntax.ClassDecl)
	host = func(cd *syntax.ClassDecl) {
		if cd.Sym != nil {
			hostBlocks(cd)
		}
		for _, m := range cd.Members {
			if nd, ok := m.(*syntax.ClassDecl); ok {
				host(nd)
			}
		}
	}
	for _, f := range files {
		if !f.CompanionStatics {
			continue
		}
		for _, d := range f.Decls {
			if cd, ok := d.(*syntax.ClassDecl); ok {
				host(cd)
			}
		}
		for _, cd := range f.Anon {
			host(cd)
		}
	}
}

// hostBlocks hosts the members of class cd's companion blocks in its
// class (see HostCompanionStatics).
func hostBlocks(cd *syntax.ClassDecl) {
	cls := cd.Sym
	for i, b := range blocks(cd) {
		holder := ""
		if cls.Interface {
			holder = privateFields(cd, i)
		}
		for _, d := range b.Members {
			switch d := d.(type) {
			case *syntax.FunDecl:
				if d.Sym != nil {
					hostFun(d.Sym, cls)
				}
			case *syntax.PropDecl:
				if d.Sym != nil {
					hostProp(d.Sym, cls, holder)
				}
			}
		}
	}
}

func hostFun(f *types.FunSym, cls *types.ClassSym) {
	if cls.Value && f.JVMName == "" {
		// A value class's, as its members, are name-impl, unless
		// mangled: their names as members, which they then aren't.
		f.JVMName = f.JVM()
	}
	f.Owner, f.Static, f.Facade = nil, false, cls.Name
	f.InterfaceStatic = cls.Interface
}

func hostProp(p *types.VarSym, cls *types.ClassSym, holder string) {
	if cls.Value {
		// A value class's accessors, as its members', are
		// getName-impl, unless mangled.
		if p.JVMGetter == "" {
			p.JVMGetter = types.GetterJVM(p)
		}
		if p.JVMSetter == "" && p.Mutable {
			if name := types.SetterJVM(p); name == types.SetterName(p.Name) {
				p.JVMSetter = name + "-impl"
			}
		}
	}
	p.Kind, p.Owner, p.Facade = types.Global, nil, cls.Name
	p.InterfaceStatic = cls.Interface
	if holder != "" && p.HasField() && !p.Const {
		p.Part = holder
	}
	for _, a := range []*types.FunSym{p.Getter, p.Setter} {
		if a != nil {
			hostFun(a, cls)
		}
	}
}

// blocks returns class cd's companion blocks, in order.
func blocks(cd *syntax.ClassDecl) []*syntax.CompanionBlock {
	var out []*syntax.CompanionBlock
	for _, m := range cd.Members {
		if b, ok := m.(*syntax.CompanionBlock); ok {
			out = append(out, b)
		}
	}
	return out
}

// blockFields reports whether companion block b declares a property
// with a field that its class's static initializer initializes: not a
// const's.
func blockFields(b *syntax.CompanionBlock) bool {
	for _, d := range b.Members {
		if pd, ok := d.(*syntax.PropDecl); ok && pd.Sym != nil && pd.Sym.HasField() && !pd.Sym.Const {
			return true
		}
	}
	return false
}

// privateFields returns the class that holds the fields of interface
// cd's i-th companion block, I$$PrivateFieldsN, or "" if it has none:
// the blocks on one side of the interface's companion object share one,
// numbered in order among those that have fields.
func privateFields(cd *syntax.ClassDecl, i int) string {
	n, k := 0, -1
	pending := false // a run of blocks with fields not yet numbered
	for _, m := range cd.Members {
		switch m := m.(type) {
		case *syntax.CompanionBlock:
			k++
			if blockFields(m) && !pending {
				n++
				pending = true
			}
			if k == i {
				if !blockFields(m) {
					return ""
				}
				return cd.Sym.Name + "$$PrivateFields" + strconv.Itoa(n)
			}
		case *syntax.ClassDecl:
			if m.Sym != nil && m.Sym == cd.Sym.Companion {
				pending = false
			}
		}
	}
	return ""
}

// blockMembers adds the members of class cd's companion blocks to its
// class c, as a file facade's are added to it (see HostCompanionStatics),
// and for an interface, the classes that hold their fields.
func (g *gen) blockMembers(cd *syntax.ClassDecl, c *cf.Class) {
	bs := blocks(cd)
	if len(bs) == 0 {
		return
	}
	saved := g.owner
	g.owner = nil // as at the top level: no this
	defer func() { g.owner = saved }()
	acc := uint16(cf.AccPublic | cf.AccStatic | cf.AccFinal)
	if cd.Sym.Interface {
		acc = cf.AccPublic | cf.AccStatic // an interface's methods can't be final
	}
	holders := map[string]*cf.Class{}
	var order []string
	fields := func(p *types.VarSym) *cf.Class {
		if p.Part == "" {
			return c
		}
		h := holders[p.Part]
		if h == nil {
			h = g.newClass(cf.AccFinal|cf.AccSuper|cf.AccSynthetic, p.Part, "java/lang/Object")
			h.SourceFile = c.SourceFile
			holders[p.Part] = h
			order = append(order, p.Part)
		}
		return h
	}
	for _, b := range bs {
		var props []*syntax.PropDecl
		var funs []*syntax.FunDecl
		for _, d := range b.Members {
			switch d := d.(type) {
			case *syntax.PropDecl:
				props = append(props, d)
			case *syntax.FunDecl:
				funs = append(funs, d)
			}
		}
		g.topProps(c, props, acc, fields)
		for _, fd := range funs {
			g.topFun(fd, acc)
		}
	}
	for _, name := range order {
		g.holder(cd, holders[name], c)
	}
}

// holder completes h, a class that holds the fields of interface cd's
// companion blocks: an empty static init method, which the interface's
// static initializer calls to run h's, which initializes them.
func (g *gen) holder(cd *syntax.ClassDecl, h, iface *cf.Class) {
	g.cls = h
	defer func() { g.cls = iface }()
	g.code = h.NewMethod(cf.AccPublic|cf.AccStatic|cf.AccFinal|cf.AccSynthetic, "init", "()V")
	g.code.Op(cf.RETURN)
	g.check()
	g.code = h.NewMethod(cf.AccStatic, "<clinit>", "()V")
	g.prefix = "_clinit_$lambda"
	g.retType = types.UnitType
	g.loops, g.tries = nil, nil
	for i, b := range blocks(cd) {
		if privateFields(cd, i) == h.Name {
			g.fieldInits(b)
		}
	}
	g.code.Op(cf.RETURN)
	g.check()
	g.shared.classes[h.Name] = h
	g.shared.later = append(g.shared.later, h.Name)
	g.annotateMeta(h, kmeta.Header{K: kmeta.KindSynthetic, MV: kmeta.Version, XI: kmeta.XI | kmeta.XINoReflect})
}

// blockInits generates, in the static initializer of class cd, the
// initializers of its companion blocks' properties and its companion
// object, by companion, in the order they are declared, as kotlinc does:
// an interface's call their holders' init methods.
func (g *gen) blockInits(cd *syntax.ClassDecl, obj *types.ClassSym, companion func()) {
	done := false
	holder := ""
	i := 0
	for _, m := range cd.Members {
		switch m := m.(type) {
		case *syntax.CompanionBlock:
			if !cd.Sym.Interface {
				g.fieldInits(m)
			} else if h := privateFields(cd, i); h != "" && h != holder {
				holder = h
				g.code.Invoke(cf.INVOKESTATIC, h, "init", "()V")
			}
			i++
		case *syntax.ClassDecl:
			if obj != nil && m.Sym == obj && !done {
				companion()
				done = true
			}
		}
	}
	if !done {
		companion()
	}
}

// fieldInits assigns the fields of companion block b's properties their
// initial values, in the static initializer of the class that holds them.
func (g *gen) fieldInits(b *syntax.CompanionBlock) {
	saved := g.owner
	g.owner = nil
	defer func() { g.owner = saved }()
	for _, d := range b.Members {
		p, ok := d.(*syntax.PropDecl)
		if !ok || p.Sym == nil || p.Init == nil || p.Recv != nil || !p.Sym.HasField() {
			continue
		}
		if _, ok := constValue(p.Sym); p.Sym.Const && ok {
			continue // its ConstantValue
		}
		if defaultInit(p.Sym, p.Init) {
			continue
		}
		g.line(p.P)
		ft := types.FieldType(p.Sym)
		g.exprAs(p.Init, ft)
		g.code.FieldInsn(cf.PUTSTATIC, p.Sym.FieldClass(), p.Name, desc(ft))
	}
}

// accessorClass returns the class of top-level property p's private
// accessors, access$getX$p and access$setX$p: that of its field, but for
// an interface's companion block property's, whose field is in a class
// beside the interface, which other packages can't use, the interface.
func accessorClass(p *types.VarSym) string {
	if p.InterfaceStatic && p.Part != "" {
		return p.Facade
	}
	return p.FieldClass()
}

// inFieldClass reports whether the class being generated can use
// top-level property p's field: the class that holds it, or for an
// interface's companion block property, whose field is a package-private
// one of a class beside the interface, the interface, or for a private
// one, a class of its file.
func (g *gen) inFieldClass(p *types.VarSym) bool {
	if g.cls.Name == p.FieldClass() {
		return true
	}
	if !p.InterfaceStatic || p.Part == "" {
		return false
	}
	// A class of the interface's package can use the package-private
	// field: a copy of an inline function in another's can't.
	pkg := func(name string) string {
		if i := strings.LastIndexByte(name, '/'); i >= 0 {
			return name[:i]
		}
		return ""
	}
	return g.cls.Name == p.Facade || p.Private && pkg(g.cls.Name) == pkg(p.Facade)
}
