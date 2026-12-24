package codegen

import (
	"strconv"
	"strings"

	cf "github.com/barteo/kotlin-compiler-go/internal/classfile"
	"github.com/barteo/kotlin-compiler-go/internal/kmeta"
	"github.com/barteo/kotlin-compiler-go/internal/syntax"
	"github.com/barteo/kotlin-compiler-go/internal/types"
)

// SAM wrappers.
//
// A function value passed for a Kotlin fun interface, as handler in
// collect(handler) for a FlowCollector, is wrapped in an instance of a
// class that implements the interface by invoking the function, as kotlinc
// writes it: Facade$sam$pkg_Iface$0, one for each interface a file
// converts to, named after the file's facade. It also implements
// FunctionAdapter, by which two wrappers of the same function are equal.
// One passed for a Java interface is the object of an invokedynamic call
// site instead (see samIndy), as kotlinc's, except in the code of an
// inline function that other modules copy and with
// -Xsam-conversions=class, where it is wrapped too, in a class that isn't
// a FunctionAdapter.

// samWrap converts function value x.X to fun interface x.T.
func (g *gen) samWrap(x *syntax.Checked) {
	iface := x.T.NonNull().C
	if g.indySAM(iface) {
		g.samIndy(x)
		return
	}
	fn := desc(x.X.Type())
	name := g.samWrapper(iface, x.SAM, fn)
	if types.MayBeNull(x.X.Type()) {
		// A null function value is a null interface.
		tmp := g.code.AllocLocal(fn)
		g.expr(x.X)
		g.code.Local(cf.ASTORE, tmp)
		isNull, end := cf.NewLabel(), cf.NewLabel()
		g.code.Local(cf.ALOAD, tmp)
		g.code.Jump(cf.IFNULL, isNull)
		g.code.New(name)
		g.code.Op(cf.DUP)
		g.code.Local(cf.ALOAD, tmp)
		g.code.Invoke(cf.INVOKESPECIAL, name, "<init>", "("+fn+")V")
		g.code.Jump(cf.GOTO, end)
		g.code.Place(isNull)
		g.code.Op(cf.ACONST_NULL)
		g.code.Place(end)
		g.code.Checkcast(iface.Name)
		return
	}
	g.code.New(name)
	g.code.Op(cf.DUP)
	g.expr(x.X)
	g.code.Invoke(cf.INVOKESPECIAL, name, "<init>", "("+fn+")V")
	g.code.Checkcast(iface.Name)
}

// samWrapper returns the class that wraps a function value, whose class
// has descriptor fn, as interface iface, whose method is m. It writes the
// class the first time.
func (g *gen) samWrapper(iface *types.ClassSym, m *types.FunSym, fn string) string {
	key := samKey{iface, g.publicInline}
	if name, ok := g.shared.samImpls[key]; ok {
		return name
	}
	outer := g.file.Class()
	qualified := strings.NewReplacer("/", "_", "$", "_").Replace(iface.Name)
	if iface.KotlinName != "" {
		qualified = strings.NewReplacer("/", "_", ".", "_").Replace(iface.KotlinName)
	}
	name := outer + "$sam$" + qualified + "$0"
	if g.publicInline {
		// Public, for other modules' copies of the function: kotlinc's
		// Facade$sam$i$pkg_Iface$0.
		name = outer + "$sam$i$" + qualified + "$0"
	}
	if g.shared.samImpls == nil {
		g.shared.samImpls = map[samKey]string{}
	}
	g.shared.samImpls[key] = name
	sg := &gen{file: g.file, shared: g.shared, noLines: 1, publicInline: g.publicInline}
	sg.samWrapperClass(name, outer, iface, m, fn)
	return name
}

// samKey identifies a file's SAM wrapper class: there is one for each
// interface, and another for the bodies of inline functions.
type samKey struct {
	iface  *types.ClassSym
	inline bool
}

const adapter = "kotlin/jvm/internal/FunctionAdapter"

// samWrapperClass writes class name, which implements iface's method m
// by invoking a function of class descriptor fn.
func (g *gen) samWrapperClass(name, outer string, iface *types.ClassSym, m *types.FunSym, fn string) {
	access := uint16(0)
	if g.publicInline {
		access = cf.AccPublic
	}
	c := g.newClass(access|cf.AccFinal|cf.AccSuper|cf.AccSynthetic, name, "java/lang/Object")
	iface.Ensure()
	java := iface.External && !iface.FromKotlin // as kotlinc's, not a FunctionAdapter
	c.Interfaces = []string{iface.Name, adapter}
	if java {
		c.Interfaces = c.Interfaces[:1]
	}
	c.SourceFile = g.file.Path[strings.LastIndexByte(g.file.Path, '/')+1:]
	g.cls = c
	self := "L" + name + ";"
	fnClass := fn[1 : len(fn)-1]
	c.AddField(cf.AccPrivate|cf.AccFinal|cf.AccSynthetic, "function", fn)
	field := func() {
		g.code.Local(cf.ALOAD, 0)
		g.code.FieldInsn(cf.GETFIELD, name, "function", fn)
	}

	g.code = c.NewMethod(access, "<init>", "("+fn+")V")
	c.LastMethod().NameParams(paramNamed("function")...)
	g.code.AllocLocal(self)
	g.code.AllocLocal(fn)
	if !g.shared.opts.Assertions.NoParam {
		g.code.Local(cf.ALOAD, 1)
		g.code.Sconst("function")
		g.code.Invoke(cf.INVOKESTATIC, "kotlin/jvm/internal/Intrinsics", "checkNotNullParameter", "(Ljava/lang/Object;Ljava/lang/String;)V")
	}
	g.code.Local(cf.ALOAD, 0)
	g.code.Invoke(cf.INVOKESPECIAL, "java/lang/Object", "<init>", "()V")
	g.code.Local(cf.ALOAD, 0)
	g.code.Local(cf.ALOAD, 1)
	g.code.FieldInsn(cf.PUTFIELD, name, "function", fn)
	g.code.Op(cf.RETURN)
	g.check()

	// The interface's method passes its arguments, boxed, to invoke.
	d := samMethodDesc(m)
	g.code = c.NewMethod(cf.AccPublic|cf.AccFinal|cf.AccSynthetic, m.JVM(), d)
	g.code.AllocLocal(self)
	ps := cf.DescParams(d)
	slots := make([]int, len(ps))
	for i, p := range ps {
		slots[i] = g.code.AllocLocal(p)
	}
	field()
	g.invokeAsSAM(m, d, fnClass, slots)
	g.check()

	if !java {
		g.code = c.NewMethod(cf.AccPublic|cf.AccFinal, "getFunctionDelegate", "()Lkotlin/Function;")
		g.code.AllocLocal(self)
		field()
		g.code.Checkcast("kotlin/Function")
		g.code.Op(cf.ARETURN)
		g.check()

		g.adapterEquality(c, iface.Name)
	}
	g.samForwarders(c, iface)

	c.InnerClasses = append(c.InnerClasses, cf.InnerClassEntry{Inner: name, Access: access | cf.AccStatic | cf.AccFinal})
	c.Enclosing = &cf.EnclosingMethod{Class: outer}
	h := kmeta.WriteSynthetic()
	h.XI = kmeta.XILambda
	g.annotateMeta(c, g.inlineXI(h, kmeta.XIInlineLambda))
	g.shared.classes[name] = c
	g.shared.later = append(g.shared.later, name)
}

// adapterEquality writes the equals and hashCode of class c, which
// implements interface iface and FunctionAdapter, as kotlinc's: two
// objects of the interface are equal if their functions are.
func (g *gen) adapterEquality(c *cf.Class, iface string) {
	self := "L" + c.Name + ";"
	g.code = c.NewMethod(cf.AccPublic|cf.AccFinal, "equals", "(Ljava/lang/Object;)Z")
	c.LastMethod().NameParams(paramNamed("other")...)
	g.code.AllocLocal(self)
	g.code.AllocLocal(objectDesc)
	no := cf.NewLabel()
	end := cf.NewLabel()
	g.code.Local(cf.ALOAD, 1)
	g.code.InstanceOf(iface)
	g.code.Jump(cf.IFEQ, no)
	g.code.Local(cf.ALOAD, 1)
	g.code.InstanceOf(adapter)
	g.code.Jump(cf.IFEQ, no)
	g.code.Local(cf.ALOAD, 0)
	g.code.Checkcast(adapter)
	g.code.InvokeInterface(adapter, "getFunctionDelegate", "()Lkotlin/Function;")
	g.code.Local(cf.ALOAD, 1)
	g.code.Checkcast(adapter)
	g.code.InvokeInterface(adapter, "getFunctionDelegate", "()Lkotlin/Function;")
	g.code.Invoke(cf.INVOKESTATIC, "kotlin/jvm/internal/Intrinsics", "areEqual", "(Ljava/lang/Object;Ljava/lang/Object;)Z")
	g.code.Jump(cf.GOTO, end)
	g.code.Place(no)
	g.code.Iconst(0)
	g.code.Place(end)
	g.code.Op(cf.IRETURN)
	g.check()

	g.code = c.NewMethod(cf.AccPublic|cf.AccFinal, "hashCode", "()I")
	g.code.AllocLocal(self)
	g.code.Local(cf.ALOAD, 0)
	g.code.Checkcast(adapter)
	g.code.InvokeInterface(adapter, "getFunctionDelegate", "()Lkotlin/Function;")
	g.code.Invoke(cf.INVOKEVIRTUAL, "java/lang/Object", "hashCode", "()I")
	g.code.Op(cf.IRETURN)
	g.check()
}

// invokeAsSAM implements interface method m, of descriptor d, by invoking
// the function on the stack, of interface fnClass, with the method's
// arguments, in slots, boxed, and returning its result as the method's.
func (g *gen) invokeAsSAM(m *types.FunSym, d, fnClass string, slots []int) {
	ps := cf.DescParams(d)
	var kts []types.Type // the Kotlin types of the parameters
	if m.Ext {
		kts = append(kts, m.Recv)
	}
	for _, p := range m.Params {
		kts = append(kts, p.Type)
	}
	if len(kts) != len(ps) {
		kts = nil
	}
	for i, p := range ps {
		g.code.Local(loadOpOf(p), slots[i])
		if i < len(kts) && types.Unboxed(kts[i]) {
			g.boxValue(kts[i]) // a value class's value, which invoke takes boxed
		} else if len(p) == 1 {
			g.box(types.Type{K: types.DescKind(p[0])})
		}
	}
	g.code.InvokeInterface(fnClass, "invoke", "("+strings.Repeat(objectDesc, len(ps))+")"+objectDesc)
	switch r := cf.RetDesc(d); {
	case types.Unboxed(types.JVMRet(m)) && r != "V":
		g.castBox(types.AnyType.Nullable(), types.JVMRet(m))
		g.unboxValue(types.JVMRet(m))
	case r == "V":
		g.code.Op(cf.POP)
	case len(r) == 1:
		t := types.Type{K: types.DescKind(r[0])}
		g.code.Checkcast(boxClass(t.K))
		g.unbox(t)
	case r != objectDesc:
		g.code.Checkcast(className(r))
	}
	g.code.Op(returnOpOf(cf.RetDesc(d)))
}

// indySAM reports whether a function value converted to interface iface
// is an object of an invokedynamic call site, as kotlinc's of a Java
// interface, whose method, a private static one of the class, invokes the
// function: one of a Kotlin interface is wrapped in a class (see
// samWrapper), and so is one in the code of an inline function that
// other modules copy.
func (g *gen) indySAM(iface *types.ClassSym) bool {
	if g.publicInline || g.shared.opts.SAMClass || !iface.External {
		return false
	}
	iface.Ensure()
	return !iface.FromKotlin
}

// samIndy converts function value x.X to Java interface x.T with an
// invokedynamic call site, as kotlinc does: LambdaMetafactory implements
// the interface by a method that takes the function, and then the
// interface method's arguments, and invokes it. A null function value is
// a null interface.
func (g *gen) samIndy(x *syntax.Checked) {
	iface := x.T.NonNull().C
	fn := desc(x.X.Type())
	m := x.SAM
	method, samDesc := m.JVM(), samMethodDesc(m)
	key := g.cls.Name + "." + g.prefix
	name := g.prefix + "$" + strconv.Itoa(g.shared.count[key])
	g.shared.count[key]++
	implDesc := "(" + fn + samDesc[1:]

	access := uint16(cf.AccPrivate | cf.AccStatic | cf.AccFinal) // as kotlinc's, not synthetic
	if g.inInterface() {
		access &^= cf.AccFinal
	}
	mg := &gen{file: g.file, cls: g.cls, owner: g.owner, shared: g.shared, noLines: 1}
	mg.code = g.cls.NewMethod(access, name, implDesc)
	mg.code.Line(g.lineOf(x.Pos())) // the conversion's, as kotlinc's
	f := mg.code.AllocLocal(fn)
	var slots []int
	for _, p := range cf.DescParams(samDesc) {
		slots = append(slots, mg.code.AllocLocal(p))
	}
	mg.code.Local(cf.ALOAD, f)
	mg.invokeAsSAM(m, samDesc, className(fn), slots)
	mg.check()

	p := &g.cls.Pool
	impl := p.Method(g.cls.Name, name, implDesc)
	if g.inInterface() {
		impl = p.InterfaceMethod(g.cls.Name, name, implDesc)
	}
	bsm := p.Bootstrap(
		p.MethodHandle(cf.RefInvokeStatic, p.Method("java/lang/invoke/LambdaMetafactory", "metafactory", metafactory)),
		p.MethodType(samDesc),
		p.MethodHandle(cf.RefInvokeStatic, impl),
		p.MethodType(samDesc))
	site := "(" + fn + ")L" + iface.Name + ";"
	g.expr(x.X)
	if !types.MayBeNull(x.X.Type()) {
		g.code.InvokeDynamic(bsm, method, site)
		return
	}
	isNull, end := cf.NewLabel(), cf.NewLabel()
	g.code.Op(cf.DUP)
	g.code.Jump(cf.IFNULL, isNull)
	g.code.InvokeDynamic(bsm, method, site)
	g.code.Jump(cf.GOTO, end)
	g.code.Place(isNull)
	g.code.Op(cf.POP)
	g.code.Op(cf.ACONST_NULL)
	g.code.Place(end)
}
