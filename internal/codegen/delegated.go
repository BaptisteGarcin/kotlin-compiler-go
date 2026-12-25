package codegen

import (
	"slices"
	"strconv"
	"strings"

	cf "github.com/barteo/kotlin-compiler-go/internal/classfile"
	"github.com/barteo/kotlin-compiler-go/internal/syntax"
	"github.com/barteo/kotlin-compiler-go/internal/types"
)

// Delegated properties (see check/delegated.go) are generated from what
// the parser and the checker make of them: a field x$delegate, accessors
// that call its getValue and setValue, and the KProperty objects these
// take, which kotlinc keeps in a static array, $$delegatedProperties.

const kpropsDesc = "[Lkotlin/reflect/KProperty;"

// propRef pushes a delegated property's KProperty, or null if its
// delegate doesn't use it.
func (g *gen) propRef(x *syntax.PropRef) {
	if x.Index < 0 {
		g.code.Op(cf.ACONST_NULL)
		return
	}
	g.code.FieldInsn(cf.GETSTATIC, x.Owner, "$$delegatedProperties", kpropsDesc)
	g.code.Iconst(int32(x.Index))
	g.code.Op(cf.AALOAD)
}

// kprops declares the class's $$delegatedProperties, and creates it in
// the <clinit> being generated, as kotlinc does: a class's properties'
// KProperty objects are property references with a receiver, the
// others without one, and those of extension properties take one more.
func (g *gen) kprops(refs []*syntax.PropRef) {
	if len(refs) == 0 {
		return
	}
	acc := uint16(cf.AccStatic | cf.AccFinal | cf.AccSynthetic)
	if g.inInterface() {
		acc |= cf.AccPublic // an interface's fields are public
	}
	g.cls.AddField(acc, "$$delegatedProperties", kpropsDesc)
	g.cls.LastField().SetSignature("[Lkotlin/reflect/KProperty<Ljava/lang/Object;>;") // as kotlinc's
	c := g.code
	c.Iconst(int32(len(refs)))
	c.ANewArray("kotlin/reflect/KProperty")
	for i, r := range refs {
		impl := "kotlin/jvm/internal/PropertyReference"
		if r.Mutable {
			impl = "kotlin/jvm/internal/MutablePropertyReference"
		}
		flags := int32(1) // top level or local: no receiver
		if r.Owner != g.file.Class() {
			flags = 0 // a class's: its local's metadata is the class's
		}
		recvs := 0
		if r.Recv {
			recvs++
			flags = 0
		}
		if r.Ext {
			recvs++
		}
		impl += strconv.Itoa(recvs) + "Impl"
		c.Op(cf.DUP)
		c.Iconst(int32(i))
		c.New(impl)
		c.Op(cf.DUP)
		c.LdcClass(r.Owner)
		c.Sconst(r.Name)
		c.Sconst(r.Sig)
		c.Iconst(flags)
		c.Invoke(cf.INVOKESPECIAL, impl, "<init>", "(Ljava/lang/Class;Ljava/lang/String;Ljava/lang/String;I)V")
		c.Op(cf.AASTORE)
	}
	c.FieldInsn(cf.PUTSTATIC, refs[0].Owner, "$$delegatedProperties", kpropsDesc)
}

// isDelegateField reports whether a property is a delegated property's
// field, x$delegate, which has no accessors.
func isDelegateField(decl any) bool {
	pd, ok := decl.(*syntax.PropDecl)
	return ok && pd.DelegateOf != nil
}

// kpropSuper returns the superclass of the class of a property
// reference's KProperty (see lambdaClass): kotlin.jvm.internal's
// PropertyReference1Impl for C::p, PropertyReference0Impl for x::p and
// ::p, and their Mutable versions for a var's.
func kpropSuper(x *syntax.Lambda) string {
	impl := "kotlin/jvm/internal/PropertyReference"
	if x.KProp.Set != nil {
		impl = "kotlin/jvm/internal/MutablePropertyReference"
	}
	return impl + strconv.Itoa(len(x.ParamSyms())) + "Impl"
}

// kpropInit calls the constructor of a property reference's superclass,
// with this pushed: it takes the array of the context arguments the
// reference binds, which ctx pushes if it binds any, the receiver of
// x::p, in slot bound, then the class that declares the property, or its
// file's facade, its name and its getter's JVM name and descriptor, and
// flags, 1 for a top-level property.
func (g *gen) kpropInit(c *cf.Code, x *syntax.Lambda, super string, bound int, ctx func()) {
	k := x.KProp
	var owner, sig string
	flags := int32(1)
	switch {
	case k.Getter != nil && k.Getter.Owner != nil:
		owner, sig, flags = g.kfunOf(k.Getter)
		owner = refOwner(x, k.Getter.Owner)
		if x.Ref.Name == "size" && refRecv(x).NonNull().IsArray() {
			sig = "getSize()I" // of a class no class file declares
		}
	case k.Getter != nil:
		owner, sig = k.Getter.Facade, k.Getter.JVM()+funDesc(k.Getter)
	case k.Prop.Kind == types.Global:
		owner, sig = k.Prop.Facade, propRefGetter(k.Prop)
	default:
		owner, sig, flags = refOwner(x, k.Prop.Owner), propRefGetter(k.Prop), 0
	}
	d := "("
	if ctx != nil {
		ctx()
		d += "[Ljava/lang/Object;"
	}
	if k.Bound {
		g.loadBound(c, x, bound)
		d += "Ljava/lang/Object;"
	}
	d += "Ljava/lang/Class;Ljava/lang/String;Ljava/lang/String;I)V"
	c.LdcClass(owner)
	c.Sconst(x.Ref.Name)
	c.Sconst(sig)
	c.Iconst(flags)
	c.Invoke(cf.INVOKESPECIAL, super, "<init>", d)
}

// propRefGetter returns the getter's JVM name and descriptor that a
// reference to property p passes. A property without accessors (a
// private one with default ones, a const or a @JvmField) has none in its
// metadata, so kotlin-reflect looks for the getter its field would have,
// getX()T, without the mangling of a value class type: kotlinc passes
// that.
func propRefGetter(p *types.VarSym) string {
	name := types.GetterJVM(p)
	if p.Private || p.Const || p.JvmField {
		name = types.GetterName(p.Name)
	}
	if o := p.Owner; o != nil && o.Value && p != o.Underlying {
		return name + "(" + desc(o.Underlying.Type) + ")" + desc(types.GetterType(p)) // its static method, which takes the value
	}
	return name + "()" + desc(types.GetterType(p))
}

// loadBound loads the receiver of reference x::p, in slot bound, boxed if
// it is a primitive or a value class's.
func (g *gen) loadBound(c *cf.Code, x *syntax.Lambda, bound int) {
	v := x.Ref.Bound
	c.Local(loadOpOf(storageDesc(v)), bound)
	code := g.code
	g.code = c
	g.boxReceiver(v.Type)
	g.code = code
}

// kfunInit calls the constructor of a function reference's superclass,
// FunctionReferenceImpl, with this pushed: see kfunArgs. The receiver of
// x::f is in slot bound.
func (g *gen) kfunInit(c *cf.Code, x *syntax.Lambda, super string, bound int, ctx func()) {
	var load func()
	if bound >= 0 {
		load = func() { g.loadBound(c, x, bound) }
	}
	g.kfunArgs(c, x, super, ctx, load)
}

// kfunArgs calls the constructor of FunctionReferenceImpl, or super, its
// subclass, for reference x: it takes the function's arity, the array of
// the context arguments the reference binds, which ctx pushes if it binds
// any, the receiver of x::f, which load pushes, then the class that
// declares the function, or its file's facade, its name and its method's
// JVM name and descriptor, and flags, 1 for a top-level function. A
// constructor's name is <init>.
func (g *gen) kfunArgs(c *cf.Code, x *syntax.Lambda, super string, ctx, load func()) {
	f := x.KFun.Sym
	if x.KFun.SAM {
		// ::KRunnable: FunInterfaceConstructorReference takes the
		// interface, by which the references to it are equal.
		c.LdcClass(f.Owner.Name)
		c.Invoke(cf.INVOKESPECIAL, super, "<init>", "(Ljava/lang/Class;)V")
		return
	}
	name := x.Ref.Name
	var owner, sig string
	var flags int32
	prim := false
	ctor := x.KFun.Ctor
	switch lib := x.Ref.Lib; {
	case lib != nil:
		owner, sig = lib.Owner, lib.Sig
		if owner != types.IntrinsicsKotlin && !strings.HasPrefix(sig, "<init>") {
			flags = 1
		}
	case builtinMemberRef(x):
		owner, sig, prim = builtinRefOwner(x)
		ctor = nil // Int::rangeTo's
	default:
		owner, sig, flags = g.kfunOf(f)
		if f.Owner != nil && localOf(f) == nil {
			owner = refOwner(x, f.Owner)
		}
	}
	if strings.HasPrefix(sig, "<init>") {
		name = "<init>" // IntArray's, or String's
	}
	if ctor != nil && ctor.Value {
		// A value class's: its static constructor-impl, as kotlinc's.
		u := desc(ctor.Underlying.Type)
		owner, name, sig, flags = ctor.Name, "<init>", "constructor-impl("+strings.TrimPrefix(ctorJVMDesc(f), "("), 0
		sig = strings.TrimSuffix(sig, "V") + u
	} else if ctor != nil {
		owner, name, sig, flags = x.KFun.Ctor.Name, "<init>", "<init>"+ctorJVMDesc(f), 0
		if f.Desc == "" && hasValueParam(f) && !f.Private && !f.Owner.Sealed && !f.Owner.Value {
			// One that takes a value class: the metadata's signature,
			// the marker constructor's, as kotlinc's.
			sig = "<init>" + withMarker(ctorJVMDesc(f))
		}
	}
	arity := x.T.A.Len() - 1
	if x.SAM != nil {
		arity = len(x.SAM.Params) // a fun interface's: see funAdapter
	}
	if x.Suspend {
		arity++ // the continuation
	}
	if x.ComposableRef() {
		// As kotlinc's, the Composer and the change flags too: its
		// interface's.
		arity += 1 + types.ChangedInts(arity+1)
	}
	c.Iconst(int32(arity))
	d := "(I"
	if ctx != nil {
		ctx()
		d += "[Ljava/lang/Object;"
	}
	if load != nil {
		load()
		d += "Ljava/lang/Object;"
	}
	d += "Ljava/lang/Class;Ljava/lang/String;Ljava/lang/String;I)V"

	if prim {
		c.FieldInsn(cf.GETSTATIC, owner, "TYPE", "Ljava/lang/Class;") // int.class, as kotlinc's kotlin.Int
	} else {
		c.LdcClass(owner)
	}
	c.Sconst(name)
	c.Sconst(sig)
	c.Iconst(flags | x.KFunFlags)
	c.Invoke(cf.INVOKESPECIAL, super, "<init>", d)
}

// refContextArgs returns the context arguments that reference x binds
// where it is made (CallableReferencesToContextual): those of the call its
// lambda makes, or of the getter of the property it reads. They are
// implicit values, this or receivers and context parameters around, which
// the lambda captures.
func refContextArgs(x *syntax.Lambda) []syntax.Expr {
	if x.Ref == nil || x.Body == nil || len(x.Body.Stmts) == 0 {
		return nil
	}
	call := x.KFun
	if call == nil {
		if s, ok := x.Body.Stmts[0].(*syntax.ExprStmt); ok {
			switch e := s.X.(type) {
			case *syntax.Call:
				call = e
			case *syntax.Ident:
				call = e.Call
			case *syntax.Member:
				call = e.Call
			}
		}
	}
	if call == nil || call.Sym == nil || call.Invoke || len(call.Sym.Contexts) == 0 {
		return nil
	}
	return call.Ctx
}

// refContextArray pushes the array of the context arguments ctx that a
// reference binds, as kotlinc's FunctionReferenceImpl and
// PropertyReference take them, boxed: capture pushes a captured local's
// value, and this the enclosing object, which the code that runs reads
// from where it holds them.
func (g *gen) refContextArray(c *cf.Code, ctx []syntax.Expr, capture func(*types.VarSym), this func()) {
	code := g.code
	g.code = c
	defer func() { g.code = code }()
	c.Iconst(int32(len(ctx)))
	c.ANewArray("java/lang/Object")
	for i, e := range ctx {
		c.Op(cf.DUP)
		c.Iconst(int32(i))
		switch th, _ := e.(*syntax.This); {
		case th != nil && th.Obj != nil:
			g.objectRef(th.Obj)
		case th != nil && th.Recv != nil:
			capture(th.Recv)
			if t := types.HeldAs(th.Recv.Type); t.IsPrimitive() || types.Unboxed(t) {
				g.boxReceiver(t)
			}
		case th != nil:
			this()
		default:
			panic("kc: a reference's context argument that isn't an implicit value")
		}
		c.Op(cf.AASTORE)
	}
}

// refRecv returns the type of the receiver of reference x, C of C::f or
// the type of x::f's x, or the invalid type if it has none.
func refRecv(x *syntax.Lambda) types.Type {
	if x.Ref.Bound != nil {
		return types.HeldAs(x.Ref.Bound.Type)
	}
	return x.Ref.Recv
}

// builtinMemberRef reports whether reference x names a member of a
// built-in class that no class file declares, whose call the checker
// made one of an operation or of another function: Int::and, or
// Any::hashCode, which HashCodeKt.hashCode computes.
func builtinMemberRef(x *syntax.Lambda) bool {
	f, recv := x.KFun.Sym, refRecv(x)
	if f == nil {
		return true
	}
	switch f.Builtin {
	case types.ArrayGet, types.ArraySet, types.ArrayClone:
		return true
	}
	if recv.K == types.Invalid || types.MayBeNull(recv) && !recv.P {
		return false
	}
	prim := recv.NonNull().IsPrimitive()
	if types.Unboxed(recv) && f.Owner != nil && (f.Owner.Name == "java/lang/Object" || f.Owner.External) {
		switch x.Ref.Name {
		case "hashCode", "equals", "toString":
			return true
		}
	}
	switch x.Ref.Name {
	case "hashCode":
		return f.Facade == "kotlin/HashCodeKt" || f.Owner != nil && f.Owner.Name == "java/lang/Object" && recv.NonNull().K != types.Class
	case "equals":
		return f.Owner != nil && f.Owner.Name == "java/lang/Object" && recv.NonNull().K != types.Class
	case "compareTo":
		return f.Facade == "kotlin/CompareToKt" && prim
	case "iterator":
		return recv.NonNull().IsArray()
	case "rangeTo":
		return prim && x.KFun.Ctor != nil
	case "rangeUntil":
		return prim && f.Name == "until"
	}
	return false
}

// builtinRefOwner returns the class and the signature that reference x
// to a built-in member of its receiver, as Int::and, names: the
// receiver's class, as kotlinc's kotlin.Int, and the member's name and
// descriptor without the receiver, and(I)I. prim is set for a primitive
// type's class, which is the box's TYPE. The built-in extensions of
// nullable types, Any?.toString and String?.plus, are
// types.IntrinsicsKotlin's.
func builtinRefOwner(x *syntax.Lambda) (owner, sig string, prim bool) {
	const object, str = "Ljava/lang/Object;", "Ljava/lang/String;"
	ps := x.ParamSyms()
	if x.Ref.Bound == nil && x.Ref.Recv.K != types.Invalid {
		ps = ps[1:]
	}
	recv, name := refRecv(x), x.Ref.Name
	if x.KFun.Builtin == types.NewString {
		return "java/lang/String", "<init>()V", false // ::String
	}
	if types.MayBeNull(recv) && !recv.P {
		switch name {
		case "toString":
			return types.IntrinsicsKotlin, "toString(" + object + ")" + str, false
		case "plus":
			return types.IntrinsicsKotlin, "plus(" + str + object + ")" + str, false
		}
	}
	recv = types.Erase(recv.NonNull())
	if types.Unboxed(recv) {
		// A value class's, its static method, which takes the value
		// first: UInt::hashCode.
		ret := map[string]string{"hashCode": ")I", "equals": object + ")Z", "toString": ")" + str}[name]
		return recv.C.Name, name + "-impl(" + desc(recv) + ret, false
	}
	array := recv.IsArray()
	switch d := desc(recv); {
	case recv.IsPrimitive():
		owner, prim = boxClass(recv.K), true
	case strings.HasPrefix(d, "[L") || strings.HasPrefix(d, "[["):
		owner = "[" + object
	case array:
		owner = d
	default:
		owner = strings.TrimSuffix(d[1:], ";")
	}
	params, ret := "", desc(types.Erase(x.KFun.Type()))
	for _, p := range ps {
		params += desc(types.Erase(p.Type))
	}
	switch {
	case name == "equals":
		params = object
	case array && name == "get":
		ret = owner[1:]
	case array && name == "set":
		params, ret = "I"+owner[1:], "V"
	case array && name == "clone":
		ret = owner
	case name == "get": // String's
		name = "charAt"
	case name == "plus" && recv.K == types.String:
		params = object
	case recv.IsNumeric() && len(ps) == 0:
		// Number's conversions, by their names in java.lang.Number.
		switch name {
		case "toByte", "toShort", "toInt", "toLong", "toFloat", "toDouble":
			name = strings.ToLower(name[2:]) + "Value"
		}
	}
	return owner, name + "(" + params + ")" + ret, prim
}

// kfunSuper returns the superclass of reference x's FunctionReference:
// FunctionReferenceImpl, AdaptedFunctionReference if it is adapted, or
// FunInterfaceConstructorReference for a fun interface's constructor,
// ::KRunnable, as kotlinc's.
func kfunSuper(x *syntax.Lambda) string {
	switch {
	case x.KFun.SAM:
		return "kotlin/jvm/internal/FunInterfaceConstructorReference"
	case x.KFunAdapted:
		return "kotlin/jvm/internal/AdaptedFunctionReference"
	}
	return "kotlin/jvm/internal/FunctionReferenceImpl"
}

// refOwner returns the class that reference x names as the owner of its
// member of class declaring, as kotlinc does: the class of the receiver
// it is made on, whose member it is, maybe as a fake override with the
// supertype's type arguments, rather than the supertype that declares it.
func refOwner(x *syntax.Lambda, declaring *types.ClassSym) string {
	t := refRecv(x)
	if t = t.NonNull(); t.K == types.Class && t.C != declaring && t.C.IsSubclassOf(declaring) {
		return t.C.Name
	}
	return declaring.Name
}

// kfunOf returns what a FunctionReferenceImpl of f takes: the class that
// declares f, or its file's facade, its method's JVM name and
// descriptor, and flags, 1 for a top-level function.
func (g *gen) kfunOf(f *types.FunSym) (owner, sig string, flags int32) {
	switch lf := localOf(f); {
	case lf != nil:
		// A local function, which has no owner to kotlin.reflect: its
		// method's name, as kotlinc's.
		return "kotlin/jvm/internal/Intrinsics$Kotlin", lf.Method + g.localDesc(lf), 0
	case f.Owner != nil && f.Owner.Value && f.Desc == "" && f.Name != "<init>" && !f.Static:
		// A value class's member, its static method, which takes the
		// value first, as kotlinc's.
		return f.Owner.Name, f.JVM() + "(" + desc(f.Owner.Underlying.Type) + funDesc(f)[1:], 0
	case f.Owner != nil:
		return f.Owner.Name, f.JVM() + funDesc(f), 0
	}
	return f.Facade, f.JVM() + funDesc(f), 1
}

// A property delegated to a property reference, val x by s::p, has no
// delegate (see syntax.PropDecl.RefDelegate): its accessors read and
// write p on the reference's receiver, which its field x$receiver keeps
// if they can't evaluate it again, and getX$delegate makes the reference
// for reflection.

// refNoField reports whether decl is the field of a property delegated
// to a property reference that keeps no receiver: no field, only the
// receiver's evaluation where the property is initialized.
func refNoField(decl any) bool {
	pd, ok := decl.(*syntax.PropDecl)
	return ok && pd.DelegateOf != nil && pd.DelegateOf.RefDelegate != nil && !pd.KeepsRecv
}

// refAccessor generates the code of accessor fd of a property delegated
// to a property reference: the reference's lambda's, or its setter's,
// with the receiver in a local.
func (g *gen) refAccessor(fd *syntax.FunDecl) {
	pd := fd.RefDelegate
	l := pd.RefDelegate
	sym := fd.Sym
	g.line(fd.P)
	if l.KProp.Bound {
		b := l.Ref.Bound
		g.loadRefRecv(pd)
		k := g.code.AllocLocal(desc(b.Type))
		g.code.Local(storeOp(b.Type), k)
		g.setSlot(b, k)
	}
	if fd == pd.Getter {
		g.exprAs(l.Body.Stmts[0].(*syntax.ExprStmt).X, types.JVMRet(sym))
		g.ret(types.JVMRet(sym))
		return
	}
	set := l.KProp.Set
	ps := set.ParamSyms()
	g.setSlot(ps[len(ps)-1], g.slot(sym.Params[0]))
	g.block(set.Body, types.UnitType, false)
	g.ret(types.UnitType)
}

// loadRefRecv pushes the receiver of the property reference that
// property pd is delegated to: its field, x$receiver, or the receiver
// evaluated again.
func (g *gen) loadRefRecv(pd *syntax.PropDecl) {
	f := pd.Field
	if !f.KeepsRecv {
		g.exprAs(pd.RefDelegate.Ref.BoundExpr, pd.RefDelegate.Ref.Bound.Type)
		return
	}
	d := desc(types.FieldType(f.Sym))
	switch {
	case f.Sym.Kind == types.Global:
		g.code.FieldInsn(cf.GETSTATIC, f.Sym.FieldClass(), f.Name, d)
		return
	case f.Sym.StaticField():
		g.staticField(cf.GETSTATIC, f.Sym) // an object's
		return
	}
	g.code.Local(cf.ALOAD, 0)
	g.code.FieldInsn(cf.GETFIELD, g.owner.Name, f.Name, d)
}

// refDelegateName returns the name of the static method that makes the
// property reference of property p delegated to one, getX$delegate.
func refDelegateName(p *types.VarSym) string { return types.GetterJVM(p) + "$delegate" }

// refDelegateDesc returns the descriptor of property p's getX$delegate:
// it takes the instance of a class's property, but for a top-level one
// and an object's @JvmStatic one, whose getter is static too.
func refDelegateDesc(p *types.VarSym) string {
	if p.Kind == types.Global || p.StaticGetter {
		return "()" + objectDesc
	}
	return "(L" + p.Owner.Name + ";)" + objectDesc
}

// refDelegateMethod generates, for property pd delegated to a property
// reference, the private static method getX$delegate that makes the
// reference, as kotlinc does: it takes the instance of a class's
// property.
func (g *gen) refDelegateMethod(pd *syntax.PropDecl) {
	l := pd.RefDelegate
	p := pd.Sym
	d := refDelegateDesc(p)
	member := d != "()"+objectDesc
	if p.Kind != types.Global && !member {
		// An object's @JvmStatic property's: its this is the instance.
		saved := g.objThis
		g.objThis = true
		defer func() { g.objThis = saved }()
	}
	g.code = g.cls.NewMethod(cf.AccPrivate|cf.AccStatic, refDelegateName(p), d)
	if member {
		g.code.NameLocal(g.code.AllocLocal("L"+g.owner.Name+";"), "<this>")
		if len(g.owner.TypeParams) > 0 {
			sig := methodSig(nil, []sigPart{typedPart(refDelegateRecv(g.owner), nil)}, typedPart(types.AnyType.Nullable(), nil), d, 0, inParam)
			if sig != "" {
				g.cls.LastMethod().SetSignature(sig)
			}
		}
	}
	if o := g.owner; member && (o.Anonymous || o.Inner || o.Local) {
		if cd, ok := o.Decl.(*syntax.ClassDecl); ok {
			g.loadCaptures(cd, 0) // this@Outer and the captured locals, from the instance
		}
	}
	g.line(pd.P)
	bound := -1
	if l.KProp.Bound {
		b := l.Ref.Bound
		g.loadRefRecv(pd)
		bound = g.code.AllocLocal(desc(b.Type))
		g.code.Local(storeOp(b.Type), bound)
		g.setSlot(b, bound)
	}
	super := kpropSuper(l)
	g.code.New(super)
	g.code.Op(cf.DUP)
	g.kpropInit(g.code, l, super, bound, nil)
	g.code.Op(cf.ARETURN)
	g.check()
}

// refDelegateRecv returns the type of the parameter of class cls's
// getX$delegate as its generic signature writes it, as kotlinc's: cls
// with each type argument its parameter's first upper bound, in which
// cls's type parameters are star projections, H<Number, List<?>> of
// H<T : Number, U : List<T>>.
func refDelegateRecv(cls *types.ClassSym) types.Type {
	own := func(t types.Type) bool { return t.IsParam() && slices.Contains(cls.TypeParams, t.Param()) }
	var star func(t types.Type) types.Type
	star = func(t types.Type) types.Type {
		if t.K != types.Class || t.A == nil || t.A.Len() == 0 {
			return t
		}
		args := slices.Clone(t.A.List)
		for i, a := range args {
			switch {
			case a.V == types.Star:
			case own(a.T):
				args[i] = types.Arg{V: types.Star}
			default:
				args[i].T = star(a.T)
			}
		}
		t.A = types.MakeArgs(args)
		return t
	}
	args := make([]types.Arg, len(cls.TypeParams))
	for i, tp := range cls.TypeParams {
		b := types.AnyType.Nullable()
		if len(tp.Bounds) > 0 {
			b = tp.Bounds[0]
		}
		if own(b) {
			args[i] = types.Arg{V: types.Star}
		} else {
			args[i] = types.Arg{V: types.Inv, T: star(b)}
		}
	}
	return types.GenericType(cls, args)
}
