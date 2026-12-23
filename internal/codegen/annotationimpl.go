package codegen

import (
	"slices"
	"strings"

	cf "github.com/barteo/kotlin-compiler-go/internal/classfile"
	"github.com/barteo/kotlin-compiler-go/internal/kmeta"
	"github.com/barteo/kotlin-compiler-go/internal/syntax"
	"github.com/barteo/kotlin-compiler-go/internal/types"
)

// Annotation instances.
//
// An instantiation of an annotation class, A(x), creates an instance of a
// class that implements the annotation interface, as kotlinc writes it:
// Outer$annotationImpl$pkg_A$0, one for each annotation class a file
// instantiates, named after the class or facade of its first
// instantiation. It keeps the values in fields, a KClass as a Class, and
// implements equals, hashCode and toString as java.lang.annotation.
// Annotation specifies them, and annotationType.

// A Java annotation interface's instance, J(x), is created the same way,
// by a class of the same name: its constructor takes the parameters of
// the checker's constructor for J, the value method's first, and its
// fields, accessors and toString follow the order of J's methods, as
// kotlinc's.

// javaAnnotationClass reports whether cls is a Java annotation interface
// of the class path or the program's Java sources.
func javaAnnotationClass(cls *types.ClassSym) bool {
	return cls.External && cls.Interface && cls.Java == nil && !cls.KotlinAnnotation() && cls.Retention != types.NoRetention
}

// annotationNew creates an instance of annotation class x.Ctor.
func (g *gen) annotationNew(x *syntax.Call) {
	impl := g.annotationImpl(x.Ctor, x.Sym.Params, x.Elements, x.P.Line)
	d := methodDesc(x.Sym.Params, types.UnitType)
	var mask argMask
	if g.argsSuspend(x.Args) || inlinesCode(x.Args) {
		mask = g.argsFirst(x, impl) // as a class's constructor call
	} else {
		g.code.New(impl)
		g.code.Op(cf.DUP)
		mask = g.callArgs(x, x.Sym)
	}
	if mask.any() {
		g.pushMask(mask, len(x.Sym.Params))
		d = defaultsDesc(d, x.Sym.Params, len(x.Sym.Params), ctorMarker)
	}
	g.code.Invoke(cf.INVOKESPECIAL, impl, "<init>", d)
	g.code.Checkcast(x.Ctor.Name)
}

// argsFirst evaluates the arguments of constructor call x before the new
// of class name, whose object is below them on the stack, and returns the
// mask of the omitted ones.
func (g *gen) argsFirst(x *syntax.Call, name string) argMask {
	depth := g.code.Depth()
	g.outerArg(x)
	mask := g.callArgs(x, x.Sym)
	args, _ := g.code.SpillAbove(depth)
	g.code.New(name)
	g.code.Op(cf.DUP)
	g.code.Unspill(args)
	return mask
}

// annotationImpl returns the class that implements annotation class ann,
// which it writes the first time, with the line of that instantiation.
// Its constructor takes params, and those of the Java annotations in its
// default values elements.
func (g *gen) annotationImpl(ann *types.ClassSym, params []*types.VarSym, elements types.Elements, line int) string {
	outer := g.cls.Name
	if g.owner != nil {
		outer = g.owner.Name
	}
	return g.annotationImplIn(ann, params, elements, outer, line)
}

// annotationImplIn is annotationImpl in class outer.
func (g *gen) annotationImplIn(ann *types.ClassSym, params []*types.VarSym, elements types.Elements, outer string, line int) string {
	if name, ok := g.shared.annImpls[ann]; ok {
		return name
	}
	// Named after the annotation class's qualified name, app_Outer_A.
	name := outer + "$annotationImpl$" + strings.NewReplacer("/", "_", "$", "_").Replace(ann.Name) + "$0"
	if g.shared.annImpls == nil {
		g.shared.annImpls = map[*types.ClassSym]string{}
	}
	g.shared.annImpls[ann] = name
	ig := &gen{file: g.file, shared: g.shared, noLines: 1}
	ig.elements = elements
	ig.annotationClassImpl(name, outer, ann, params, line, false)
	return name
}

// serialInfoImpl writes the nested class Impl of annotation class cd, of
// class file c, that the kotlinx.serialization plugin gives an annotation
// class it copies into descriptors: as an annotation instance's class,
// but without equals, hashCode, toString and annotationType, and with a
// constructor that checks its parameters, as a public one.
func (g *gen) serialInfoImpl(cd *syntax.ClassDecl, c *cf.Class) string {
	name := c.Name + "$Impl"
	ig := &gen{file: g.file, shared: g.shared, noLines: 1}
	ig.annotationClassImpl(name, c.Name, cd.Sym, cd.Sym.AnnotationParams, cd.P.Line, true)
	c.InnerClasses = append(c.InnerClasses, ig.cls.InnerClasses...)
	return name
}

// annotationClassImpl writes class name, which implements annotation
// class ann. serial makes it the serialization plugin's Impl, nested in
// ann (serialInfoImpl).
func (g *gen) annotationClassImpl(name, outer string, ann *types.ClassSym, params []*types.VarSym, line int, serial bool) {
	// The members, in the order of the annotation's methods.
	members := params
	if len(ann.AnnotationOrder) > 0 {
		members = slices.Clone(params)
		rank := func(p *types.VarSym) int {
			if i := slices.Index(ann.AnnotationOrder, p.Name); i >= 0 {
				return i
			}
			return len(ann.AnnotationOrder)
		}
		slices.SortStableFunc(members, func(a, b *types.VarSym) int { return rank(a) - rank(b) })
	}
	var defaults []*syntax.CtorParam // the source's, with the default values
	if cd, ok := ann.Decl.(*syntax.ClassDecl); ok {
		defaults = cd.CtorParams
	}
	c := g.newClass(cf.AccPublic|cf.AccFinal|cf.AccSuper|cf.AccSynthetic, name, "java/lang/Object")
	c.Interfaces = []string{ann.Name}
	c.SourceFile = g.file.Path[strings.LastIndexByte(g.file.Path, '/')+1:]
	c.Line = line
	g.cls = c
	self := "L" + name + ";"
	jvm := func(p *types.VarSym) string { return annotationJVM(p.Type) }
	for _, p := range members {
		c.AddField(cf.AccPrivate|cf.AccFinal|cf.AccSynthetic, p.Name, jvm(p))
	}

	// The constructor stores the values, a KClass's Class.
	// The parameters' slots: the symbols are the annotation class's, which
	// other files' code generation shares.
	slots := make([]int, len(params))
	d := methodDesc(params, types.UnitType)
	g.code = c.NewMethod(cf.AccPublic, "<init>", d)
	g.nameFun(c.LastMethod(), &types.FunSym{}, nil, params, nil)
	g.code.AllocLocal(self)
	for i, p := range params {
		slots[i] = g.code.AllocLocal(desc(p.Type))
	}
	if serial {
		m := c.LastMethod()
		var ps []sigPart
		for i, p := range params {
			g.checkParam(slots[i], p.Type, p.Name)
			nullability(paramAdder(m, i), p.Type)
			var ref *syntax.TypeRef
			if i < len(defaults) && !defaults[i].Param.Vararg {
				ref = defaults[i].Type
			}
			ps = append(ps, typedPart(p.Type, ref))
		}
		if s := methodSig(nil, ps, sigPart{t: types.UnitType}, d, 0, g.wildcards(nil, ann)); s != "" {
			m.SetSignature(s)
		}
	}
	g.code.Local(cf.ALOAD, 0)
	g.code.Invoke(cf.INVOKESPECIAL, "java/lang/Object", "<init>", "()V")
	for i, p := range params {
		g.code.Local(cf.ALOAD, 0)
		g.code.Local(loadOp(p.Type), slots[i])
		g.javaClasses(p.Type)
		g.code.FieldInsn(cf.PUTFIELD, name, p.Name, jvm(p))
	}
	g.code.Op(cf.RETURN)
	g.check()

	// The constructor for omitted arguments computes their default
	// values.
	if hasDefault(params) {
		g.code = c.NewMethod(cf.AccPublic|cf.AccSynthetic, "<init>", defaultsDesc(d, params, len(params), ctorMarker))
		g.code.AllocLocal(self)
		for i, p := range params {
			slots[i] = g.code.AllocLocal(desc(p.Type))
		}
		masks := g.allocMasks(len(params), ctorMarker)
		for j, p := range params {
			lib := ann.AnnotationDefaults[p.Name] // a class-path annotation's
			if !p.Default || lib == nil && (j >= len(defaults) || defaults[j].Default == nil) || lib != nil && !g.elements.Known(lib, p.Type) {
				// A default whose value kc doesn't know, which the
				// checker has every instantiation pass.
				continue
			}
			skip := cf.NewLabel()
			g.jumpIfPassed(masks, j, skip)
			if lib != nil {
				g.elementValue(*lib, p.Type, outer, line)
			} else {
				g.exprAs(defaults[j].Default, p.Type)
			}
			g.code.Local(storeOp(p.Type), slots[j])
			g.code.Place(skip)
		}
		g.code.Local(cf.ALOAD, 0)
		for i, p := range params {
			g.code.Local(loadOp(p.Type), slots[i])
		}
		g.code.Invoke(cf.INVOKESPECIAL, name, "<init>", d)
		g.code.Op(cf.RETURN)
		g.check()
	}

	field := func(p *types.VarSym) {
		g.code.Local(cf.ALOAD, 0)
		g.code.FieldInsn(cf.GETFIELD, name, p.Name, jvm(p))
	}
	for _, p := range members {
		g.code = c.NewMethod(cf.AccPublic|cf.AccFinal|cf.AccSynthetic, p.Name, "()"+jvm(p))
		g.code.AllocLocal(self)
		field(p)
		g.code.Op(returnOp(p.Type))
		g.check()
	}
	if serial {
		e := cf.InnerClassEntry{Inner: name, Outer: outer, Simple: "Impl", Access: cf.AccPublic | cf.AccStatic | cf.AccFinal | cf.AccSynthetic}
		c.InnerClasses = append(c.InnerClasses, e)
		g.annotateMeta(c, kmeta.WriteSynthetic())
		g.shared.classes[name] = c
		g.shared.later = append(g.shared.later, name)
		return
	}

	// equals compares the values of the annotation's methods, on both
	// sides, so that an instance equals the JVM's of the same annotation.
	g.code = c.NewMethod(cf.AccPublic|cf.AccFinal, "equals", "(Ljava/lang/Object;)Z")
	c.LastMethod().NameParams(paramNamed("other")...)
	g.code.AllocLocal(self)
	g.code.AllocLocal("Ljava/lang/Object;")
	other := g.code.AllocLocal("L" + ann.Name + ";")
	isAnn := cf.NewLabel()
	g.code.Local(cf.ALOAD, 1)
	g.code.InstanceOf(ann.Name)
	g.code.Jump(cf.IFNE, isAnn)
	g.code.Iconst(0)
	g.code.Op(cf.IRETURN)
	g.code.Place(isAnn)
	g.code.Local(cf.ALOAD, 1)
	g.code.Checkcast(ann.Name)
	g.code.Local(cf.ASTORE, other)
	for _, p := range members {
		next := cf.NewLabel()
		g.code.Local(cf.ALOAD, 0)
		g.code.Checkcast(ann.Name)
		g.code.InvokeInterface(ann.Name, p.Name, "()"+jvm(p))
		g.code.Local(cf.ALOAD, other)
		g.code.InvokeInterface(ann.Name, p.Name, "()"+jvm(p))
		if t := types.Repr(p.Type); t.IsArray() {
			g.code.Invoke(cf.INVOKESTATIC, "java/util/Arrays", "equals", "("+arraysParam(t)+arraysParam(t)+")Z")
			g.code.Jump(cf.IFNE, next)
		} else {
			g.jumpIfEqual(p.Type, next)
		}
		g.code.Iconst(0)
		g.code.Op(cf.IRETURN)
		g.code.Place(next)
	}
	g.code.Iconst(1)
	g.code.Op(cf.IRETURN)
	g.check()

	// hashCode sums (127 * name.hashCode()) ^ the value's hash code.
	g.code = c.NewMethod(cf.AccPublic|cf.AccFinal, "hashCode", "()I")
	g.code.AllocLocal(self)
	g.code.Iconst(0)
	for _, p := range members {
		g.code.Iconst(127 * javaHash(p.Name))
		g.hashOf(func() { field(p) }, p.Type)
		g.code.Op(cf.IXOR)
		g.code.Op(cf.IADD)
	}
	g.code.Op(cf.IRETURN)
	g.check()

	// toString: @a.b.A(x=1, y=[2, 3])
	g.code = c.NewMethod(cf.AccPublic|cf.AccFinal, "toString", "()Ljava/lang/String;")
	g.code.AllocLocal(self)
	qualified := strings.NewReplacer("/", ".", "$", ".").Replace(ann.Name)
	if ann.KotlinName != "" {
		qualified = strings.NewReplacer("/", ".").Replace(ann.KotlinName)
	}
	var items []concatItem
	for i, p := range members {
		sep := ", "
		if i == 0 {
			sep = "@" + qualified + "("
		}
		items = append(items, constItem(sep+p.Name+"="))
		switch t := p.Type; {
		case types.Unboxed(t):
			items = append(items, valueItem(t, func() { field(p) })) // its toString-impl
		case t.IsArray():
			items = append(items, valueItem(types.StringType, func() {
				field(p)
				g.code.Invoke(cf.INVOKESTATIC, "java/util/Arrays", "toString", "("+arraysParam(t)+")Ljava/lang/String;")
			}))
		default:
			items = append(items, valueItem(t, func() { field(p) }))
		}
	}
	if len(params) == 0 {
		items = append(items, constItem("@"+qualified+"("))
	}
	items = append(items, constItem(")"))
	g.concat(foldConcat(items), false)
	g.code.Op(cf.ARETURN)
	g.check()

	g.code = c.NewMethod(cf.AccPublic|cf.AccFinal|cf.AccSynthetic, "annotationType", "()Ljava/lang/Class;")
	g.code.AllocLocal(self)
	g.code.LdcClass(ann.Name)
	g.code.Op(cf.ARETURN)
	g.check()

	e := cf.InnerClassEntry{Inner: name, Access: cf.AccPublic | cf.AccStatic | cf.AccFinal}
	c.InnerClasses = append(c.InnerClasses, e)
	c.Enclosing = &cf.EnclosingMethod{Class: outer}
	g.annotateMeta(c, kmeta.WriteSynthetic())
	g.shared.classes[name] = c
	g.shared.later = append(g.shared.later, name)
}

// elementValue pushes v, the AnnotationDefault of a class-path
// annotation's parameter of type t, as a value of t: a class as a
// KClass, and an annotation as an instance of its class, whose impl is a
// class in outer.
func (g *gen) elementValue(v cf.ElementValue, t types.Type, outer string, line int) {
	switch v.Tag {
	case 'B', 'C', 'I', 'S', 'Z', 'J', 'F', 'D', 's':
		g.pushConst(v.Const, t)
	case 'e':
		g.code.FieldInsn(cf.GETSTATIC, className(v.Enum[0]), v.Enum[1], v.Enum[0])
	case 'c':
		switch d := v.Class; {
		case d == "V":
			g.code.LdcClass("kotlin/Unit") // Java's void.class, as kotlinc reads it
		case len(d) == 1:
			g.code.FieldInsn(cf.GETSTATIC, boxClass(types.DescKind(d[0])), "TYPE", "Ljava/lang/Class;")
		default:
			g.code.LdcClass(className(d))
		}
		g.code.Invoke(cf.INVOKESTATIC, "kotlin/jvm/internal/Reflection", "getOrCreateKotlinClass",
			"(Ljava/lang/Class;)Lkotlin/reflect/KClass;")
	case '@':
		cls := t.C
		cls.Ensure()
		params, _ := g.elements.Params(cls)
		impl := g.annotationImplIn(cls, params, g.elements, outer, line)
		g.code.New(impl)
		g.code.Op(cf.DUP)
		for _, p := range params {
			g.elementValue(*g.elements.Value(v.Ann, cls, p.Name), p.Type, outer, line)
		}
		g.code.Invoke(cf.INVOKESPECIAL, impl, "<init>", methodDesc(params, types.UnitType))
	case '[':
		elem := types.VarargElem(t)
		d := desc(t)
		g.code.Iconst(int32(len(v.Elems)))
		g.newArray(d)
		for i, e := range v.Elems {
			g.code.Op(cf.DUP)
			g.code.Iconst(int32(i))
			g.elementValue(e, elem, outer, line)
			g.elemStore(d)
		}
	}
}

// javaClasses converts a value of an annotation's parameter type t on
// the stack to the type the annotation's method returns: a KClass to its
// Class, and an array of KClasses to an array of Classes.
func (g *gen) javaClasses(t types.Type) {
	switch d := desc(t); d {
	case "Lkotlin/reflect/KClass;":
		g.code.Invoke(cf.INVOKESTATIC, "kotlin/jvm/JvmClassMappingKt", "getJavaClass", "(Lkotlin/reflect/KClass;)Ljava/lang/Class;")
	case "[Lkotlin/reflect/KClass;":
		// for (i in src.indices) dst[i] = src[i].java
		src := g.code.AllocLocal(d)
		dst := g.code.AllocLocal("[Ljava/lang/Class;")
		i := g.code.AllocLocal("I")
		g.code.Local(cf.ASTORE, src)
		spilled, _ := g.spillStack()
		g.code.Local(cf.ALOAD, src)
		g.code.Op(cf.ARRAYLENGTH)
		g.code.ANewArray("java/lang/Class")
		g.code.Local(cf.ASTORE, dst)
		g.code.Iconst(0)
		g.code.Local(cf.ISTORE, i)
		loop, end := cf.NewLabel(), cf.NewLabel()
		g.code.Place(loop)
		g.code.Local(cf.ILOAD, i)
		g.code.Local(cf.ALOAD, src)
		g.code.Op(cf.ARRAYLENGTH)
		g.code.Jump(cf.IF_ICMPGE, end)
		g.code.Local(cf.ALOAD, dst)
		g.code.Local(cf.ILOAD, i)
		g.code.Local(cf.ALOAD, src)
		g.code.Local(cf.ILOAD, i)
		g.code.Op(cf.AALOAD)
		g.code.Invoke(cf.INVOKESTATIC, "kotlin/jvm/JvmClassMappingKt", "getJavaClass", "(Lkotlin/reflect/KClass;)Ljava/lang/Class;")
		g.code.Op(cf.AASTORE)
		g.code.Iinc(i, 1)
		g.code.Jump(cf.GOTO, loop)
		g.code.Place(end)
		g.unspill(spilled, "V")
		g.code.Local(cf.ALOAD, dst)
	}
}

// hasDefault reports whether one of params declares a default value.
func hasDefault(params []*types.VarSym) bool {
	for _, p := range params {
		if p.Default {
			return true
		}
	}
	return false
}
