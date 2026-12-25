package codegen

import (
	"slices"
	"strings"

	cf "github.com/barteo/kotlin-compiler-go/internal/classfile"
	"github.com/barteo/kotlin-compiler-go/internal/syntax"
	"github.com/barteo/kotlin-compiler-go/internal/types"
)

// @JvmExposeBoxed exposes to Java the functions, constructors and
// accessors of the program that take or return value classes unboxed,
// which Java can't call by their mangled names or with the underlying
// values: each also gets a boxed form, a method that takes and returns
// the boxes of the value classes (the checker decides which, see
// types.Exposure). As with kotlinc's JvmInlineClassLowering, the boxed
// form unboxes its arguments, calls the declaration and boxes its result;
// it carries the @JvmExposeBoxed annotation, which the declaration
// doesn't, and the declaration's other annotations but @JvmName.

// boxedType returns t, as a boxed form takes or returns it: the box of a
// value class.
func boxedType(t types.Type) types.Type {
	if types.IsValue(types.HeldAs(t)) {
		return types.Boxed(t)
	}
	return t
}

// boxedVars returns copies of vs with their types boxed.
func boxedVars(vs []*types.VarSym) []*types.VarSym {
	out := make([]*types.VarSym, len(vs))
	for i, v := range vs {
		c := *v
		c.Type = boxedType(v.Type)
		out[i] = &c
	}
	return out
}

// boxedSym returns the boxed form of function f, named name: a copy that
// takes and returns the boxes of value classes.
func boxedSym(f *types.FunSym, name string) *types.FunSym {
	b := *f
	b.JVMName, b.Module, b.Exposed = name, "", nil
	b.Params = boxedVars(f.Params)
	b.Contexts = boxedVars(f.Contexts)
	if f.Ext {
		b.Recv = boxedType(f.Recv)
	}
	b.Ret = boxedType(f.Ret)
	b.BoxedRet = false
	return &b
}

// boundedByResult reports whether type parameter p is bounded by
// kotlin.Result. A boxed form of a function with one has no generic
// signature, as kotlinc's: it would be the function's own, which keeps its
// name, and Java's calls ambiguous.
func boundedByResult(p *types.TypeParamSym) bool {
	b := types.HeldAs(p.ErasureBound())
	return types.IsValue(b) && b.C.KotlinName == "kotlin/Result"
}

// exposedAnnotation returns the @JvmExposeBoxed annotation of the boxed
// form of exposure e.
func exposedAnnotation(e *types.Exposure) cf.Annotation {
	a := cf.Annotation{Type: "Lkotlin/jvm/JvmExposeBoxed;"}
	if e.Arg != nil {
		a.Values = []cf.ElementPair{{Name: "jvmName", Value: cf.ElementValue{Tag: 's', Const: *e.Arg}}}
	}
	return a
}

// withoutJvmName returns as without @JvmName, which a boxed form doesn't
// carry: its name is its own.
func withoutJvmName(as []syntax.Annotation, target string) []syntax.Annotation {
	var out []syntax.Annotation
	for _, a := range as {
		if a.Is("JvmName") && (a.Target == "" || a.Target == target) {
			continue
		}
		out = append(out, a)
	}
	return out
}

// exposedFun generates the boxed form of function fd, if @JvmExposeBoxed
// exposes it: a method of the class being generated, static if access
// says so, that calls fd's.
func (g *gen) exposedFun(fd *syntax.FunDecl, access uint16) {
	g.exposedFunOf(fd, access, nil)
}

// exposedCall returns what calls f from its boxed form with the given
// access: recv, if not nil, loads the receiver, and call calls f. comp,
// if not nil, is the companion whose @JvmStatic f the boxed form, a
// static method of its outer class, calls.
func (g *gen) exposedCall(f *types.FunSym, access uint16, comp *types.ClassSym) (recv, call func()) {
	switch {
	case comp != nil:
		return func() { g.objectRef(comp) }, func() { g.code.Invoke(cf.INVOKEVIRTUAL, comp.Name, f.JVM(), funDesc(f)) }
	case access&cf.AccStatic != 0:
		return nil, func() { g.code.Invoke(cf.INVOKESTATIC, g.cls.Name, f.JVM(), funDesc(f)) }
	}
	return nil, func() { g.invokeVirtual(g.owner, f.JVM(), funDesc(f)) }
}

// exposedSynthesized generates the boxed form of a data class's
// componentN or copy f, which the class's @JvmExposeBoxed exposes.
func (g *gen) exposedSynthesized(f *types.FunSym) {
	if f.Exposed == nil {
		return
	}
	recv, call := g.exposedCall(f, cf.AccPublic, nil)
	g.exposedMethod(f, nil, f.Exposed, cf.AccPublic, func(adder) {}, recv, call)
}

// exposedFunOf is exposedFun, of the outer class's static method of
// companion comp's @JvmStatic fd if comp isn't nil.
func (g *gen) exposedFunOf(fd *syntax.FunDecl, access uint16, comp *types.ClassSym) {
	f := fd.Sym
	if f == nil || f.Exposed == nil {
		return
	}
	exposed := func(f *types.FunSym, fd *syntax.FunDecl) {
		recv, call := g.exposedCall(f, access, comp)
		g.exposedMethod(f, fd, f.Exposed, access, func(add adder) {
			writeAnnotations(add, withoutJvmName(fd.Annotations, ""), all)
		}, recv, call)
	}
	exposed(f, fd)
	// And, as kotlinc, the boxed forms of its @JvmOverloads overloads,
	// each calling the overload.
	for _, o := range overloadsOf(fd) {
		fo, fdo := *f, *fd
		fo.JVMName, fo.Params = f.JVM(), taken(f.Params, o.omitted)
		fdo.Sym, fdo.Params = &fo, nil
		for i, p := range fd.Params {
			if !o.omitted.has(i) {
				fdo.Params = append(fdo.Params, p)
			}
		}
		exposed(&fo, &fdo)
	}
}

// accessorSym returns the function that is property p's getter, or its
// setter, and its declaration if custom: a default accessor's is made
// up, with the property's context parameters and receiver.
func accessorSym(p *types.VarSym, getter bool) (*types.FunSym, *syntax.FunDecl) {
	custom := p.Setter
	if getter {
		custom = p.Getter
	}
	if custom != nil {
		fd, _ := custom.Decl.(*syntax.FunDecl)
		return custom, fd
	}
	f := &types.FunSym{Name: types.GetterName(p.Name), JVMName: types.GetterJVM(p), Owner: p.Owner, Ret: types.GetterType(p), Contexts: p.Contexts}
	if !getter {
		f.Name, f.JVMName, f.Ret = types.SetterName(p.Name), types.SetterJVM(p), types.UnitType
		f.Params = []*types.VarSym{{Name: "<set-?>", Type: types.FieldType(p), Kind: types.Param}}
	}
	if pd, ok := p.Decl.(*syntax.PropDecl); ok && pd.Recv != nil && pd.Recv.Known != nil {
		f.Ext, f.Recv = true, *pd.Recv.Known
	}
	return f, nil
}

// exposedAccessor generates the boxed form of property p's getter, or
// its setter, if @JvmExposeBoxed exposes it: a method of the class being
// generated, static if access says so, that calls the accessor.
func (g *gen) exposedAccessor(p *types.VarSym, getter bool, access uint16) {
	g.exposedAccessorOf(p, getter, access, nil)
}

// exposedAccessorOf is exposedAccessor, of the outer class's static
// accessor of companion comp's property p if comp isn't nil.
func (g *gen) exposedAccessorOf(p *types.VarSym, getter bool, access uint16, comp *types.ClassSym) {
	e, target := p.ExposedSetter, "set"
	if getter {
		e, target = p.ExposedGetter, "get"
	}
	if e == nil {
		return
	}
	f, fd := accessorSym(p, getter)
	recv, call := g.exposedCall(f, access, comp)
	as, _, _ := g.classPropAnnotations(p)
	if pd, ok := p.Decl.(*syntax.PropDecl); ok {
		as = pd.Annotations
	}
	g.exposedMethod(f, fd, e, access, func(add adder) {
		writeAnnotations(add, withoutJvmName(as, target), site(target))
		if fd != nil {
			writeAnnotations(add, withoutJvmName(fd.Annotations, ""), all)
		}
	}, recv, call)
}

// exposedMethod generates the boxed form of function f, exposed by e:
// annotate writes its annotations, before its @JvmExposeBoxed and the
// nullability ones. Its access is access, made final; call calls f with
// the receiver, if f's method isn't static, and the arguments on the
// stack.
//
// recv, if not nil, loads the receiver, after this if the method isn't
// static: a value class's member's is the box's value, read from this,
// and a companion's @JvmStatic member's the companion.
func (g *gen) exposedMethod(f *types.FunSym, fd *syntax.FunDecl, e *types.Exposure, access uint16, annotate func(adder), recv, call func()) {
	b := boxedSym(f, e.Name)
	d := funDesc(b)
	if g.cls.HasMethod(e.Name, d) {
		// An override's bridge in a value class is already the method.
		return
	}
	access = access&^(cf.AccSynthetic|cf.AccBridge) | cf.AccFinal
	if fd != nil && reifiedInline(fd) {
		// As kotlinc, which hides a reified inline function from Java.
		access |= cf.AccSynthetic
	}
	if varargs(f) {
		access |= cf.AccVarargs
	}
	g.code = g.cls.NewMethod(access, e.Name, d)
	m := g.cls.LastMethod()
	if slices.ContainsFunc(f.TypeParams, boundedByResult) {
		g.nameFun(m, f, fd, f.Params, nil)
	} else {
		g.signFun(m, f, fd, d, types.InvalidType) // with T, of a T : V
	}
	g.cls.Throws(f.Throws...)

	add := methodAdder(m)
	annotate(add)
	add(exposedAnnotation(e), false)
	if fd != nil && deprecated(fd.Annotations) {
		m.Deprecate()
	}
	nullability(add, b.Ret)
	i := 0
	for _, p := range b.Contexts {
		nullability(paramAdder(m, i), p.Type)
		i++
	}
	if b.Ext {
		nullability(paramAdder(m, i), b.Recv)
		i++
	}
	for j, p := range b.Params {
		if fd != nil && j < len(fd.Params) {
			writeAnnotations(paramAdder(m, i), fd.Params[j].Annotations, all)
		}
		nullability(paramAdder(m, i), p.Type)
		i++
	}

	if fd != nil {
		g.code.Line(fd.P.Line)
	}
	if access&cf.AccStatic == 0 {
		g.code.Local(cf.ALOAD, g.code.AllocLocal("L"+g.cls.Name+";"))
	}
	if recv != nil {
		recv()
	}
	g.exposedArgs(f, b)
	call()
	g.coerce(types.JVMRet(f), b.Ret)
	g.code.Op(returnOpOf(desc(b.Ret)))
	g.check()
}

// exposedArgs loads the parameters of boxed form b of f, checking those
// that can't be null, and unboxes the value classes f takes unboxed.
func (g *gen) exposedArgs(f, b *types.FunSym) {
	load := func(from, to types.Type, name string) {
		slot := g.code.AllocLocal(desc(from))
		g.code.NameLocal(slot, name)
		g.checkParam(slot, from, name)
		g.code.Local(loadOp(from), slot)
		g.coerce(from, to)
	}
	for i, p := range b.Contexts {
		load(p.Type, f.Contexts[i].Type, p.Name)
	}
	if b.Ext {
		load(b.Recv, f.Recv, "<this>")
	}
	for i, p := range b.Params {
		load(p.Type, f.Params[i].Type, p.Name)
	}
}

// exposedInPlace reports whether constructor f, which @JvmExposeBoxed
// exposes, takes only value classes that are boxed anyway, as an Int
// class's nullable type: as with kotlinc, it is its own boxed form,
// public rather than private.
func exposedInPlace(f *types.FunSym) bool {
	return f.Exposed != nil && !f.Owner.Value && ctorJVMDesc(boxedSym(f, "<init>")) == ctorJVMDesc(f)
}

// exposedCtor generates the boxed form of constructor f of a class other
// than a value class, if @JvmExposeBoxed exposes it: a public
// constructor that unboxes its arguments and calls f. mods are f's
// modifiers, and params or ctorParams its parameters' declarations.
func (g *gen) exposedCtor(f *types.FunSym, mods *syntax.Modifiers, params []*syntax.Param, ctorParams []*syntax.CtorParam) {
	if f == nil || f.Exposed == nil || f.Owner.Value || exposedInPlace(f) {
		return
	}
	cls := f.Owner
	b := boxedSym(f, "<init>")
	d := ctorJVMDesc(b)
	access := uint16(cf.AccPublic)
	if hasVararg(f.Params) {
		access |= cf.AccVarargs
	}
	g.code = g.cls.NewMethod(access, "<init>", d)
	m := g.cls.LastMethod()
	ps := params
	if ctorParams != nil {
		ps = make([]*syntax.Param, len(ctorParams))
		for i, cp := range ctorParams {
			p := cp.Param
			p.Vararg = p.Vararg || cp.Modifiers.Vararg
			ps[i] = &p
		}
	}
	g.signCtor(m, cls, f, ps, d, mods.Annotations)
	skip := len(cf.DescParams(d)) - len(f.Params)
	g.annotateCtor(m, mods, b.Params, params, ctorParams, skip, false)
	methodAdder(m)(exposedAnnotation(f.Exposed), false)
	g.code.Line(declPos(cls.Decl).Line)
	g.code.Local(cf.ALOAD, g.code.AllocLocal("L"+cls.Name+";"))
	for _, pd := range cf.DescParams(d)[:skip] {
		g.code.Local(loadOpOf(pd), g.code.AllocLocal(pd)) // an inner class's outer instance
	}
	for i, p := range b.Params {
		slot := g.code.AllocLocal(desc(p.Type))
		g.code.NameLocal(slot, p.Name)
		g.checkParam(slot, p.Type, p.Name)
		g.code.Local(loadOp(p.Type), slot)
		g.coerce(p.Type, f.Params[i].Type)
	}
	g.code.Invoke(cf.INVOKESPECIAL, cls.Name, "<init>", ctorJVMDesc(f))
	g.code.Op(cf.RETURN)
	g.check()
}

// boxingMarker is the descriptor of the marker that the box constructor
// of a value class whose primary constructor @JvmExposeBoxed exposes
// takes last, as kotlinc's: the exposed constructor, public, has the box
// constructor's parameters otherwise.
const boxingMarker = "Lkotlin/jvm/internal/BoxingConstructorMarker;"

// boxCtorDesc returns the descriptor of the box constructor of value
// class cls, whose underlying value has descriptor ud.
func boxCtorDesc(cls *types.ClassSym, ud string) string {
	if cls.Ctor != nil && cls.Ctor.Exposed != nil {
		return "(" + ud + boxingMarker + ")V"
	}
	return "(" + ud + ")V"
}

// callBoxCtor calls the box constructor of value class cls on the underlying
// value on the stack, below the uninitialized box.
func (g *gen) callBoxCtor(cls *types.ClassSym, ud string) {
	d := boxCtorDesc(cls, ud)
	if strings.HasSuffix(d, boxingMarker+")V") {
		g.code.Op(cf.ACONST_NULL)
	}
	g.code.Invoke(cf.INVOKESPECIAL, cls.Name, "<init>", d)
}

// exposedValueMember generates the boxed form of member fd of the value
// class being generated, a function or a property's accessor, if
// @JvmExposeBoxed exposes it: an instance method of the box that calls
// fd's static method with the box's value.
func (g *gen) exposedValueMember(fd *syntax.FunDecl) {
	if e, as := valueExposure(fd); e != nil {
		g.exposedValueMethod(fd, e, as)
	}
}

// valueExposure returns how @JvmExposeBoxed exposes value class member
// fd, a function or an accessor, if it does, and the annotations its
// boxed form copies.
func valueExposure(fd *syntax.FunDecl) (*types.Exposure, []syntax.Annotation) {
	if fd == nil || fd.Sym == nil {
		return nil, nil
	}
	e := fd.Sym.Exposed
	as := fd.Annotations
	if p := fd.AccessorOf; p != nil {
		e = p.ExposedSetter
		if fd == accessorDecl(p, true) {
			e = p.ExposedGetter
		}
		if pd, ok := p.Decl.(*syntax.PropDecl); ok {
			as = append(withoutJvmName(pd.Annotations, ""), fd.Annotations...)
		}
	}
	return e, as
}

// exposedValueMethod generates the boxed form e of value class member
// fd: an instance method of the box that calls fd's static method with
// the box's value.
func (g *gen) exposedValueMethod(fd *syntax.FunDecl, e *types.Exposure, as []syntax.Annotation) {
	f := fd.Sym
	cls := g.owner
	ud := desc(cls.Underlying.Type)
	g.exposedMethod(f, fd, e, cf.AccPublic, func(add adder) {
		writeAnnotations(add, withoutJvmName(as, ""), all)
	}, func() {
		g.code.FieldInsn(cf.GETFIELD, cls.Name, cls.Underlying.Name, ud)
	}, func() {
		g.code.Invoke(cf.INVOKESTATIC, cls.Name, f.JVM(), "("+ud+funDesc(f)[1:])
	})
}

// accessorDecl returns the declaration of property p's custom getter or
// setter, or nil.
func accessorDecl(p *types.VarSym, getter bool) *syntax.FunDecl {
	f := p.Setter
	if getter {
		f = p.Getter
	}
	if f == nil {
		return nil
	}
	fd, _ := f.Decl.(*syntax.FunDecl)
	return fd
}

// exposedValueCtors generates the boxed forms of the constructors of
// value class cd that @JvmExposeBoxed exposes, which Java calls to make a
// box: they compute the value with constructor-impl, which runs the init
// blocks, and call the box constructor with it. As kotlinc's, the
// primary constructor's calls the box constructor first, and also has a
// form without parameters if the value has a default.
func (g *gen) exposedValueCtors(cd *syntax.ClassDecl) {
	cls := cd.Sym
	u := cls.Underlying.Type
	ud := desc(u)
	self := "L" + cls.Name + ";"
	ctor := func(f *types.FunSym, params []*syntax.Param, ctorParams []*syntax.CtorParam, mods *syntax.Modifiers, body func(b *types.FunSym)) {
		b := boxedSym(f, "<init>")
		d := methodDesc(b.Params, types.UnitType)
		access := uint16(cf.AccPublic)
		if hasVararg(f.Params) {
			access |= cf.AccVarargs
		}
		g.code = g.cls.NewMethod(access, "<init>", d)
		m := g.cls.LastMethod()
		ps := params
		if ctorParams != nil {
			ps = make([]*syntax.Param, len(ctorParams))
			for i, cp := range ctorParams {
				ps[i] = &cp.Param
			}
		}
		g.signCtor(m, cls, f, ps, d, mods.Annotations)
		g.annotateCtor(m, mods, b.Params, params, ctorParams, 0, false)
		methodAdder(m)(exposedAnnotation(f.Exposed), false)
		g.code.Line(declPos(cls.Decl).Line)
		g.code.AllocLocal(self)
		body(b)
		g.code.Op(cf.RETURN)
		g.check()
	}
	args := func(f, b *types.FunSym) {
		for i, p := range b.Params {
			slot := g.code.AllocLocal(desc(p.Type))
			g.code.NameLocal(slot, p.Name)
			g.checkParam(slot, p.Type, p.Name)
			g.code.Local(loadOp(p.Type), slot)
			g.coerce(p.Type, f.Params[i].Type)
		}
	}
	if f := cls.Ctor; f.Exposed != nil {
		ctor(f, nil, cd.CtorParams, &cd.CtorMods, func(b *types.FunSym) {
			g.code.Local(cf.ALOAD, 0)
			args(f, b)
			value := g.code.AllocLocal(ud)
			g.code.Local(storeOp(u), value)
			g.code.Local(loadOp(u), value)
			g.callBoxCtor(cls, ud)
			g.code.Local(loadOp(u), value)
			g.code.Invoke(cf.INVOKESTATIC, cls.Name, "constructor-impl", "("+ud+")"+ud)
			g.pop(u)
		})
		if cd.CtorParams[0].Default != nil {
			ctor(&types.FunSym{Owner: cls, Exposed: f.Exposed}, nil, nil, &cd.CtorMods, func(*types.FunSym) {
				g.code.Local(cf.ALOAD, 0)
				g.zero(ud)
				g.code.Iconst(1)
				g.code.Op(cf.ACONST_NULL)
				g.code.Invoke(cf.INVOKESTATIC, cls.Name, "constructor-impl$default", defaultsDesc("("+ud+")"+ud, cls.Ctor.Params, 1, ctorMarker))
				g.callBoxCtor(cls, ud)
			})
		}
	}
	for _, sc := range cd.Secondaries() {
		f := sc.Sym
		if f == nil || f.Exposed == nil {
			continue
		}
		ctor(f, sc.Params, nil, &sc.Modifiers, func(b *types.FunSym) {
			g.code.Local(cf.ALOAD, 0)
			args(f, b)
			g.code.Invoke(cf.INVOKESTATIC, cls.Name, "constructor-impl", methodDesc(f.Params, cls.This()))
			g.callBoxCtor(cls, ud)
		})
	}
}
