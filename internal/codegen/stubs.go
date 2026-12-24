package codegen

import (
	"maps"
	"slices"
	"strings"

	cf "github.com/barteo/kotlin-compiler-go/internal/classfile"
	"github.com/barteo/kotlin-compiler-go/internal/syntax"
	"github.com/barteo/kotlin-compiler-go/internal/types"
)

// The methods that the JVM annotations ask for, for Java callers.

// overload is a method that @JvmOverloads asks for: the function without
// some of its parameters that have default values.
type overload struct {
	desc    string  // its descriptor
	omitted argMask // the mask of the parameters it omits
}

// overloadsOf returns the overloads of a function annotated @JvmOverloads,
// as kotlinc writes them: one for each parameter with a default value,
// without it and the ones after it that have default values.
func overloadsOf(fd *syntax.FunDecl) []overload {
	if fd.Find("", "JvmOverloads") == nil || fd.Sym.Composable {
		return nil
	}
	var defaults []int
	for i, p := range fd.Params {
		if p.Default != nil {
			defaults = append(defaults, i)
		}
	}
	f := fd.Sym
	var out []overload
	for n := len(defaults) - 1; n >= 0; n-- {
		var mask argMask
		for _, i := range defaults[n:] {
			mask.set(i)
		}
		var sb strings.Builder
		sb.WriteByte('(')
		if f.Ext {
			sb.WriteString(desc(f.Recv))
		}
		for i, p := range f.Params {
			if !mask.has(i) {
				sb.WriteString(desc(p.Type))
			}
		}
		sb.WriteByte(')')
		r, _ := types.RetDesc(f.Ret)
		sb.WriteString(r)
		d := sb.String()
		if f.Suspend {
			d = types.SuspendDesc(d)
		}
		out = append(out, overload{d, mask})
	}
	return out
}

// ctorOverloads generates the overloads of constructor ctor, declared
// with modifiers m and parameters params, if it is annotated
// @JvmOverloads: each calls the constructor for omitted arguments.
func (g *gen) ctorOverloads(m *syntax.Modifiers, ctor *types.FunSym, params []*syntax.Param) {
	if m.Find("", "JvmOverloads") == nil {
		return
	}
	d := defaultsDesc(methodDesc(ctor.Params, types.UnitType), ctor.Params, len(ctor.Params), ctorMarker)
	var defaults []int
	for i, p := range params {
		if p.Default != nil {
			defaults = append(defaults, i)
		}
	}
	for n := len(defaults) - 1; n >= 0; n-- {
		var mask argMask
		for _, i := range defaults[n:] {
			mask.set(i)
		}
		var sb strings.Builder
		sb.WriteByte('(')
		access := uint16(cf.AccPublic)
		for i, p := range ctor.Params {
			if !mask.has(i) {
				sb.WriteString(desc(p.Type))
			}
		}
		if hasVararg(taken(ctor.Params, mask)) {
			access |= cf.AccVarargs
		}
		sb.WriteString(")V")
		// One that takes a value class is private, as the constructor
		// is, and Java calls its marker constructor, as kotlinc writes it.
		o := &types.FunSym{Name: "<init>", Owner: ctor.Owner, Params: taken(ctor.Params, mask), Decl: ctor.Decl}
		if hasValueParam(o) && !ctor.Owner.Sealed && ctorJVMDesc(o) == sb.String() {
			access = access&^cf.AccPublic | cf.AccPrivate
			defer g.markerConstructor(o)
		}
		g.code = g.cls.NewMethod(access, "<init>", sb.String())
		if len(params) == len(ctor.Params) {
			var ps []sigPart
			for i, p := range ctor.Params {
				if !mask.has(i) {
					var ref *syntax.TypeRef
					if !params[i].Vararg {
						ref = params[i].Type
					}
					ps = append(ps, typedPart(p.Type, ref))
				}
			}
			if s := methodSig(nil, ps, sigPart{t: types.UnitType}, sb.String(), 0, g.wildcards(m.Annotations, ctor.Owner)); s != "" {
				g.cls.LastMethod().SetSignature(s)
			}
		}
		g.code.Local(cf.ALOAD, g.code.AllocLocal("L"+ctor.Owner.Name+";"))
		for i, p := range ctor.Params {
			pd := desc(p.Type)
			if mask.has(i) {
				g.omit(p)
				continue
			}
			slot := g.code.AllocLocal(pd)
			g.code.NameLocal(slot, p.Name)
			g.checkParam(slot, p.Type, p.Name)
			g.code.Local(loadOpOf(pd), slot)
			g.boxDefault(p)
		}
		g.pushMask(mask, len(ctor.Params))
		g.code.Invoke(cf.INVOKESPECIAL, ctor.Owner.Name, "<init>", d)
		g.code.Op(cf.RETURN)
		g.check()
		if ctor.Exposed != nil && len(params) == len(ctor.Params) {
			// Its boxed form, as kotlinc's, if @JvmExposeBoxed exposes
			// the constructor.
			o.Exposed = ctor.Exposed
			var ps []*syntax.Param
			for i, p := range params {
				if !mask.has(i) {
					ps = append(ps, p)
				}
			}
			g.exposedCtor(o, m, ps, nil)
		}
	}
}

// emptyConstructor generates the constructor without parameters that
// kotlinc adds to a class whose primary constructor gives all of its
// parameters default values, for Java and reflection: it calls the
// constructor with all of them omitted. Without @JvmOverloads, which
// makes one too.
func (g *gen) emptyConstructor(cd *syntax.ClassDecl, params []*syntax.Param) {
	ctor := cd.Ctor
	cls := cd.Sym
	if len(params) == 0 || cd.CtorMods.Find("", "JvmOverloads") != nil || cls.Inner || cls.Local || cls.Anonymous ||
		cls.Value || cls.Entries != nil || cls.Object || ctor.Private || cd.Visibility == syntax.Private || cls.Sealed {
		return
	}
	for _, p := range params {
		if p.Default == nil {
			return
		}
	}
	if g.cls.HasMethod("<init>", "()V") {
		return // the overload of @IntroducedAt's initial version
	}
	for _, sc := range cd.Secondaries() {
		if len(sc.Params) == 0 {
			return
		}
	}
	access := uint16(cf.AccPublic)
	if cd.CtorMods.Visibility == syntax.Protected {
		access = cf.AccProtected
	}
	g.code = g.cls.NewMethod(access, "<init>", "()V")
	g.code.Line(cd.P.Line)
	g.code.Local(cf.ALOAD, g.code.AllocLocal("L"+cls.Name+";"))
	for _, p := range ctor.Params {
		g.omit(p)
	}
	g.pushMask(allMask(len(params)), len(ctor.Params))
	g.code.Invoke(cf.INVOKESPECIAL, cls.Name, "<init>", defaultsDesc(methodDesc(ctor.Params, types.UnitType), ctor.Params, len(ctor.Params), ctorMarker))
	g.code.Op(cf.RETURN)
	g.check()
}

// overloads generates the overloads of a function annotated @JvmOverloads,
// a method of owner or, if it is nil, a top-level function. Each calls
// name$default with the parameters it omits.
func (g *gen) overloads(fd *syntax.FunDecl, owner *types.ClassSym, access uint16) {
	f := fd.Sym
	access |= synthetic(&fd.Modifiers)
	d := defaultsDesc(funDesc(f), f.Params, types.DefaultBits(f), objMarker)
	if owner != nil {
		d = "(L" + owner.Name + ";" + d[1:]
	}
	versions := versionWrappersOf(fd, owner)
	for _, o := range overloadsOf(fd) {
		if slices.ContainsFunc(versions, func(w versionWrapper) bool { return sameMask(w.omitted, o.omitted) }) {
			continue // as kotlinc, which writes the version's overload
		}
		acc := access &^ cf.AccVarargs
		if hasVararg(taken(f.Params, o.omitted)) && !f.Suspend && !f.Composable {
			acc |= cf.AccVarargs
		}
		if owner == nil || !owner.Interface {
			acc |= cf.AccFinal // as kotlinc writes them, also of open functions
		}
		g.code = g.cls.NewMethod(acc, f.JVM(), o.desc)
		g.signParams(g.cls.LastMethod(), f, fd, o.desc, types.InvalidType, taken(f.Params, o.omitted), nil)
		g.cls.Throws(f.Throws...)
		stubAnnotations(g.cls.LastMethod(), fd, f.Ext, taken(f.Params, o.omitted))
		g.code.Line(fd.P.Line)
		if owner != nil {
			g.code.Local(cf.ALOAD, g.code.AllocLocal("L"+owner.Name+";"))
		}
		if f.Ext {
			slot := g.code.AllocLocal(desc(f.Recv))
			g.checkParam(slot, f.Recv, "<this>")
			g.code.Local(loadOp(f.Recv), slot)
		}
		for i, p := range f.Params {
			pd := desc(p.Type)
			if o.omitted.has(i) {
				g.omit(p)
				continue
			}
			slot := g.code.AllocLocal(pd)
			g.code.NameLocal(slot, p.Name)
			g.checkParam(slot, p.Type, p.Name)
			g.code.Local(loadOpOf(pd), slot)
			g.boxDefault(p)
		}
		if f.Suspend {
			k := g.code.AllocLocal(types.ContinuationDesc)
			g.code.NameLocal(k, "$completion")
			g.code.Local(cf.ALOAD, k)
		}
		g.pushMask(o.omitted, types.DefaultBits(f))
		g.code.Invoke(cf.INVOKESTATIC, g.cls.Name, f.JVM()+"$default", d)
		g.code.Op(returnOpOf(cf.RetDesc(o.desc)))
		g.check()
	}
}

// taken returns the parameters that an overload with omitted parameters
// (a mask) takes.
func taken(params []*types.VarSym, omitted argMask) []*types.VarSym {
	var out []*types.VarSym
	for i, p := range params {
		if !omitted.has(i) {
			out = append(out, p)
		}
	}
	return out
}

// staticStubs generates, in a class with a companion object, the static
// methods of the companion's functions and property accessors annotated
// @JvmStatic, as kotlinc writes them: each calls the function on the
// companion, and so does one for each of its @JvmOverloads overloads.
func (g *gen) staticStubs(cd *syntax.ClassDecl) {
	comp := cd.Sym.Companion
	if comp == nil {
		return
	}
	for _, m := range cd.Members {
		ccd, ok := m.(*syntax.ClassDecl)
		if !ok || ccd.Sym != comp {
			continue
		}
		for _, m := range ccd.Members {
			if pd, ok := m.(*syntax.PropDecl); ok && pd.Sym != nil && (pd.Sym.StaticGetter || pd.Sym.StaticSetter) && !pd.Sym.Private && pd.Visibility != syntax.Private {
				g.propStubs(pd.Sym, comp)
				continue
			}
			if pd, ok := m.(*syntax.PropDecl); ok && pd.Recv != nil && pd.Getter != nil && pd.Find("", "JvmStatic") != nil {
				for _, a := range []*syntax.FunDecl{pd.Getter, pd.Setter} {
					if a != nil && a.Sym != nil && !a.Sym.Private {
						g.staticStub(a, comp, funDesc(a.Sym), false, a.Sym.Params)
					}
				}
				continue
			}
			fd, ok := m.(*syntax.FunDecl)
			if !ok || fd.Find("", "JvmStatic") == nil {
				continue
			}
			g.staticStub(fd, comp, funDesc(fd.Sym), varargs(fd.Sym), fd.Sym.Params)
			for _, o := range overloadsOf(fd) {
				params := taken(fd.Sym.Params, o.omitted)
				g.staticStub(fd, comp, o.desc, hasVararg(params) && !fd.Sym.Suspend, params)
			}
			g.exposedFunOf(fd, g.stubAccess(), comp)
		}
	}
}

// propStubs generates the static accessors of companion comp's property
// p, those of its accessors that are @JvmStatic, which call them on the
// companion.
func (g *gen) propStubs(p *types.VarSym, comp *types.ClassSym) {
	t := types.GetterType(p)
	access := g.stubAccess()
	setAccess := access // the setter's: protected for a protected set too
	if pd, ok := p.Decl.(*syntax.PropDecl); ok {
		if pd.Visibility == syntax.Protected {
			access = protected(access)
		}
		if pd.Visibility == syntax.Protected || pd.SetterVis == syntax.Protected {
			setAccess = protected(setAccess)
		}
	}
	stub := func(access uint16, name, d string, param types.Type) {
		g.code = g.cls.NewMethod(access, name, d)
		if param.K == types.Unit {
			g.signAccessor(g.cls.LastMethod(), t, propRef(p), d, nil, comp)
		} else {
			g.signAccessor(g.cls.LastMethod(), param, propRef(p), d, nil, comp)
		}
		g.code.Line(declPos(p.Decl).Line)
		if param.K == types.Unit {
			nullability(methodAdder(g.cls.LastMethod()), t)
		}
		g.objectRef(comp)
		for _, pd := range cf.DescParams(d) {
			g.code.Local(loadOpOf(pd), g.code.AllocLocal(pd))
		}
		g.code.Invoke(cf.INVOKEVIRTUAL, comp.Name, name, d)
		g.code.Op(returnOpOf(cf.RetDesc(d)))
		g.check()
	}
	if p.StaticGetter {
		stub(access, types.GetterJVM(p), "()"+desc(t), types.UnitType)
	}
	if p.StaticSetter && !p.SetterPrivate {
		stub(setAccess, types.SetterJVM(p), "("+desc(types.FieldType(p))+")V", types.FieldType(p))
	}
	if p.StaticGetter {
		g.exposedAccessorOf(p, true, access, comp)
	}
	if p.StaticSetter && !p.SetterPrivate {
		g.exposedAccessorOf(p, false, setAccess, comp)
	}
}

// implsClass generates the DefaultImpls class of interface cd, compiled
// without JVM default methods, as kotlinc writes it: the bodies of its
// members, fds, as static methods that take the instance first, with
// their $default methods and lambdas, and methods that call the bodies it
// inherits from other interfaces' DefaultImpls.
func (g *gen) implsClass(cd *syntax.ClassDecl, fds []*syntax.FunDecl) {
	cls, iface := cd.Sym, g.cls
	c := g.implsOf(cls, iface)
	annotations := c.NumMethods() > 0
	g.cls, g.implsThis = c, true
	for _, fd := range fds {
		access := uint16(cf.AccPublic | cf.AccStatic)
		if implsPrivate(fd.Sym) {
			access = cf.AccPrivate | cf.AccStatic
		}
		g.function(fd, access)
		if fd.Sym.ComposableGetter {
			composableMark(c.LastMethod(), fd.Sym) // a composable getter's, as kotlinc's
		}
		switch {
		case fd.Sym.ComposeDefaults:
			g.composeDefaultsStub(fd, true)
		case hasDefaults(fd.Params) && !fd.Sym.Composable:
			g.defaults(fd, cls)
		}
	}
	g.implsThis = false
	self := "L" + cls.Name + ";"
	for _, fw := range cd.Forwarders {
		f := fw.Fun
		fd := funDesc(f) // with a member extension's receiver
		d := inheritedDesc(cls, fw.Of, f, true)
		g.code = c.NewMethod(cf.AccPublic|cf.AccStatic, f.JVM(), "("+self+d[1:])
		g.signInherited(c.LastMethod(), cls, fw.Of, f, d)
		composableMark(c.LastMethod(), f)
		g.code.Local(cf.ALOAD, g.code.AllocLocal(self))
		g.code.Checkcast(fw.Of.Name)
		g.inheritedArgs(d, fd)
		g.code.Invoke(cf.INVOKESTATIC, fw.Impls, f.JVM(), "(L"+fw.Of.Name+";"+fd[1:])
		g.convertDesc(cf.RetDesc(fd), cf.RetDesc(d))
		g.code.Op(returnOpOf(cf.RetDesc(d)))
		g.check()
	}
	g.cls = iface
	if len(fds) > 0 || len(cd.Forwarders) > 0 || annotations {
		g.shared.impls[cls] = c
	}
}

// signInherited gives mr, the DefaultImpls method of interface cls for
// member f that it inherits from interface of, its generic signature: f's
// as cls sees it, with cls's type parameters. d is f's descriptor there:
// see inheritedDesc.
func (g *gen) signInherited(mr cf.MemberRef, cls, of *types.ClassSym, f *types.FunSym, d string) {
	fd, _ := f.Decl.(*syntax.FunDecl)
	g.signParams(mr, f, fd, "(L"+cls.Name+";"+d[1:], cls.This(), f.Params, superSubst(cls, of))
}

// inheritedDesc returns the descriptor of member f of interface of as
// cls, which inherits it, sees it, as kotlinc writes the methods that
// call an inherited body: with of's type parameters replaced by their
// arguments in cls's supertype, so that test(T) of Cond<T> is test(Fin)
// in a subtype of Cond<Fin>. A result that becomes a primitive is its
// box if boxed, as an override's is. A suspend member's continuation and
// Object result stay as they are. It is f's own descriptor for a
// composable member, and where an argument is a value class, which would
// mangle the name; a result that becomes Unit stays f's.
func inheritedDesc(cls, of *types.ClassSym, f *types.FunSym, boxed bool) string {
	fd := funDesc(f)
	if f == nil || cls == of || f.Composable {
		return fd
	}
	sub := superSubst(cls, of)
	if len(sub) == 0 {
		return fd
	}
	params := bridgeParams(f)
	pds := cf.DescParams(fd)
	own := len(params)
	if f.Suspend {
		own++ // its continuation
	}
	if len(pds) != own {
		return fd
	}
	var sb strings.Builder
	sb.WriteByte('(')
	for i, p := range params {
		t := sub.Apply(p.Type)
		was, ok := types.ParamDesc(p.Type)
		now, ok2 := types.ParamDesc(t)
		switch {
		case !ok || !ok2 || was == now:
			sb.WriteString(pds[i])
		case types.Unboxed(t) || types.Mangles(t):
			return fd
		default:
			sb.WriteString(now)
		}
	}
	if f.Suspend {
		sb.WriteString(pds[len(params)])
		sb.WriteByte(')')
		sb.WriteString(cf.RetDesc(fd))
		return sb.String()
	}
	sb.WriteByte(')')
	ret := sub.Apply(f.Ret)
	was, ok := types.RetDesc(f.Ret)
	now, ok2 := types.RetDesc(ret)
	switch {
	case !ok || !ok2 || was == now:
		sb.WriteString(cf.RetDesc(fd))
	case types.Unboxed(ret):
		return fd
	case ret.K == types.Unit:
		// As the member returns it: kc's Unit type doesn't tell Unit,
		// which kotlinc makes void here, from Unit?, which may be null.
		sb.WriteString(cf.RetDesc(fd))
	case boxed && ret.IsPrimitive():
		sb.WriteString(desc(ret.Nullable()))
	default:
		sb.WriteString(now)
	}
	return sb.String()
}

// inheritedArgs loads the parameters of the method being generated, of
// descriptor d after its receiver, as the arguments of a method of
// descriptor target: see inheritedDesc.
func (g *gen) inheritedArgs(d, target string) {
	to := cf.DescParams(target)
	for i, pd := range cf.DescParams(d) {
		g.code.Local(loadOpOf(pd), g.code.AllocLocal(pd))
		g.convertDesc(pd, to[i])
	}
}

// superSubst maps the type parameters of class of to their arguments in
// the supertype of cls that it is.
func superSubst(cls, of *types.ClassSym) types.Subst {
	seen := map[*types.ClassSym]bool{cls: true}
	queue := []types.Type{cls.This()}
	for len(queue) > 0 {
		t := queue[0]
		queue = queue[1:]
		if t.C == of {
			return argSubst(t)
		}
		t.C.Ensure()
		s := argSubst(t)
		for _, st := range t.C.Supers {
			if st = s.Apply(st); st.K == types.Class && st.C != nil && !seen[st.C] {
				seen[st.C] = true
				queue = append(queue, st)
			}
		}
	}
	return nil
}

// implsOf returns the DefaultImpls class of interface cls, whose class is
// iface, begun by an earlier call or new.
func (g *gen) implsOf(cls *types.ClassSym, iface *cf.Class) *cf.Class {
	if c := g.shared.begun[cls]; c != nil {
		return c
	}
	c := g.newClass(cf.AccPublic|cf.AccFinal|cf.AccSuper, cls.Name+"$DefaultImpls", "java/lang/Object")
	c.SourceFile = iface.SourceFile
	g.shared.begun[cls] = c
	return c
}

// annotationsHolder returns the class that holds the $annotations methods
// of the properties of class cls, whose class is c: as kotlinc writes
// them, an interface's DefaultImpls, if it has one, else c.
func (g *gen) annotationsHolder(c *cf.Class, cls *types.ClassSym) *cf.Class {
	if cls.HasDefaultImpls() || cls.JVMCompat {
		return g.implsOf(cls, c)
	}
	return c
}

// stubAccess returns the access flags of a @JvmStatic stub in the class
// being generated: final, except in an interface, where the JVM allows no
// final methods.
func (g *gen) stubAccess() uint16 {
	if g.cls.Access&cf.AccInterface != 0 {
		return cf.AccPublic | cf.AccStatic
	}
	return cf.AccPublic | cf.AccStatic | cf.AccFinal
}

// protected returns the flags of a protected member's stub, which are
// access for a public one: a protected member of a companion is for the
// subclasses of its outer class, as its static method there is.
func protected(access uint16) uint16 {
	return access&^cf.AccPublic | cf.AccProtected
}

// staticStub generates the static method of descriptor d that calls the
// method of companion comp with the same name and descriptor: a private
// one for a private method, which it calls through its accessor, as
// kotlinc does.
func (g *gen) staticStub(fd *syntax.FunDecl, comp *types.ClassSym, d string, varargs bool, params []*types.VarSym) {
	access := g.stubAccess() | synthetic(&fd.Modifiers)
	if varargs {
		access |= cf.AccVarargs
	}
	private := fd.Sym.Private && !fd.Sym.External
	if private {
		access = access&^cf.AccPublic | cf.AccPrivate
	}
	if fd.Visibility == syntax.Protected {
		access = protected(access)
	}
	name := fd.Sym.JVM()
	if fd.Sym.External && d == funDesc(fd.Sym) {
		// The native method, which the companion's calls: see external.
		g.cls.AddAbstractMethod(access|cf.AccNative, name, d)
	} else {
		g.code = g.cls.NewMethod(access, name, d)
	}
	if access&cf.AccSynthetic == 0 {
		g.signParams(g.cls.LastMethod(), fd.Sym, fd, d, types.InvalidType, params, nil)
	}
	stubAnnotations(g.cls.LastMethod(), fd, fd.Sym.Ext, params)
	if fd.Sym.External && d == funDesc(fd.Sym) {
		return
	}
	g.code.Line(fd.P.Line)
	g.objectRef(comp)
	for _, pd := range cf.DescParams(d) {
		g.code.Local(loadOpOf(pd), g.code.AllocLocal(pd))
	}
	if private {
		// The companion's private method, through its accessor.
		g.shared.methods[privateMethod{class: comp.Name, name: name, desc: d}] = true
		g.code.Invoke(cf.INVOKESTATIC, comp.Name, "access$"+name, "(L"+comp.Name+";"+d[1:])
	} else {
		g.code.Invoke(cf.INVOKEVIRTUAL, comp.Name, name, d)
	}
	g.code.Op(returnOpOf(cf.RetDesc(d)))
	g.check()
}

// defaultImpls generates the DefaultImpls class of an interface compiled
// with -jvm-default=enable or annotated @JvmDefaultWithCompatibility, for
// code compiled to call the bodies of its members there, as kotlinc
// writes it: for each member with a body, its own and those it inherits
// from Kotlin interfaces, a static method that takes the interface first
// and calls the interface's static access$name$jd, which calls the member
// with invokespecial; and for each of its own functions with default
// values, a name$default method that calls the interface's.
func (g *gen) defaultImpls(cd *syntax.ClassDecl, iface *cf.Class) *cf.Class {
	if c := g.shared.impls[cd.Sym]; c != nil && !cd.Sym.JVMCompat {
		// An interface compiled without JVM default methods, or one with
		// only the forwarders of implsClass.
		return c
	}
	if !cd.Interface || !cd.Sym.JVMCompat {
		return nil
	}
	own := ownBodies(cd.Sym)
	declared := declaredDescs(cd.Sym)
	var ms []defaultBody
	for _, m := range allBodies(cd.Sym) {
		if !overrides(own, m) && !overriddenAs(declared, cd.Sym, m) {
			ms = append(ms, m)
		}
	}
	defaults := false
	for _, b := range own {
		defaults = defaults || b.decl != nil && hasDefaults(b.decl.Params)
	}
	begun := g.shared.begun[cd.Sym] // with $annotations methods
	if len(ms) == 0 && !defaults && (begun == nil || begun.NumMethods() == 0) {
		return nil
	}
	self := "L" + iface.Name + ";"
	c := g.implsOf(cd.Sym, iface)
	body := func(m defaultBody) {
		// As kotlinc writes them, the accessor returns a result that the
		// interface's type arguments make a primitive as it is, and the
		// DefaultImpls method its box.
		md, jdd := m.desc, m.desc
		if m.fun != nil && m.owner != nil {
			md, jdd = inheritedDesc(cd.Sym, m.owner, m.fun, true), inheritedDesc(cd.Sym, m.owner, m.fun, false)
		}
		if f := m.fun; f != nil && !f.Suspend && f.Ret.IsPrimitive() && cf.RetDesc(jdd) == desc(f.Ret.Nullable()) {
			// An override's, which returns the box itself.
			jdd = jdd[:strings.IndexByte(jdd, ')')+1] + desc(f.Ret)
		}
		d := "(" + self + md[1:]
		ret := cf.RetDesc(md)
		jd := "access$" + m.name + "$jd"
		code := iface.NewMethod(cf.AccPublic|cf.AccStatic|cf.AccSynthetic, jd, "("+self+jdd[1:])
		g.code = code
		code.Local(cf.ALOAD, code.AllocLocal(self))
		g.inheritedArgs(jdd, m.desc)
		code.InvokeSpecialInterface(iface.Name, m.name, m.desc)
		g.convertDesc(cf.RetDesc(m.desc), cf.RetDesc(jdd))
		code.Op(returnOpOf(cf.RetDesc(jdd)))
		if err := code.Err(); err != nil {
			panic(err)
		}
		code = c.NewMethod(cf.AccPublic|cf.AccStatic|m.synthetic(), m.name, d)
		c.LastMethod().NameParams(thisParam)
		if !m.hidden && m.fun != nil {
			g.signInherited(c.LastMethod(), cd.Sym, m.owner, m.fun, md)
		}
		g.code = code
		if m.line > 0 {
			code.Line(m.line)
		}
		// As kotlinc writes them, they are deprecated: code compiled
		// against the interface calls its default methods.
		ref := c.LastMethod()
		ref.Deprecate()
		defaultBodyAnnotations(ref, m, cd.Sym)
		ref.Annotate(cf.Annotation{Type: "Ljava/lang/Deprecated;"}, true)
		nullability(methodAdder(ref), m.ret)
		nullability(paramAdder(ref, 0), types.ClassType(cd.Sym))
		from := 1
		if m.recv != nil {
			nullability(paramAdder(ref, 1), *m.recv)
			from = 2
		}
		for i, p := range m.params {
			nullability(paramAdder(ref, from+i), p.Type)
		}
		pds := cf.DescParams(d)
		slots := make([]int, len(pds))
		for i, pd := range pds {
			slots[i] = code.AllocLocal(pd)
		}
		code.NameLocal(slots[0], "$this")
		ps := slots[1:]
		if m.recv != nil && len(m.params) == len(ps)-1 {
			code.NameLocal(ps[0], "$receiver")
			g.checkParam(ps[0], *m.recv, "$receiver")
			ps = ps[1:]
		}
		if len(m.params) == len(ps) {
			for i, p := range m.params {
				code.NameLocal(ps[i], p.Name)
				g.checkParam(ps[i], p.Type, p.Name)
			}
		}
		for i, pd := range pds {
			code.Local(loadOpOf(pd), slots[i])
		}
		code.InvokeStaticInterface(iface.Name, jd, "("+self+jdd[1:])
		g.convertDesc(cf.RetDesc(jdd), ret)
		code.Op(returnOpOf(ret))
		if err := code.Err(); err != nil {
			panic(err)
		}
	}
	nown := 0 // its own bodies, which come first in ms
	for _, m := range own {
		if !m.abstract {
			body(m)
			nown++
		}
		if m.decl != nil && m.decl.Sym.ComposeDefaults && !m.abstract {
			// The forwarder of the stub that kotlinc's Compose plugin
			// keeps: see composeDefaultsStub.
			for _, s := range composeStubs(m.decl.Sym) {
				stub := m
				stub.name, stub.desc, stub.fun, stub.params = s.name, s.desc, nil, nil
				body(stub)
			}
		}
		if m.decl != nil && hasDefaults(m.decl.Params) && !m.decl.Sym.Composable {
			// name$default, which calls the interface's.
			i := strings.IndexByte(m.desc, ')')
			d := defaultsDesc("("+self+m.desc[1:], m.decl.Sym.Params, types.DefaultBits(m.decl.Sym), objMarker)
			code := c.NewMethod(cf.AccPublic|cf.AccStatic|cf.AccSynthetic, m.name+"$default", d)
			code.Line(m.line)
			for _, pd := range cf.DescParams(d) {
				code.Local(loadOpOf(pd), code.AllocLocal(pd))
			}
			code.InvokeStaticInterface(iface.Name, m.name+"$default", d)
			code.Op(returnOpOf(m.desc[i+1:]))
			if err := code.Err(); err != nil {
				panic(err)
			}
		}
	}
	for _, m := range ms[nown:] {
		body(m)
	}
	return c
}

// declaredDescs returns the JVM names and descriptors of the members,
// abstract or not, that Kotlin interface s and the interfaces with
// default methods that it inherits declare.
func declaredDescs(s *types.ClassSym) map[string]bool {
	out := map[string]bool{}
	visited := map[*types.ClassSym]bool{}
	var visit func(s *types.ClassSym)
	visit = func(s *types.ClassSym) {
		if visited[s] {
			return
		}
		visited[s] = true
		for _, m := range ownBodies(s) {
			out[m.name+m.desc] = true
		}
		for _, i := range s.Interfaces {
			if i.JVMDefault {
				visit(i)
			}
		}
	}
	visit(s)
	return out
}

// overriddenAs reports whether inherited member m has, as cls sees it, the
// descriptor of a member in declared, which overrides it with the type
// arguments in place: test(String) of a subinterface of Foo<String>
// overrides test(T) of Foo<T>, and cls has the one method, the
// override's. See inheritedDesc.
func overriddenAs(declared map[string]bool, cls *types.ClassSym, m defaultBody) bool {
	if m.fun == nil || m.owner == nil {
		return false
	}
	d := inheritedDesc(cls, m.owner, m.fun, true)
	return d != m.desc && declared[m.name+d]
}

// overrides reports whether one of an interface's own members, own,
// overrides inherited member m with another result type, as String
// build() does Any build(): the interface's DefaultImpls has no method
// for m.
func overrides(own []defaultBody, m defaultBody) bool {
	params := m.desc[:strings.IndexByte(m.desc, ')')]
	for _, o := range own {
		if o.name == m.name && o.desc != m.desc && strings.HasPrefix(o.desc, params+")") {
			return true
		}
	}
	return false
}

// defaultBody is a member of a Kotlin interface compiled with JVM default
// methods: a function or a property accessor, with a body unless abstract.
type defaultBody struct {
	name, desc string
	params     []*types.VarSym
	ret        types.Type
	abstract   bool
	// decl is the program's function, line the line of the program's
	// member, 0 for the class path's.
	decl *syntax.FunDecl
	line int
	// owner is the interface that declares it; hidden is set if it is
	// @Deprecated(level = HIDDEN), which kotlinc makes synthetic.
	owner  *types.ClassSym
	hidden bool
	// accessor is the program's property accessor, when it is one: the
	// accessor acc of property prop, site "get" or "set".
	accessor *types.FunSym
	prop     *syntax.PropDecl
	acc      *syntax.FunDecl
	site     string
	// recv is the receiver of a member extension, which the method takes
	// first.
	recv *types.Type
	// fun is the member, for its generic signature.
	fun *types.FunSym
}

// of returns m as the body of member f, with f's extension receiver.
func (m defaultBody) of(f *types.FunSym) defaultBody {
	m.fun = f
	if f.Ext && len(f.Contexts) == 0 {
		m.recv = &f.Recv
	}
	return m
}

func (m defaultBody) synthetic() uint16 {
	if m.hidden {
		return cf.AccSynthetic
	}
	return 0
}

// ownBodies returns the members that interface s declares and that other
// classes see, the program's in declaration order: those with bodies,
// and the abstract ones, which hide the bodies of the members they
// override.
func ownBodies(s *types.ClassSym) []defaultBody {
	var out []defaultBody
	if cd, ok := s.Decl.(*syntax.ClassDecl); ok && !s.External {
		for _, m := range cd.Members {
			switch m := m.(type) {
			case *syntax.FunDecl:
				if f := m.Sym; f != nil && m.Visibility != syntax.Private {
					abstract := f.Abstract || m.Body == nil && m.ExprBody == nil
					out = append(out, defaultBody{f.JVM(), funDesc(f), f.Params, f.Ret, abstract, m, m.P.Line, s, f.Hidden, nil, nil, nil, "", nil, nil}.of(f))
				}
			case *syntax.PropDecl:
				p := m.Sym
				if p == nil || m.Visibility == syntax.Private {
					continue
				}
				get := defaultBody{name: types.GetterJVM(p), desc: "()" + desc(types.GetterType(p)), ret: types.GetterType(p), abstract: true}
				if a := m.Getter; a != nil && a.Sym != nil && (a.Body != nil || a.ExprBody != nil) {
					f := a.Sym
					get = defaultBody{f.JVM(), funDesc(f), f.Params, f.Ret, false, nil, a.P.Line, s, f.Hidden, f, m, a, "get", nil, nil}.of(f)
				}
				out = append(out, get)
				if !p.Mutable {
					continue
				}
				set := defaultBody{name: types.SetterJVM(p), desc: "(" + desc(types.FieldType(p)) + ")V", ret: types.UnitType, abstract: true}
				if a := m.Setter; a != nil && a.Sym != nil && (a.Body != nil || a.ExprBody != nil) {
					f := a.Sym
					set = defaultBody{f.JVM(), funDesc(f), f.Params, f.Ret, false, nil, a.P.Line, s, f.Hidden, f, m, a, "set", nil, nil}.of(f)
				}
				out = append(out, set)
			}
		}
		return out
	}
	s.Ensure()
	add := func(f *types.FunSym) {
		if f != nil && !f.Static && !f.Platform {
			out = append(out, defaultBody{name: f.JVM(), desc: funDesc(f), params: f.Params, ret: f.Ret, abstract: f.Abstract, owner: s, hidden: f.Hidden}.of(f))
		}
	}
	for _, name := range slices.Sorted(maps.Keys(s.Methods)) {
		for _, f := range s.Methods[name] {
			add(f)
		}
	}
	for _, name := range slices.Sorted(maps.Keys(s.ExtMethods)) {
		for _, f := range s.ExtMethods[name] {
			add(f)
		}
	}
	for _, name := range slices.Sorted(maps.Keys(s.KProps)) {
		add(s.KProps[name].Getter)
		add(s.KProps[name].Setter)
	}
	for _, name := range slices.Sorted(maps.Keys(s.ExtProps)) {
		for _, f := range s.ExtProps[name] {
			add(f)
			add(f.ExtSetter)
		}
	}
	return out
}

// allBodies returns the members with bodies that Kotlin interface s has
// as default methods, its own first, then those it inherits from other
// such interfaces without overriding them, as kotlinc lists them.
func allBodies(s *types.ClassSym) []defaultBody {
	var out []defaultBody
	seen := map[string]bool{} // by name and descriptor
	visited := map[*types.ClassSym]bool{}
	var visit func(s *types.ClassSym)
	visit = func(s *types.ClassSym) {
		if visited[s] {
			return
		}
		visited[s] = true
		for _, m := range ownBodies(s) {
			if k := m.name + m.desc; !seen[k] {
				seen[k] = true
				if !m.abstract {
					out = append(out, m)
				}
			}
		}
		for _, i := range s.Interfaces {
			if i.JVMDefault {
				visit(i)
			}
		}
	}
	visit(s)
	return out
}

// defaultBridges gives class cd, compiled as with kotlinc's
// -jvm-default=enable, a bridge for each member with a body that it
// inherits from the default method of a Kotlin interface it implements,
// and that neither it nor its superclass implements or inherits: it
// calls the default method with invokespecial, as kotlinc writes them.
func (g *gen) defaultBridges(cd *syntax.ClassDecl, c *cf.Class) {
	cls := cd.Sym
	declared := map[string]bool{}
	for _, i := range cls.Interfaces {
		if i.JVMDefault {
			maps.Copy(declared, declaredDescs(i))
		}
	}
	// erased adds the synthetic bridge of descriptor d that calls the
	// class's method name of descriptor md: what callers through an
	// interface whose member has the erased descriptor call.
	erased := func(name, d, md string) {
		g.code = c.NewMethod(cf.AccPublic|cf.AccBridge|cf.AccSynthetic, name, d)
		g.code.Local(cf.ALOAD, g.code.AllocLocal("L"+cls.Name+";"))
		g.inheritedArgs(d, md)
		g.code.Invoke(cf.INVOKEVIRTUAL, cls.Name, name, md)
		g.convertDesc(cf.RetDesc(md), cf.RetDesc(d))
		g.code.Op(returnOpOf(cf.RetDesc(d)))
		if err := g.code.Err(); err != nil {
			panic(err)
		}
	}
	var replaced []defaultBody // by an override with the type arguments
	defer func() {
		for _, m := range replaced {
			if md := inheritedDesc(cls, m.owner, m.fun, true); c.HasMethod(m.name, md) && !c.HasMethod(m.name, m.desc) {
				erased(m.name, m.desc, md)
			}
		}
	}()
	bodies := map[*types.ClassSym][]defaultBody{}
	for _, i := range cls.Interfaces {
		if i.JVMDefault {
			bodies[i] = allBodies(i)
		}
	}
	// overridden reports whether another of the class's interfaces than
	// i has a body that overrides m, which the class inherits instead.
	overridden := func(i *types.ClassSym, m defaultBody) bool {
		for _, j := range cls.Interfaces {
			if j == i {
				continue
			}
			for _, o := range bodies[j] {
				if o.name == m.name && o.desc == m.desc && o.owner != nil && m.owner != nil && o.owner != m.owner && o.owner.IsSubclassOf(m.owner) {
					return true
				}
			}
		}
		return false
	}
	// superErased adds, for bridge m of descriptor md, a bridge for each
	// member with a body that m overrides with another descriptor and
	// that the superclass implements, or has a bridge of: the class's
	// override replaces it there too, as kotlinc's does.
	superErased := func(m defaultBody, md string) {
		if cls.Super == nil || m.owner == nil {
			return
		}
		seen := map[*types.ClassSym]bool{}
		for k := cls.Super; k != nil; k = k.Super {
			for _, i := range k.Interfaces {
				if !i.JVMDefault || seen[i] {
					continue
				}
				seen[i] = true
				for _, t := range allBodies(i) {
					if t.name != m.name || t.owner == nil || t.owner == m.owner || !m.owner.IsSubclassOf(t.owner) || len(cf.DescParams(t.desc)) != len(cf.DescParams(md)) {
						continue
					}
					for _, d := range []string{t.desc, inheritedDesc(cls, t.owner, t.fun, true)} {
						if d != md && d != m.desc && !c.HasMethod(t.name, d) {
							erased(t.name, d, md)
						}
					}
				}
			}
		}
	}
	for _, i := range cls.Interfaces {
		if !i.JVMDefault || cls.Super != nil && cls.Super.IsSubclassOf(i) {
			continue
		}
		for _, m := range bodies[i] {
			if c.HasMethod(m.name, m.desc) || superImplements(cls.Super, m) || cls.Super != nil && cls.Super.IsSubclassOf(m.owner) || overridden(i, m) {
				continue
			}
			if overriddenAs(declared, cls, m) {
				replaced = append(replaced, m)
				continue
			}
			md := m.desc // as the class sees the member
			if m.fun != nil && m.owner != nil {
				md = inheritedDesc(cls, m.owner, m.fun, true)
			}
			if c.HasMethod(m.name, md) {
				continue
			}
			code := c.NewMethod(cf.AccPublic|cf.AccBridge|m.synthetic(), m.name, md)
			ref := c.LastMethod()
			if !m.hidden && m.fun != nil && m.owner != nil {
				fd, _ := m.fun.Decl.(*syntax.FunDecl)
				g.signParams(ref, m.fun, fd, md, types.InvalidType, m.fun.Params, superSubst(cls, m.owner))
			}
			g.bridgeAnnotations(ref, m)
			nullability(methodAdder(ref), m.ret)
			lead := 0
			if m.recv != nil {
				nullability(paramAdder(ref, 0), *m.recv)
				lead = 1
			}
			for i, p := range m.params {
				nullability(paramAdder(ref, lead+i), p.Type)
			}
			code.Line(cd.P.Line)
			code.AllocLocal("L" + cls.Name + ";")
			pds, to := cf.DescParams(md), cf.DescParams(m.desc)
			slots := make([]int, len(pds))
			for j, pd := range pds {
				slots[j] = code.AllocLocal(pd)
				if len(m.params) == len(pds) {
					code.NameLocal(slots[j], m.params[j].Name)
				}
			}
			g.code = code
			code.Local(cf.ALOAD, 0)
			for j, pd := range pds {
				code.Local(loadOpOf(pd), slots[j])
				g.convertDesc(pd, to[j])
			}
			code.InvokeSpecialInterface(i.Name, m.name, m.desc)
			g.convertDesc(cf.RetDesc(m.desc), cf.RetDesc(md))
			code.Op(returnOpOf(cf.RetDesc(md)))
			if err := code.Err(); err != nil {
				panic(err)
			}
			superErased(m, md)
			if md != m.desc {
				erased(m.name, m.desc, md)
			}
			for _, b := range defaultErased(m) {
				k := strings.IndexByte(b, '(')
				switch {
				case c.HasMethod(b[:k], b[k:]) || g.cache().collectionBridge(cls, b):
				case md == m.desc && !m.owner.External:
					// As the interface's own.
					f, params := m.fun, bridgeParams(m.fun)
					switch {
					case m.prop == nil || m.prop.Recv != nil:
						g.bridge(b, m.name, params, types.JVMRet(f), slices.Contains(f.BoxingBridges, b), f.BridgeOf[b], f)
					case m.site == "get":
						g.bridge(b, m.name, nil, types.GetterType(m.prop.Sym), false, nil, nil)
					default:
						g.bridge(b, m.name, params, types.UnitType, false, nil, nil)
					}
				case b[:k] == m.name && !types.Unboxed(m.fun.Ret):
					// A mangled member's converts more than types.
					erased(m.name, b[k:], md)
				}
			}
		}
	}
}

// defaultErased returns the bridges, by name and descriptor, that the
// interface of default method m has for the members m overrides,
// take(Object) for a take(int): as with kotlinc, a class that inherits m
// has them too.
func defaultErased(m defaultBody) []string {
	switch {
	case m.owner == nil || m.fun == nil:
		return nil
	case !m.owner.External && m.prop != nil && m.prop.Recv == nil && m.site == "get":
		return m.prop.Sym.Bridges
	case !m.owner.External && m.prop != nil && m.prop.Recv == nil:
		return m.prop.Sym.SetterBridges
	case !m.owner.External:
		return m.fun.Bridges
	}
	var out []string
	n := len(cf.DescParams(m.desc))
	for nd, access := range m.owner.JVMMethods {
		i := strings.IndexByte(nd, '(')
		if access&cf.AccBridge != 0 && access&cf.AccStatic == 0 && nd[:i] == m.name && nd[i:] != m.desc && len(cf.DescParams(nd[i:])) == n {
			out = append(out, nd)
		}
	}
	slices.Sort(out)
	return out
}

// seenBy returns member f of an interface as cls, which inherits it, sees
// it, with the descriptor inheritedDesc gives it, or nil if that is f's
// own.
func seenBy(cls *types.ClassSym, f *types.FunSym) *types.FunSym {
	md := inheritedDesc(cls, f.Owner, f, true)
	if md == funDesc(f) {
		return nil
	}
	sub := superSubst(cls, f.Owner)
	sf := *f
	sf.Desc = md
	sf.Params = make([]*types.VarSym, len(f.Params))
	for i, p := range f.Params {
		q := *p
		q.Type = sub.Apply(p.Type)
		sf.Params[i] = &q
	}
	if ret := sub.Apply(f.Ret); !f.Suspend && ret.K != types.Unit {
		sf.Ret = ret // else as f returns it: see inheritedDesc
	}
	return &sf
}

// superFun returns member f as the method that super s's call of it
// calls takes and returns it: as s's class, which has the bridge of it
// (see superBridge), or the interface whose DefaultImpls class has its
// body (see superImpls) sees it.
func (g *gen) superFun(s *syntax.Super, f *types.FunSym) *types.FunSym {
	sf := g.superBridge(s.Cls, f)
	if sf == nil && f.Owner != nil && !f.Abstract {
		if impls := superImpls(s, f.Owner); impls != nil {
			sf = seenBy(impls, f)
		}
	}
	if sf == nil {
		return f
	}
	return sf
}

// superGetter returns the getter of property p, which super s reads, as
// superFun does.
func (g *gen) superGetter(s *syntax.Super, p *types.VarSym) *types.FunSym {
	t := types.GetterType(p)
	return g.superFun(s, &types.FunSym{Name: p.Name, JVMName: types.GetterJVM(p), Owner: p.Owner, Resolved: true, Ret: t,
		Composable: p.Composable, Desc: composeGetterDesc(p, "()"+desc(t))})
}

// superSetter returns the setter of property p, which super s writes, as
// superFun does.
func (g *gen) superSetter(s *syntax.Super, p *types.VarSym) *types.FunSym {
	t := types.FieldType(p)
	return g.superFun(s, &types.FunSym{Name: p.Name, JVMName: types.SetterJVM(p), Owner: p.Owner, Resolved: true, Ret: types.UnitType,
		Params: []*types.VarSym{{Name: "value", Type: t, Kind: types.Param, Resolved: true}}, Desc: "(" + desc(t) + ")V"})
}

// superBridge returns, for a call super.f() of class cls's member f that
// cls inherits from the default method of an interface, f as cls sees it
// if cls or a superclass has the bridge of it with that descriptor (see
// defaultBridges), else nil: the bridge with the interface's erased
// descriptor calls the member virtually, so super.f() must call the
// other, as kotlinc's does. A class of the program has it with
// -jvm-default=enable, one of the class path if its class file does.
func (g *gen) superBridge(cls *types.ClassSym, f *types.FunSym) *types.FunSym {
	o := f.Owner
	if cls.Interface || o == nil || !o.Interface || !o.JVMDefault || f.Abstract || f.Static {
		return nil
	}
	sf := seenBy(cls, f)
	if sf == nil {
		return nil
	}
	md := sf.Desc
	opts := g.shared.opts
	for k := cls; k != nil; k = k.Super {
		if opts.Program[k.Name] != nil {
			if k.Super == nil || !k.Super.IsSubclassOf(o) {
				if opts.JVMDefaultCompat && inheritedDesc(k, o, f, true) == md {
					return sf
				}
				return nil
			}
			continue
		}
		if opts.ClassFile == nil {
			return nil
		}
		info, err := opts.ClassFile(k.Name)
		if err != nil {
			return nil
		}
		for _, m := range info.Methods {
			if m.Name == f.JVM() && m.Desc == md {
				return sf
			}
		}
		if k.Super == nil || !k.Super.IsSubclassOf(o) {
			return nil
		}
	}
	return nil
}

// superImplements reports whether class s or a superclass has a method
// that implements interface member m.
func superImplements(s *types.ClassSym, m defaultBody) bool {
	for ; s != nil; s = s.Super {
		s.Ensure()
		for _, fs := range s.Methods {
			for _, f := range fs {
				if !f.Abstract && !f.Static && f.JVM() == m.name && funDesc(f) == m.desc {
					return true
				}
			}
		}
		for _, p := range s.Props {
			if types.GetterJVM(p) == m.name && "()"+desc(types.GetterType(p)) == m.desc {
				return true
			}
		}
		for _, kp := range s.KProps {
			if g := kp.Getter; !g.Abstract && g.JVM() == m.name && funDesc(g) == m.desc {
				return true
			}
		}
	}
	return false
}

// bridgeAnnotations writes the annotations of interface member m on its
// bridge ref, but for nullability's, as kotlinc copies them: JUnit, for
// one, finds a @Rule getter among the class's own methods only.
func (g *gen) bridgeAnnotations(ref cf.MemberRef, m defaultBody) {
	add := methodAdder(ref)
	switch {
	case m.decl != nil:
		writeAnnotations(add, m.decl.Annotations, all)
		if deprecated(m.decl.Annotations) {
			ref.Deprecate()
		}
		i := 0
		if m.decl.RecvSym != nil {
			writeAnnotations(paramAdder(ref, 0), m.decl.RecvAnnotations, site("receiver"))
			i = 1
		}
		for j, p := range m.decl.Params {
			writeAnnotations(paramAdder(ref, i+j), p.Annotations, all)
		}
	case m.acc != nil:
		writeAnnotations(add, m.acc.Annotations, all)
		g.accessorAnnotations(ref, m.prop, m.site)
		for j, p := range m.acc.Params {
			writeAnnotations(paramAdder(ref, j), p.Annotations, all)
		}
	case m.owner != nil && m.owner.MethodAnnotations != nil:
		as, err := m.owner.MethodAnnotations(m.name, m.desc)
		if err != nil {
			return
		}
		if as.Deprecated {
			ref.Deprecate()
		}
		copyAnnotations(add, as.Visible, true)
		copyAnnotations(add, as.Invisible, false)
		for i, ps := range as.VisibleParams {
			copyAnnotations(paramAdder(ref, i), ps, true)
		}
		for i, ps := range as.InvisibleParams {
			copyAnnotations(paramAdder(ref, i), ps, false)
		}
	}
}

func copyAnnotations(add adder, as []cf.Annotation, visible bool) {
	for _, a := range as {
		if a.Type != "Lorg/jetbrains/annotations/NotNull;" && a.Type != "Lorg/jetbrains/annotations/Nullable;" {
			add(a, visible)
		}
	}
}
