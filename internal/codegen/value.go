package codegen

import (
	"path/filepath"
	"slices"
	"strings"

	cf "github.com/barteo/kotlin-compiler-go/internal/classfile"
	"github.com/barteo/kotlin-compiler-go/internal/syntax"
	"github.com/barteo/kotlin-compiler-go/internal/types"
)

// Values of value classes are their underlying values where their type is
// known (see types.Unboxed), and instances of the class, boxes, where it
// isn't: as an Any, an interface or a type argument. These convert
// between the two, as kotlinc does, with the class's box-impl and
// unbox-impl methods.

// boxValue boxes the unboxed value of value class type t on the stack. A
// nullable value that is null stays null.
func (g *gen) boxValue(t types.Type) {
	t = types.HeldAs(t)
	cls := t.C.Name
	box := func() {
		g.code.Invoke(cf.INVOKESTATIC, cls, "box-impl", "("+desc(types.Repr(t.NonNull()))+")L"+cls+";")
	}
	if !t.N {
		box()
		return
	}
	nonNull, end := cf.NewLabel(), cf.NewJoin("L"+cls+";")
	g.code.Op(cf.DUP)
	g.code.Jump(cf.IFNONNULL, nonNull)
	g.code.Op(cf.POP)
	g.code.Op(cf.ACONST_NULL)
	g.code.Jump(cf.GOTO, end)
	g.code.Place(nonNull)
	box()
	g.code.Place(end)
}

// unboxValue unboxes the instance of the value class of type t on the
// stack, already cast to the class, to its underlying value. A nullable
// one that is null stays null.
func (g *gen) unboxValue(t types.Type) {
	t = types.HeldAs(t)
	cls := t.C.Name
	r := types.Repr(t.NonNull())
	unbox := func() {
		g.code.Invoke(cf.INVOKEVIRTUAL, cls, "unbox-impl", "()"+desc(r))
	}
	if !t.N {
		unbox()
		return
	}
	nonNull, end := cf.NewLabel(), join(t)
	g.code.Op(cf.DUP)
	g.code.Jump(cf.IFNONNULL, nonNull)
	g.code.Op(cf.POP)
	g.code.Op(cf.ACONST_NULL)
	g.code.Jump(cf.GOTO, end)
	g.code.Place(nonNull)
	unbox()
	g.code.Place(end)
}

// coerceValue converts the value on the stack from type from to type to
// when either is an unboxed value class type: it boxes, or casts the box
// and unboxes.
func (g *gen) coerceValue(from, to types.Type) {
	switch fu, tu := types.Unboxed(from), types.Unboxed(to); {
	case fu && tu:
		// The same class: its underlying values.
	case fu:
		g.boxValue(from)
	default:
		g.castBox(from, to)
		g.unboxValue(to)
	}
}

// castBox casts the value on the stack, of type from, to the class of
// value class type to, unless from is already that class.
func (g *gen) castBox(from, to types.Type) {
	to = types.HeldAs(to)
	if from.IsParam() {
		from = types.Erase(from)
	}
	if d := types.BoxedDesc(to); desc(from) != d || types.Unboxed(from) {
		g.code.Checkcast(to.C.Name)
	}
}

// valueClass generates a value class as kotlinc does. Its instances, the
// boxes, have the underlying value in a field. Its members are static
// methods that take the underlying value first, as this; those that
// override an interface's or Any's member also have an instance method
// that calls them on the box's value. The constructor is the static
// constructor-impl, which runs the init blocks and returns the value.
func (g *gen) valueClass(cd *syntax.ClassDecl) *cf.Class {
	cls := cd.Sym
	u := cls.Underlying
	ud := desc(u.Type)
	self := "L" + cls.Name + ";"
	c := g.newClass(valueAccess, cls.Name, "java/lang/Object")
	// As for other classes, the Java interfaces of Kotlin's collection
	// types come first, then their marker, then the other interfaces.
	for _, i := range cls.Interfaces {
		if i.Java != nil {
			c.Interfaces = append(c.Interfaces, i.Name)
		}
	}
	c.Interfaces = append(c.Interfaces, collectionMarkers(cls)...)
	for _, i := range cls.Interfaces {
		if i.Java == nil {
			c.Interfaces = append(c.Interfaces, i.Name)
		}
	}
	c.Signature = classSignature(cls, c.Super, c.Interfaces)
	c.SourceFile = filepath.Base(g.file.Path)
	g.cls, g.owner = c, cls
	c.AddField(cf.AccPrivate|cf.AccFinal, u.Name, ud)
	nullability(c.LastField().Annotate, u.Type)
	g.signField(c.LastField(), u.Type, propRef(u), ud, false, nil, cls)

	// The box's value: the underlying property's getter, and unbox-impl.
	acc := uint16(cf.AccPublic)
	if u.Final {
		acc |= cf.AccFinal
	}
	getField := func() {
		g.code.Local(cf.ALOAD, 0)
		g.code.FieldInsn(cf.GETFIELD, cls.Name, u.Name, ud)
	}
	// As with kotlinc, the methods that box and unbox are synthetic, and a
	// non-public underlying property has no getter.
	names := []string{types.GetterJVM(u), "unbox-impl"}
	if !underlyingGetter(cls) {
		names, acc = names[1:], cf.AccPublic|cf.AccFinal|cf.AccSynthetic
	}
	for _, name := range names {
		g.code = c.NewMethod(acc, name, "()"+ud)
		if acc&cf.AccSynthetic == 0 {
			nullability(methodAdder(c.LastMethod()), u.Type)
			g.signAccessor(c.LastMethod(), u.Type, propRef(u), "()"+ud, nil, cls)
		}
		g.code.AllocLocal(self)
		getField()
		g.code.Op(returnOp(u.Type))
		g.check()
		acc = cf.AccPublic | cf.AccFinal | cf.AccSynthetic
	}
	g.underlyingAnnotations(c, u)
	for _, b := range u.Bridges {
		g.bridge(b, types.GetterJVM(u), nil, u.Type, false, nil, nil)
	}
	if underlyingGetter(cls) {
		g.exposedAccessor(u, true, cf.AccPublic)
	}

	// Members, as static methods, and the instance methods of overrides.
	declared := map[string]bool{}
	var fds []*syntax.FunDecl
	for _, m := range cd.Members {
		switch m := m.(type) {
		case *syntax.FunDecl:
			fds = append(fds, m)
		case *syntax.PropDecl:
			if m.Getter == nil {
				continue
			}
			m.Getter.Override = m.Getter.Override || m.Override
			fds = append(fds, m.Getter)
			if st := m.Setter; st != nil && st.Sym != nil {
				st.Override = st.Override || m.Override
				fds = append(fds, st)
			}
		}
	}
	for _, fd := range fds {
		f := fd.Sym
		g.valueMember(fd)
		if hasDefaults(fd.Params) && !f.Composable { // a composable's default values are its own
			g.defaults(fd, cls)
		}
		g.composeCompat(fd, cf.AccPublic|cf.AccStatic|cf.AccFinal)
		if fd.Override {
			declared[types.InstanceJVM(f)+funDesc(f)] = true
			g.valueOverride(f, fd.Plugin, fd)
		}
	}
	// The bridges of the properties' getters to the overridden getters
	// of other names: CharSequence's length() to getLength().
	for _, m := range cd.Members {
		if pd, ok := m.(*syntax.PropDecl); ok && pd.Sym != nil && pd.Getter != nil && pd.Getter.Sym != nil && pd.Getter.Override {
			f := pd.Getter.Sym
			for _, b := range pd.Sym.Bridges {
				if !declared[b] && !g.cache().collectionBridge(cls, b) {
					declared[b] = true
					g.bridge(b, types.InstanceJVM(f), nil, types.JVMRet(f), false, nil, f)
				}
			}
		}
	}

	// The members with bodies of the interfaces it implements that it
	// doesn't override: an instance method that calls the interface's,
	// and a static one, for callers with the value, that calls it on the
	// box. Those of the program's interfaces are default methods, those of
	// Kotlin interfaces on the class path in DefaultImpls. The members of
	// an interface it implements by delegation to its value are, as
	// kotlinc does, static methods that call them on the value, and the
	// instance methods that call those.
	for _, dl := range cd.Delegated {
		if dl.Fun != nil {
			// A composable, a member of the class (see delegated).
			g.valueMember(dl.Fun)
			g.valueOverride(dl.Sym, false, dl.Fun)
		} else {
			g.delegated(dl)
		}
		declared[types.InstanceJVM(dl.Sym)+funDesc(dl.Sym)] = true
		if dl.Super == nil {
			g.valueInherited(dl.Sym)
		}
	}
	// The bodies of JVM default methods, of the program's interfaces and
	// the class path's Kotlin ones, as kotlinc writes them: an instance
	// method that calls the default method, and the static one.
	for _, i := range cls.Interfaces {
		if !g.forwardsDefaults(i) {
			continue
		}
		for _, m := range allBodies(i) {
			if declared[m.name+m.desc] || m.fun == nil || inheritedElsewhere(cls, i, m) {
				continue
			}
			declared[m.name+m.desc] = true
			g.code = c.NewMethod(cf.AccPublic|cf.AccBridge|m.synthetic(), m.name, m.desc)
			if !m.hidden {
				fd, _ := m.fun.Decl.(*syntax.FunDecl)
				g.nameFun(c.LastMethod(), m.fun, fd, m.fun.Params, nil)
			}
			g.code.AllocLocal(self)
			g.code.Local(cf.ALOAD, 0)
			for _, pd := range cf.DescParams(m.desc) {
				g.code.Local(loadOpOf(pd), g.code.AllocLocal(pd))
			}
			g.code.InvokeSpecialInterface(i.Name, m.name, m.desc)
			g.code.Op(returnOpOf(cf.RetDesc(m.desc)))
			g.check()
			g.valueInherited(m.fun)
		}
	}

	g.collectionMembers(cls)

	// The boxed forms of @JvmExposeBoxed members, last: an override's
	// instance method or a collection's bridge already is one.
	for _, fd := range fds {
		g.exposedValueMember(fd)
	}
	// The static methods of its companion's @JvmStatic members, as any
	// class's.
	g.staticStubs(cd)

	// toString, hashCode and equals, unless declared, as their -impl
	// methods and the instance methods that call them.
	if !declared["toString()Ljava/lang/String;"] {
		g.valueMethod(cf.AccPublic|cf.AccStatic, "toString-impl", "("+ud+")Ljava/lang/String;", func() {
			g.signImpl(cls, "("+ud+")Ljava/lang/String;", nil, types.StringType, false, false)
			g.concat([]concatItem{
				constItem(cd.Name + "(" + u.Name + "="), // without its outer classes' names
				valueItem(u.Type, func() { g.code.Local(loadOp(u.Type), 0) }),
				constItem(")"),
			}, false)
			g.code.Op(cf.ARETURN)
		})
		g.valueBridge("toString", "()Ljava/lang/String;", &types.FunSym{JVMName: "toString-impl", Ret: types.StringType})
	}
	if !declared["hashCode()I"] {
		g.valueMethod(cf.AccPublic|cf.AccStatic, "hashCode-impl", "("+ud+")I", func() {
			g.signImpl(cls, "("+ud+")I", nil, types.IntType, false, false)
			if v := types.HeldAs(u.Type); types.Unboxed(v) {
				// A value class's, its hashCode.
				g.code.Local(loadOp(u.Type), 0)
				g.code.Invoke(cf.INVOKESTATIC, v.C.Name, "hashCode-impl", "("+ud+")I")
			} else {
				g.hashOf(func() { g.code.Local(loadOp(u.Type), 0) }, u.Type)
			}
			g.code.Op(cf.IRETURN)
		})
		g.valueBridge("hashCode", "()I", &types.FunSym{JVMName: "hashCode-impl", Ret: types.IntType})
	}
	if !declared["equals(Ljava/lang/Object;)Z"] {
		g.valueMethod(cf.AccPublic|cf.AccStatic, "equals-impl", "("+ud+"Ljava/lang/Object;)Z", func() {
			g.signImpl(cls, "("+ud+"Ljava/lang/Object;)Z", []types.Type{types.AnyType.Nullable()}, types.BoolType, false, false)
			other := 1
			if size(u.Type) == 2 {
				other = 2
			}
			no, yes := cf.NewLabel(), cf.NewLabel()
			g.code.Local(cf.ALOAD, other)
			g.code.InstanceOf(cls.Name)
			g.code.Jump(cf.IFEQ, no)
			g.code.Local(loadOp(u.Type), 0)
			g.code.Local(cf.ALOAD, other)
			g.code.Checkcast(cls.Name)
			g.code.Invoke(cf.INVOKEVIRTUAL, cls.Name, "unbox-impl", "()"+ud)
			g.jumpIfEqual(u.Type, yes)
			g.code.Place(no)
			g.code.Iconst(0)
			g.code.Op(cf.IRETURN)
			g.code.Place(yes)
			g.code.Iconst(1)
			g.code.Op(cf.IRETURN)
		}, "Ljava/lang/Object;")
		eq := &types.FunSym{JVMName: "equals-impl", Ret: types.BoolType,
			Params: []*types.VarSym{{Name: "other", Type: types.AnyType.Nullable(), Kind: types.Param}}}
		g.valueBridge("equals", "(Ljava/lang/Object;)Z", eq)
	}

	// The box's constructor, box-impl and equals-impl0.
	g.code = c.NewMethod(cf.AccPrivate|cf.AccSynthetic, "<init>", boxCtorDesc(cls, ud))
	g.code.AllocLocal(self)
	g.code.AllocLocal(ud)
	if cls.Ctor.Exposed != nil {
		g.code.AllocLocal(boxingMarker)
	}
	g.code.Local(cf.ALOAD, 0)
	g.code.Invoke(cf.INVOKESPECIAL, "java/lang/Object", "<init>", "()V")
	g.code.Local(cf.ALOAD, 0)
	g.code.Local(loadOp(u.Type), 1)
	g.code.FieldInsn(cf.PUTFIELD, cls.Name, u.Name, ud)
	g.code.Op(cf.RETURN)
	g.check()
	g.valueMethod(cf.AccPublic|cf.AccStatic|cf.AccFinal|cf.AccSynthetic, "box-impl", "("+ud+")"+self, func() {
		g.code.New(cls.Name)
		g.code.Op(cf.DUP)
		g.code.Local(loadOp(u.Type), 0)
		g.callBoxCtor(cls, ud)
		g.code.Op(cf.ARETURN)
	})
	g.valueMethod(cf.AccPublic|cf.AccStatic|cf.AccFinal, "equals-impl0", "("+ud+ud+")Z", func() {
		g.signImpl(cls, "("+ud+ud+")Z", nil, types.BoolType, false, true)
		g.code.Local(loadOp(u.Type), 0)
		g.code.Local(loadOp(u.Type), size(u.Type))
		if declared["equals(Ljava/lang/Object;)Z"] {
			// The class's own equals, as kotlinc's: on the other boxed.
			g.code.Invoke(cf.INVOKESTATIC, cls.Name, "box-impl", "("+ud+")"+self)
			g.code.Invoke(cf.INVOKESTATIC, cls.Name, "equals-impl", "("+ud+"Ljava/lang/Object;)Z")
			g.code.Op(cf.IRETURN)
			return
		}
		if v := types.HeldAs(u.Type); types.Unboxed(v) && !v.N {
			// Values of a value class, which may have its own equals.
			uud := desc(v.C.Underlying.Type)
			g.code.Invoke(cf.INVOKESTATIC, v.C.Name, "equals-impl0", "("+uud+uud+")Z")
			g.code.Op(cf.IRETURN)
			return
		}
		yes := cf.NewLabel()
		g.jumpIfEqual(u.Type, yes)
		g.code.Iconst(0)
		g.code.Op(cf.IRETURN)
		g.code.Place(yes)
		g.code.Iconst(1)
		g.code.Op(cf.IRETURN)
	}, ud)

	// constructor-impl runs the init blocks on the value, its parameter.
	// It is private if the constructor is: other classes call it through
	// access$constructor-impl.
	cp := cd.CtorParams[0]
	acc = cf.AccPublic
	if cls.Ctor.Private {
		acc = cf.AccPrivate
	}
	g.code = c.NewMethod(acc|cf.AccStatic, "constructor-impl", "("+ud+")"+ud)
	if !cls.Ctor.Private {
		nullability(methodAdder(c.LastMethod()), u.Type)
		nullability(paramAdder(c.LastMethod(), 0), u.Type)
	}
	g.signImpl(cls, "("+ud+")"+ud, nil, u.Type, true, false)
	g.prefix = "_init_$lambda"
	g.retType = types.UnitType
	g.loops, g.tries = nil, nil
	g.setSlot(cp.Sym, g.code.AllocLocal(ud))
	g.named(cp.Sym)
	if !cd.Sym.Ctor.Private {
		g.checkParam(g.slot(cp.Sym), u.Type, cp.Name)
	}
	g.valueThis = true
	for _, m := range cd.Members {
		if ib, ok := m.(*syntax.InitBlock); ok {
			g.block(ib.Body, types.UnitType, false)
		}
	}
	g.valueThis = false
	g.code.Local(loadOp(u.Type), 0)
	g.code.Op(returnOp(u.Type))
	g.check()
	if cp.Default != nil {
		// constructor-impl$default, for a call that omits the value,
		// computes its default value.
		g.code = c.NewMethod(cf.AccPublic|cf.AccStatic|cf.AccSynthetic, "constructor-impl$default", defaultsDesc("("+ud+")"+ud, cls.Ctor.Params, 1, ctorMarker))
		g.prefix = "constructor_impl$default$lambda"
		g.fillDefaults([]*syntax.Param{&cp.Param}, cls.Ctor.Params)
		g.code.Local(loadOp(u.Type), g.slot(cls.Ctor.Params[0]))
		g.code.Invoke(cf.INVOKESTATIC, cls.Name, "constructor-impl", "("+ud+")"+ud)
		g.code.Op(returnOp(u.Type))
		g.check()
	}
	for _, sc := range cd.Secondaries() {
		g.valueSecondary(cd, sc)
	}
	g.exposedValueCtors(cd)
	for _, p := range companionFields(cd) {
		g.propField(c, p, false)
	}
	g.constFields(c, cd)
	g.blockMembers(cd, c)
	g.staticInit(cd)
	return c
}

// valueCtorCall calls a value class's constructor, which returns the
// value: its static constructor-impl, or constructor-impl$default if
// arguments are omitted. A private secondary constructor is called
// through its accessor from other classes.
func (g *gen) valueCtorCall(x *syntax.Call) {
	f := x.Sym
	mask := g.callArgs(x, f)
	u := desc(x.Ctor.Underlying.Type)
	d := "(" + u + ")" + u
	switch {
	case x.Ctor.External && strings.HasSuffix(f.Desc, ")"+u):
		d = f.Desc // a library's other constructor: UByteArray(size)
	case !x.Ctor.External && f != x.Ctor.Ctor:
		d = methodDesc(f.Params, x.Ctor.This()) // a secondary constructor
	}
	if mask.any() {
		// Arguments omitted: their default values.
		g.pushMask(mask, len(f.Params))
		g.code.Invoke(cf.INVOKESTATIC, x.Ctor.Name, "constructor-impl$default", defaultsDesc(d, f.Params, len(f.Params), ctorMarker))
		return
	}
	g.callStatic(f, x.Ctor.Name, "constructor-impl", d)
}

// valueSecondary generates a secondary constructor of a value class, as
// kotlinc does: a static constructor-impl that takes its parameters,
// calls the constructor it delegates to for the value, runs its body with
// the value as this, and returns the value.
func (g *gen) valueSecondary(cd *syntax.ClassDecl, sc *syntax.SecondaryCtor) {
	cls := cd.Sym
	f := sc.Sym
	u := cls.Underlying.Type
	d := methodDesc(f.Params, cls.This())
	access := uint16(cf.AccPublic | cf.AccStatic)
	if f.Private {
		access = cf.AccPrivate | cf.AccStatic
	}
	if hasVararg(f.Params) {
		access |= cf.AccVarargs
	}
	g.code = g.cls.NewMethod(access, "constructor-impl", d)
	m := g.cls.LastMethod()
	writeAnnotations(methodAdder(m), sc.Annotations, all)
	if !f.Private {
		nullability(methodAdder(m), u)
	}
	for i, p := range f.Params {
		writeAnnotations(paramAdder(m, i), sc.Params[i].Annotations, all)
		if !f.Private {
			nullability(paramAdder(m, i), p.Type)
		}
	}
	g.prefix = "_init_$lambda"
	g.retType = types.UnitType
	g.loops, g.tries = nil, nil
	for _, p := range f.Params {
		g.setSlot(p, g.code.AllocLocal(paramDesc(p.Type)))
		g.named(p)
	}
	g.line(sc.P)
	if !f.Private {
		g.checkParams(nil, nil, f.Params)
	}
	g.valueCtorCall(sc.Delegation)
	self := g.code.AllocLocal(desc(u))
	g.code.Local(storeOp(u), self)
	if sc.Body != nil {
		g.valueThis, g.valueSelf, g.valueCtor = true, self, true
		g.block(sc.Body, types.UnitType, false)
		g.valueThis, g.valueSelf, g.valueCtor = false, 0, false
	}
	if g.code.Reachable() {
		if sc.Body != nil {
			g.line(sc.Body.End)
		}
		g.code.Local(loadOp(u), self)
		g.code.Op(returnOp(u))
	}
	g.check()
	if hasDefaults(sc.Params) {
		// constructor-impl$default computes the omitted arguments.
		access := uint16(cf.AccPublic | cf.AccStatic | cf.AccSynthetic)
		if f.Private {
			access &^= cf.AccPublic
		}
		g.code = g.cls.NewMethod(access, "constructor-impl$default", defaultsDesc(d, f.Params, len(f.Params), ctorMarker))
		g.prefix = "constructor_impl$default$lambda"
		g.fillDefaults(sc.Params, f.Params)
		for _, p := range f.Params {
			g.code.Local(loadOp(p.Type), g.slot(p))
		}
		g.code.Invoke(cf.INVOKESTATIC, cls.Name, "constructor-impl", d)
		g.code.Op(returnOp(u))
		g.check()
	}
}

// valueMethod generates a static method of a value class whose code body
// generates, with the underlying value in local 0 and the locals of more
// parameters.
func (g *gen) valueMethod(access uint16, name, d string, body func(), more ...string) {
	g.code = g.cls.NewMethod(access, name, d)
	switch name {
	case "equals-impl":
		g.cls.LastMethod().NameParams(valueParam, cf.ParamName{Name: "other"})
	case "equals-impl0":
		g.cls.LastMethod().NameParams(paramNamed("p1", "p2")...)
	default:
		g.cls.LastMethod().NameParams(valueParam)
	}
	g.code.AllocLocal(desc(g.owner.Underlying.Type))
	for _, l := range more {
		g.code.AllocLocal(l)
	}
	body()
	g.check()
}

// valueInherited generates the static method of a value class for a
// member f that it inherits: it calls f on the box.
func (g *gen) valueInherited(f *types.FunSym) {
	cls := g.owner
	ud := desc(cls.Underlying.Type)
	fd := funDesc(f)
	g.code = g.cls.NewMethod(cf.AccPublic|cf.AccStatic, inheritedImplName(f), "("+ud+fd[1:])
	g.nameFun(g.cls.LastMethod(), f, nil, f.Params, nil, valueParam)
	g.code.AllocLocal(ud)
	g.code.Local(loadOp(cls.Underlying.Type), 0)
	g.boxValue(cls.This())
	// The parameters, an extension receiver among them, by the
	// descriptor.
	for _, pd := range cf.DescParams(fd) {
		g.code.Local(loadOpOf(pd), g.code.AllocLocal(pd))
	}
	g.code.Invoke(cf.INVOKEVIRTUAL, cls.Name, types.InstanceJVM(f), fd)
	g.code.Op(returnOpOf(cf.RetDesc(fd)))
	g.check()
}

// inheritedImplName returns the name of the static method of a value
// class for member f that it inherits: its JVM name with -impl, unless
// mangled.
func inheritedImplName(f *types.FunSym) string {
	name := f.JVM()
	if !strings.Contains(name, "-") {
		name += "-impl"
	}
	return name
}

// forwardsDefaults reports whether a value class has methods that call
// the JVM default methods it inherits from Kotlin interface i, and static
// ones for callers with the value, as kotlinc writes them unless in
// -jvm-default=no-compatibility, where the class only inherits them.
func (g *gen) forwardsDefaults(i *types.ClassSym) bool {
	return i.JVMDefault && i.Java == nil && (g.shared.opts.JVMDefaultCompat || g.shared.opts.NoJVMDefault)
}

// inheritedElsewhere reports whether value class cls inherits body m of
// its interface i from another of its interfaces, one that overrides it.
func inheritedElsewhere(cls, i *types.ClassSym, m defaultBody) bool {
	for _, j := range cls.Interfaces {
		if j == i || !j.JVMDefault || j.Java != nil || !j.IsSubclassOf(m.owner) || j == m.owner {
			continue
		}
		for _, o := range allBodies(j) {
			if o.name == m.name && o.desc == m.desc && o.owner != m.owner && o.owner.IsSubclassOf(m.owner) {
				return true
			}
		}
	}
	return false
}

// inheritedImpl reports whether a call of member f on a value of program
// value class cls, unboxed, calls a static method of cls, as kotlinc's
// does: Any's toString and hashCode, and the members with bodies of
// Kotlin interfaces that cls inherits, for which it has static methods
// (see valueClass). It returns the method's name and descriptor.
func (g *gen) inheritedImpl(cls *types.ClassSym, f *types.FunSym) (name, d string, ok bool) {
	if cls == nil || !cls.Value || cls.External || cls.Underlying == nil || f == nil || f.Owner == nil || f.Owner == cls ||
		f.Abstract || f.Inline != nil || f.Suspend || f.Static || len(f.Contexts) > 0 {
		return "", "", false
	}
	ud := desc(cls.Underlying.Type)
	if f.Owner.Name == "java/lang/Object" || f.Owner.KotlinName == "kotlin/Any" {
		switch {
		case f.Name == "toString" && len(f.Params) == 0:
			return "toString-impl", "(" + ud + ")Ljava/lang/String;", true
		case f.Name == "hashCode" && len(f.Params) == 0:
			return "hashCode-impl", "(" + ud + ")I", true
		}
		return "", "", false
	}
	o := f.Owner
	if !o.Interface || o.Java != nil || o.Annotation || o.External && o.KotlinName == "" || !cls.IsSubclassOf(o) {
		return "", "", false
	}
	if o.JVMDefault && !g.forwardsDefaults(o) {
		return "", "", false // the class inherits the default method
	}
	return inheritedImplName(f), "(" + ud + funDesc(f)[1:], true
}

// valueMember generates a member function of a value class, or a
// property's getter: a static method that takes the underlying value as
// this, first.
func (g *gen) valueMember(fd *syntax.FunDecl) {
	f := fd.Sym
	access := uint16(cf.AccPublic | cf.AccStatic)
	if !fd.Override || fd.Plugin { // a plugin's members are final, as kotlinc's
		access |= cf.AccFinal
	}
	if varargs(f) {
		access |= cf.AccVarargs
	}
	ud := desc(g.owner.Underlying.Type)
	d := "(" + ud + funDesc(f)[1:]
	g.code = g.cls.NewMethod(access, f.JVM(), d)
	m := g.cls.LastMethod()
	g.nameFun(m, f, fd, f.Params, nil, valueParam)
	g.code.AllocLocal(ud)
	if f.Suspend {
		g.code.NameLocal(0, "arg0") // as kotlinc names it
		// The continuation calls it with the value it saved.
		owner, name := g.cls.Name, f.JVM()
		g.resume = &resumeCall{call: func(g *gen) { g.code.Invoke(cf.INVOKESTATIC, owner, name, d) }}
	}
	g.valueThis = true
	defer func() { g.valueThis = false }()
	g.functionBody(fd)
	add := methodAdder(m)
	if !writeAnnotations(add, fd.Annotations, all) || !composableAnnotated(fd.Annotations) {
		composableMark(m, f) // a getter's, as kotlinc's
	}
	nullability(add, f.Ret)
	for i, p := range f.Params {
		if i < len(fd.Params) {
			writeAnnotations(paramAdder(m, i+1), fd.Params[i].Annotations, all)
		}
		nullability(paramAdder(m, i+1), p.Type)
	}
}

// valueOverride generates the instance method of member f of a value
// class that overrides an interface's, which its callers call, and its
// bridges: they call f's static method on the box's value. The instance
// method is final if final is set.
//
// If @JvmExposeBoxed exposes f, declared by fd, the instance method is
// its boxed form, as kotlinc writes it.
func (g *gen) valueOverride(f *types.FunSym, final bool, fd *syntax.FunDecl) {
	name, target := types.InstanceJVM(f), f
	if e, as := valueExposure(fd); e != nil {
		target = boxedSym(f, e.Name)
		name = e.Name
		g.exposedValueMethod(fd, e, as)
		if !final {
			g.cls.LastMethod().RemoveAccess(cf.AccFinal)
		}
	} else {
		g.valueBridge(name, funDesc(f), f)
		if final {
			g.cls.LastMethod().AddAccess(cf.AccFinal)
		}
		composableMark(g.cls.LastMethod(), f) // as kotlinc's
	}
	params := bridgeParams(target)
	for _, b := range f.Bridges {
		if i := strings.IndexByte(b, '('); i >= 0 && b[:i] == name && b[i:] == funDesc(target) {
			continue // the boxed form is the bridge
		}
		if !g.cache().collectionBridge(g.owner, b) { // a collection's own bridge, as remove(int)
			g.bridge(b, name, params, types.JVMRet(target), slices.Contains(f.BoxingBridges, b), f.BridgeOf[b], f)
		}
	}
}

// valueBridge generates an instance method of a value class, named name
// with descriptor d, that calls the static method of f on the box's
// value.
func (g *gen) valueBridge(name, d string, f *types.FunSym) {
	cls := g.owner
	u := cls.Underlying
	ud := desc(u.Type)
	g.code = g.cls.NewMethod(cf.AccPublic, name, d)
	g.nameFun(g.cls.LastMethod(), f, nil, f.Params, nil)
	g.code.AllocLocal("L" + cls.Name + ";")
	fd := funDesc(f)
	from, to := cf.DescParams(d), cf.DescParams(fd)
	slots := make([]int, len(from))
	for i, pd := range from {
		slots[i] = g.code.AllocLocal(pd)
	}
	if len(f.Params) == len(from) {
		// It checks its parameters, as kotlinc's does, before f does.
		for i, p := range f.Params {
			g.checkParam(slots[i], p.Type, p.Name)
		}
	}
	g.code.Local(cf.ALOAD, 0)
	g.code.FieldInsn(cf.GETFIELD, cls.Name, u.Name, ud)
	for i, pd := range from {
		g.code.Local(loadOpOf(pd), slots[i])
		g.convertDesc(pd, to[i])
	}
	g.code.Invoke(cf.INVOKESTATIC, cls.Name, f.JVM(), "("+ud+fd[1:])
	ret := cf.RetDesc(d)
	g.convertDesc(cf.RetDesc(fd), ret)
	g.code.Op(returnOpOf(ret))
	g.check()
}

// underlyingGetter reports whether the box of value class cls of the
// program has a getter of its underlying property: as with kotlinc, if
// the property is public.
func underlyingGetter(cls *types.ClassSym) bool {
	cp, ok := cls.Underlying.Decl.(*syntax.CtorParam)
	return !ok || cp.Visibility == syntax.Public
}

// valueGet reads property p of a value class from the unboxed value on
// the stack: the value itself for the underlying property, or the static
// method of the property's getter.
func (g *gen) valueGet(p *types.VarSym) {
	cls := p.Owner
	if p == cls.Underlying {
		return
	}
	g.composeGetterRead(p)
	g.code.Invoke(cf.INVOKESTATIC, cls.Name, types.GetterJVM(p), composeGetterDesc(p, "("+desc(cls.Underlying.Type)+")"+desc(p.Type)))
}

// boxReceiver boxes the receiver on the stack, of type rt, if it is an
// unboxed value class value whose member being called is inherited: a
// method of Any or of an interface, called on the box; or a primitive,
// whose Any members are called on its box. A Unit receiver, which has no
// value, is the kotlin.Unit object.
func (g *gen) boxReceiver(rt types.Type) {
	rt = types.HeldAs(rt)
	switch {
	case types.Unboxed(rt):
		g.boxValue(rt)
	case rt.IsPrimitive():
		g.box(rt) // Any's members of a number: 1.equals(x)
	case rt.K == types.Unit:
		g.unitValue()
	}
}

// directInterface returns the interface of cls's own supertypes that is
// or extends interface s: invokespecial may only name a direct
// superinterface, which finds the default method s declares, as kotlinc's
// IFoo.f() for an f of IBase, interface IFoo : IBase.
func directInterface(cls, s *types.ClassSym) *types.ClassSym {
	for _, i := range cls.Interfaces {
		if i == s {
			return i
		}
	}
	for _, i := range cls.Interfaces {
		if i.IsSubclassOf(s) {
			return i
		}
	}
	return s
}

// signImpl gives the static method of value class cls that g generates,
// of descriptor d, which takes the underlying value then the values of
// types more and returns ret, its generic signature, as kotlinc's: it
// uses the class's type parameters, which only constructor-impl declares
// (tps). equals-impl0's (erased) takes two values of the class with its
// type parameters' bounds.
func (g *gen) signImpl(cls *types.ClassSym, d string, more []types.Type, ret types.Type, tps, erased bool) {
	if len(cls.TypeParams) == 0 {
		return
	}
	u := cls.Underlying
	bounds := types.Subst{} // the class's type parameters' first bounds
	for _, p := range cls.TypeParams {
		b := types.AnyType.Nullable()
		if len(p.Bounds) > 0 {
			b = p.Bounds[0]
		}
		bounds[p] = types.Arg{T: b}
	}
	ps := []sigPart{typedPart(u.Type, propRef(u))}
	r := typedPart(ret, nil)
	if u.Type.K == types.TypeParam { // erased but in constructor-impl's parameter
		e := typedPart(bounds.Apply(u.Type), nil)
		if !tps {
			ps[0] = e
		}
		if ret.K == types.TypeParam {
			r = e
		}
	}
	if erased {
		t := bounds.Apply(u.Type)
		ps = []sigPart{typedPart(t, nil), typedPart(t, nil)}
	}
	for _, t := range more {
		ps = append(ps, typedPart(t, nil))
	}
	var declared []*types.TypeParamSym
	if tps {
		declared = cls.TypeParams
	}
	if s := methodSig(declared, ps, r, d, 0, g.wildcards(nil, cls)); s != "" {
		g.cls.LastMethod().SetSignature(s)
	}
}

// inheritedImplCall calls member f of value class value rt, which is on
// the stack unboxed, through the static method that inheritedImpl names,
// with x's arguments, and reports whether it did.
func (g *gen) inheritedImplCall(x *syntax.Call, f *types.FunSym, rt types.Type) bool {
	if !types.Unboxed(rt) || omits(x, f) {
		return false
	}
	name, d, ok := g.inheritedImpl(rt.NonNull().C, f)
	if !ok {
		return false
	}
	g.callArgs(x, f)
	g.code.Invoke(cf.INVOKESTATIC, rt.NonNull().C.Name, name, d)
	return true
}

// inheritedImplGet calls member f, a getter or an operator whose
// arguments are on the stack after the receiver, on value class value
// rt, unboxed, as inheritedImplCall does, and reports whether it did.
func (g *gen) inheritedImplGet(f *types.FunSym, rt types.Type) bool {
	if !types.Unboxed(rt) {
		return false
	}
	name, d, ok := g.inheritedImpl(rt.NonNull().C, f)
	if !ok {
		return false
	}
	g.code.Invoke(cf.INVOKESTATIC, rt.NonNull().C.Name, name, d)
	return true
}

// hashCodeOf computes x.hashCode() of f, Any's member or the built-in
// extension Any?.hashCode(), whose receiver is on the stack as a non-null rt that
// isn't held as an object, as kotlinc computes the member it calls: a
// value class's hashCode-impl, or the primitive's box class's static
// hashCode. It reports whether it did.
func (g *gen) hashCodeOf(f *types.FunSym, rt types.Type) bool {
	anys := f.Facade == "kotlin/HashCodeKt" || f.Owner != nil && (f.Owner.Name == "java/lang/Object" || f.Owner.KotlinName == "kotlin/Any")
	if !anys || f.Name != "hashCode" || len(f.Params) > 0 || len(f.Contexts) > 0 || rt.N {
		return false
	}
	switch {
	case types.Unboxed(rt):
		// A program's class has hashCode-impl, as a class-path one's
		// (see valueClass).
		g.code.Invoke(cf.INVOKESTATIC, rt.C.Name, "hashCode-impl", "("+desc(rt.C.Underlying.Type)+")I")
	case rt.IsPrimitive():
		g.code.Invoke(cf.INVOKESTATIC, boxClass(rt.K), "hashCode", "("+desc(rt)+")I")
	default:
		return false
	}
	return true
}

// implDispatch loads the dispatch receiver of member extension f, of
// call or property read m, if it is a value of a value class that has a
// static method for f, which inheritedImpl names, unboxed, and returns
// the class; or else nil, having loaded nothing. A call that omits
// arguments calls f's $default instead.
func (g *gen) implDispatch(m *syntax.Member, f *types.FunSym, omitted bool) *types.ClassSym {
	if omitted {
		return nil
	}
	switch {
	case m.DispatchThis != nil:
		t := m.DispatchThis.Type()
		if !types.Unboxed(t) {
			return nil
		}
		if _, _, ok := g.inheritedImpl(t.NonNull().C, f); !ok {
			return nil
		}
		g.expr(m.DispatchThis)
		return t.NonNull().C
	case m.Dispatch == nil:
		o := g.thisClass()
		if o == nil || !o.Value || !types.Unboxed(o.This()) {
			return nil
		}
		if _, _, ok := g.inheritedImpl(o, f); !ok {
			return nil
		}
		g.loadThis()
		if !g.thisUnboxed() {
			g.unboxValue(o.This()) // the box, in a lambda's class
		}
		return o
	}
	return nil
}
