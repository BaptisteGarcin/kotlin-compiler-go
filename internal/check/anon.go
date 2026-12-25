package check

import (
	"slices"
	"strconv"
	"strings"

	"github.com/barteo/kotlin-compiler-go/internal/syntax"
	"github.com/barteo/kotlin-compiler-go/internal/types"
)

// Object expressions.
//
// An object expression, object : A(x), I { ... }, is an instance of an
// anonymous class, which the checker declares and checks where it meets
// the expression, through the phases that the file's classes go through
// before. Its members' code is checked in a frame of its own on the
// lambda stack, as a local function's, so that the locals of the
// enclosing code that it uses are recorded as captures. The enclosing
// class's this is a capture too, a local that this@Outer and the outer
// class's members used without a receiver refer to; it and the enclosing
// lambdas' receivers are implicit receivers that come after the object's
// own members. The class's constructor takes the captures, and keeps them
// in fields, as kotlinc does.

// anonCtx is the code around an object expression, which its members'
// code sees.
type anonCtx struct {
	scope *scope
	// inInline is set on a local class declared in the body of an inline
	// function or accessor, whose members can't declare local functions
	// or classes either, as kotlinc reports them.
	inInline   bool
	lambdas    []*syntax.Lambda // ending with the object's frame
	lrets      []*lambdaResult
	recvs      []implicitRecv
	ctxs       []implicitRecv // the context parameters around: see context.go
	tparams    []*types.TypeParamSym
	localCalls *[]localCall
	staticCls  *types.ClassSym // the class whose static scope the code is in, outside a class
	outer      *types.VarSym   // the enclosing class's this, if in a class
	// initOf is the enclosing class, if the class is declared in its
	// constructor's code: its init blocks and property initializers.
	initOf *types.ClassSym
	// loopsOutside is set for a class declared in a loop, which break
	// and continue in its code can't leave.
	loopsOutside bool
	// outerSuspend is set for a class that a suspend function or lambda
	// encloses.
	outerSuspend bool
	// uninitParams are those of the default value the object expression
	// is in (see state.uninitParams), which its code can't use either.
	uninitParams []*syntax.Param
	// around is the state of the code the class is declared in: see
	// state.around.
	around *state
}

// inAnon makes the state of code in class cls, if it is an object
// expression's, see the code around the object.
func (c *Checker) inAnon(cls *types.ClassSym) {
	ctx := c.anon[cls]
	if ctx == nil {
		return
	}
	s := c.scope
	for s.parent != nil {
		s = s.parent
	}
	s.parent = ctx.scope
	n := len(ctx.lambdas)
	for t := c.scope; t != ctx.scope; t = t.parent {
		t.depth = n
	}
	c.lambdas, c.lrets = ctx.lambdas, ctx.lrets
	c.base, c.thisBase = n, n
	own := slices.Clone(c.recvs)
	for i := range own {
		// A member's extension receiver is the member's own parameter,
		// inside the object's frame.
		own[i].depth = max(own[i].depth, n)
	}
	c.recvs = append(ctx.recvs[:len(ctx.recvs):len(ctx.recvs)], own...)
	ownCtx := slices.Clone(c.ctxs)
	for i := range ownCtx {
		ownCtx[i].depth = max(ownCtx[i].depth, n)
		ownCtx[i].at += len(ctx.recvs) // nearer than the receivers around
	}
	c.ctxs = append(ctx.ctxs[:len(ctx.ctxs):len(ctx.ctxs)], ownCtx...)
	c.tparams = append(c.tparams[:len(c.tparams):len(c.tparams)], ctx.tparams...)
	c.localCalls = ctx.localCalls
	c.loopsOutside, c.outerSuspend = ctx.loopsOutside, ctx.outerSuspend
	c.uninitParams = append(slices.Clip(c.uninitParams), ctx.uninitParams...)
}

// ownProp reports whether the object expression, inner class or local
// class whose members are being checked has a property, its own or
// inherited, which comes before an outer receiver's.
func (c *Checker) ownProp(x *syntax.Ident) bool {
	if c.cls == nil {
		return false
	}
	this := &syntax.This{Class: true} // not a lambda's receiver
	this.P = x.P
	m := &syntax.Member{X: this, Name: x.Name}
	m.P = x.P
	n := len(c.errs)
	c.expr(m, noWant)
	ok := len(c.errs) == n
	c.errs = c.errs[:n]
	return ok
}

// objectExpr checks an object expression. Its type is its class's.
func (c *Checker) objectExpr(x *syntax.ObjectExpr) types.Type {
	d := x.Decl
	for _, m := range d.Members {
		if sc, ok := m.(*syntax.SecondaryCtor); ok {
			c.errorf(sc.P, "CONSTRUCTOR_IN_OBJECT", "constructors are not allowed for objects")
			return types.InvalidType
		}
	}
	if len(x.TypeParams) > 0 {
		// object<T : String> { }: kotlinc checks the bounds of the
		// parameters it doesn't allow, which the object's code doesn't see.
		saved := c.tparams
		c.tparams = slices.Concat(c.declareTypeParams(x.TypeParams, nil, false), saved)
		c.resolveBounds(x.TypeParams)
		c.tparams = saved
	}
	sym := c.anonClass(d, "object expression", func() string { return c.anonName() }, func(sym *types.ClassSym, _ *syntax.Lambda) {
		sym.Anonymous, sym.Final = true, true
		// It sees the type parameters around it, as an inner class sees
		// its outer class's: 1.self().calc() is an Int for a
		// <T> T.self() = object { fun calc(): T }.
		if tps := c.tparams; len(tps) > 0 {
			sym.TypeParams = append(sym.TypeParams[:len(sym.TypeParams):len(sym.TypeParams)], tps...)
			sym.OuterParams = len(tps)
		}
	})
	c.objectInitAssigns(d)
	return sym.This()
}

// localClass checks a class declared in a block, as an object
// expression's class with a name, which is in scope after its
// declaration, and in its own code, where its constructions are recorded
// too: a lambda in it that constructs it captures what it captures.
func (c *Checker) localClass(s *syntax.LocalClass) {
	d := s.Decl
	c.localAnnotationClass(d)
	c.localAnnotations(s.Annotations, classSite(d))
	d.StmtAnnotations = s.Annotations
	c.localHeaderAnnotations(d)
	depth := len(c.lambdas)
	scope := c.scope
	c.anonClass(d, "local class", func() string { return c.localName(d.Name) }, func(sym *types.ClassSym, frame *syntax.Lambda) {
		sym.Local = true
		c.localClassParams(sym)
		scope.classes = append(scope.classes, sym)
		if c.localClasses == nil {
			c.localClasses = map[*types.ClassSym]localClassFrame{}
		}
		c.localClasses[sym] = localClassFrame{frame, depth}
	})
	c.recursiveHeaderAnnotations(d)
	c.localClassConflicts(d, scope)
	// Its annotations are the statement's: classRules doesn't see them.
	if a := c.findAnnotation(s.Annotations, "", "JvmRecord", "kotlin/jvm/JvmRecord"); a != nil && recordSuper(d) == nil {
		c.jvmRecord(d, a)
	}
}

// localClassFrame is a local class's capture frame, and the depth of the
// lambdas its declaration is in.
type localClassFrame struct {
	frame *syntax.Lambda
	depth int
}

// localConstructed records a construction of local class cls, which
// passes what the class captures: the lambdas and local functions
// between the class's declaration and the call capture it too.
func (c *Checker) localConstructed(cls *types.ClassSym) {
	lf, ok := c.localClasses[cls]
	if !ok {
		return
	}
	chain := slices.Clone(c.lambdas[min(lf.depth, len(c.lambdas)):])
	c.addLocalCall(localCall{lf.frame, chain})
}

// anonClass checks the class of an object expression or of a local class,
// d, named by name, in the code it is in, and returns its symbol, which
// setup marks, with its capture frame, before the class is checked; or
// nil if kc doesn't support it. what and whats name the class in errors.
func (c *Checker) anonClass(d *syntax.ClassDecl, what string, name func() string, setup func(*types.ClassSym, *syntax.Lambda)) *types.ClassSym {
	// A class Kotlin doesn't allow here is reported, and checked as the
	// nested class it would be, as kotlinc checks it.
	c.localMembers(d, what, len(c.tparams) > 0)
	inInline := (c.fn != nil && c.fn.Decl != nil && syntax.SourceInline(c.fn) != nil || c.inInlineFun) && d.Local
	if inInline {
		// Reported, with its functions, as kotlinc does; its code is
		// still checked, which the error keeps from being generated.
		c.errorf(d.P, "NOT_YET_SUPPORTED_IN_INLINE", "local classes are not yet supported in inline functions")
		for _, m := range d.Members {
			if fd, ok := m.(*syntax.FunDecl); ok && !fd.Generated {
				c.errorf(fd.P, "NOT_YET_SUPPORTED_IN_INLINE", "local functions are not yet supported in inline functions")
			}
		}
	}
	if c.localCalls == nil {
		// Shared with the class's code, and kept after it, to propagate
		// what it captures to the lambdas in it that construct it.
		c.localCalls = new([]localCall)
	}
	saved, savedClasses, savedLookup := c.state, c.classes, c.lookupCls
	frame := &syntax.Lambda{}
	frame.P = d.P
	if c.classFrames == nil {
		c.classFrames = map[*syntax.Lambda]*syntax.ClassDecl{}
	}
	c.classFrames[frame] = d
	depth := len(c.lambdas)
	ctx := &anonCtx{scope: c.scope, lambdas: append(c.lambdas[:depth:depth], frame),
		lrets: append(c.lrets[:len(c.lrets):len(c.lrets)], &lambdaResult{}), tparams: c.tparams, localCalls: c.localCalls,
		loopsOutside: c.loopsOutside || len(c.loops) > 0, outerSuspend: c.inCoroutine(), inInline: inInline, uninitParams: c.uninitParams, around: &saved}
	if c.cls == nil {
		ctx.staticCls = c.staticCls
	}
	for _, r := range c.recvs {
		r.outer = true
		ctx.recvs = append(ctx.recvs, r)
	}
	ctx.ctxs = slices.Clone(c.ctxs)
	for i := range ctx.ctxs {
		ctx.ctxs[i].outer = true
	}
	var outer *types.VarSym
	if c.cls != nil {
		// The enclosing class's this: inside the receivers outside an
		// inner or anonymous enclosing class, which come first, and
		// outside the lambdas'.
		outer = &types.VarSym{Name: "this$0", Kind: types.Local, Type: c.cls.This()}
		ctx.outer = outer
		frame.Outer = outer
		if c.init {
			ctx.initOf = c.cls
		}
		name := c.cls.DisplayName()
		r := implicitRecv{sym: outer, label: name[strings.LastIndexByte(name, '.')+1:], depth: depth, outer: true, class: true}
		n := 0
		if cc := c.anon[c.cls]; cc != nil {
			n = min(len(cc.recvs), len(ctx.recvs))
		}
		ctx.recvs = slices.Insert(ctx.recvs, n, r)
		for i := range ctx.ctxs {
			if ctx.ctxs[i].at >= n {
				ctx.ctxs[i].at++
			}
		}
	}

	sym := c.declareClass(d, name(), c.cls)
	setup(sym, frame)
	c.enclosing(d)
	if c.anon == nil {
		c.anon = map[*types.ClassSym]*anonCtx{}
	}
	c.anon[sym] = ctx
	// The phases of the file's classes, for this one and its inner classes.
	c.classes = []*syntax.ClassDecl{d}
	for i := 0; i < len(c.classes); i++ {
		for _, m := range c.classes[i].Members {
			if m, ok := m.(*syntax.ClassDecl); ok {
				if m.Sym.Inner {
					c.localInner(m)
				} else {
					c.localNested(m)
				}
				c.classes = append(c.classes, m)
			}
		}
	}
	c.resolveSupertypes()
	for _, d := range c.classes {
		c.openLocal(d)
	}
	// The classes' type parameters' bounds, as resolveClassBounds
	// resolves the file's: x.toDouble() for a local class's T : Number.
	savedT, savedL, savedChecks := c.tparams, c.lookupCls, c.noBoundChecks
	c.noBoundChecks = true
	for _, d := range c.classes {
		c.tparams, c.lookupCls = slices.Concat(d.Sym.TypeParams, savedT), d.Sym
		c.resolveBounds(d.TypeParams)
	}
	c.tparams, c.lookupCls, c.noBoundChecks = savedT, savedL, savedChecks
	c.localClassAliases()
	// Cycles among the local classes, as findCycles finds the file's:
	// open inner class A : C() { inner class Inner }; inner class C : A.Inner().
	savedCyclic := c.cyclic
	c.cyclic = nil
	c.findCycles()
	c.checkSupers()
	c.cyclic = savedCyclic
	c.genericThrowable(sym, ctx, d.P)
	for _, d := range c.classes {
		c.lookupCls = d.Sym
		c.resolveClass(d)
	}
	c.lookupCls = nil
	if m := c.localMatcher(c.u.noArgMatch); m != nil {
		for _, d := range c.classes {
			c.noArgConstructor(m, d)
		}
	}
	c.inheritDefaults()
	c.delegations()
	c.defaultImpls()
	for _, d := range c.classes {
		for _, m := range d.Members {
			switch m := m.(type) {
			case *syntax.FunDecl:
				ensureFun(m.Sym)
			case *syntax.PropDecl:
				ensureVar(m.Sym)
			}
		}
	}
	c.boxedReturns()
	c.settleDelegated()
	// The serialization plugin's code, which needs the types.
	for _, d := range c.classes {
		c.lookupCls = d.Sym
		c.serialLocalBodies(d)
	}
	c.lookupCls = nil
	// Their annotations, which checkBodies resolves for the other classes.
	c.declAnnotations(d, nil)
	for _, d := range c.classes[1:] {
		c.declAnnotations(d, d.Sym.Outer)
	}
	for _, d := range c.classes {
		c.checkClass(d)
	}
	for _, d := range c.classes {
		c.classClashes(d) // as checkClashes does the file's classes'
	}
	c.state, c.classes, c.lookupCls = saved, savedClasses, savedLookup
	c.propagateCaptures()

	d.OuterThis = nil // an earlier check's, if this check doesn't capture it
	for _, v := range frame.Captures {
		if v == outer {
			d.OuterThis = outer
			c.captureThis() // the enclosing code's this
		}
	}
	d.Captures = frame.Captures
	c.serialLocalCaptures(d)
	c.file.Anon = append(c.file.Anon, d)
	return sym
}

// genericThrowable reports a local class or an object expression's class,
// sym, declared at p in code where type parameters are, ctx's, that
// extends Throwable: catch couldn't tell its instances apart by their
// type arguments.
func (c *Checker) genericThrowable(sym *types.ClassSym, ctx *anonCtx, p syntax.Pos) {
	if len(ctx.tparams) == 0 {
		return
	}
	if thr := c.u.ext.class("java/lang/Throwable"); thr != nil && sym.IsSubclassOf(thr) {
		c.errorf(p, "INNER_CLASS_OF_GENERIC_THROWABLE_SUBCLASS", "inner class of generic class extending 'Throwable' is prohibited")
	}
}

// localMembers reports whether the classes declared in d, a local class
// or an object expression's class (what), and in those, are inner
// classes, the only ones Kotlin allows there, or reports an error.
// generic is whether type parameters are in scope where d is.
func (c *Checker) localMembers(d *syntax.ClassDecl, what string, generic bool) bool {
	ok := true
	generic = generic || len(d.TypeParams) > 0
	for _, m := range d.Members {
		m, isCls := m.(*syntax.ClassDecl)
		if !isCls {
			continue
		}
		switch {
		case m.Generated && m.Companion || m.Synthetic:
			// The serialization plugin's companion and $serializer.
			continue
		case m.Companion && d.Inner:
			// A companion of an inner class in it, which the modifier
			// checks report (NESTED_CLASS_NOT_ALLOWED_IN_LOCAL_ERROR).
		case m.Companion:
			c.errorf(m.P, "WRONG_MODIFIER_CONTAINING_DECLARATION", "modifier 'companion' is not applicable inside '%s'", what)
		case m.Object:
			c.errorf(m.P, "LOCAL_OBJECT_NOT_ALLOWED", "named object '%s' cannot be local. Try to use an anonymous object instead", m.Name)
		case m.Enum:
			c.errorf(m.P, "WRONG_MODIFIER_TARGET", "modifier 'enum' is not applicable to 'local class'")
			if generic && len(m.TypeParams) == 0 {
				// It captures them, as K2 sees it.
				c.errorf(m.P, "TYPE_PARAMETERS_IN_ENUM", "enum class cannot have type parameters")
			}
		case m.Interface:
			c.errorf(m.P, "NESTED_CLASS_NOT_ALLOWED", "'Interface' is prohibited here")
		case !m.Inner:
			c.errorf(m.P, "NESTED_CLASS_NOT_ALLOWED", "'Class' is prohibited here")
			// As K2, which sees an annotation class in a local class as
			// local too.
			c.localAnnotationClass(m)
		default:
			ok = c.localMembers(m, what, generic) && ok
			continue
		}
		ok = false
	}
	return ok
}

// localInner makes the code of inner class d, of a local class or an
// object expression's class, or of an inner class of one, see the code
// around that class as the outer class's code does. What the class
// captures for d's code d reads from it, through this$0, as kotlinc's
// does. The outer class's own receivers are this$0's fields.
func (c *Checker) localInner(d *syntax.ClassDecl) {
	outer := d.Sym.Outer
	oc := c.anon[outer]
	depth := len(oc.lambdas)
	ctx := &anonCtx{scope: oc.scope, lambdas: oc.lambdas, lrets: oc.lrets, tparams: oc.tparams, localCalls: oc.localCalls, loopsOutside: oc.loopsOutside, outerSuspend: oc.outerSuspend}
	for _, r := range oc.recvs {
		if r.depth >= depth {
			v := &types.VarSym{Name: r.sym.Name, Kind: types.Local, Type: r.sym.Type, OuterOf: d.OuterThis, OuterCls: outer}
			r = implicitRecv{sym: v, label: r.label, depth: depth, outer: true, class: r.class}
		}
		ctx.recvs = append(ctx.recvs, r)
	}
	own := c.anon[d.Sym].recvs
	this := own[len(own)-1]
	this.depth = depth
	ctx.recvs = append(ctx.recvs, this)
	c.anon[d.Sym] = ctx
}

// localNested makes the code of class d, a class Kotlin doesn't allow in
// a local class or an object expression's class, and that is reported,
// see the code around that class without its receivers, as kotlinc
// checks it: class C { class D { fun c(): C = C() } } in a function.
func (c *Checker) localNested(d *syntax.ClassDecl) {
	oc := c.anon[d.Sym.Outer]
	c.anon[d.Sym] = &anonCtx{scope: oc.scope, lambdas: oc.lambdas, lrets: oc.lrets, tparams: oc.tparams, localCalls: oc.localCalls, loopsOutside: oc.loopsOutside, outerSuspend: oc.outerSuspend}
}

// enclosing records the class and the function that d, the class of an
// object expression or a local class, is declared in.
func (c *Checker) enclosing(d *syntax.ClassDecl) {
	defer c.leaveHeader()()
	d.EnclosingCls, d.EnclosingFun, d.InlineFun = c.file.Class(), c.fn, nil
	if c.fn != nil {
		if fd, ok := c.fn.Decl.(*syntax.FunDecl); ok && fd.Inline {
			d.InlineFun = c.fn
		}
	}
	if c.cls == nil {
		return
	}
	d.EnclosingCls = c.cls.Name
	if od, ok := c.cls.Decl.(*syntax.ClassDecl); ok && c.fn == nil && c.state.init && !c.cls.Object && od.Ctor != nil {
		d.EnclosingInit = od
	}
	o := c.cls
	for o.Inner && !o.Anonymous && o.Outer != nil {
		o = o.Outer
	}
	if od, ok := o.Decl.(*syntax.ClassDecl); ok && o.Anonymous && d.InlineFun == nil {
		d.InlineFun = od.InlineFun
	}
}

// leaveHeader makes the state, in the arguments of a superclass's
// constructor or in a delegate, that of the code kotlinc sees those in
// (see state.around), until the function it returns is called.
func (c *Checker) leaveHeader() func() {
	saved := c.state
	for c.around != nil && c.fnName == "" && c.lambdaClass == "" {
		c.state = *c.around
	}
	return func() { c.state = saved }
}

// localName names a local class as kotlinc does: after the class or the
// facade, and the function, it is in.
func (c *Checker) localName(simple string) string {
	defer c.leaveHeader()()
	name := c.outerName()
	if c.lambdaClass != "" {
		name = c.lambdaClass
	} else if fn := c.fnPart(); fn != "" {
		name += "$" + fn
	}
	return name + "$" + simple
}

// outerName returns the class that local and anonymous classes are named
// after: the class the code is in, a constructor's default values', or
// the file's facade.
func (c *Checker) outerName() string {
	switch {
	case c.cls != nil:
		return c.cls.Name
	case c.defaultsOf != nil && c.defaultsOf.Name == "<init>" && c.defaultsOf.Owner != nil:
		return c.defaultsOf.Owner.Name
	}
	return c.file.Class()
}

// fnPart returns the name of the function that the code is in, as
// kotlinc names local and anonymous classes after it: a local function's
// after the functions it is in, an accessor's its property's, and a
// default value's its function's.
func (c *Checker) fnPart() string {
	switch {
	case c.fnName != "":
		return c.fnName
	case c.fn != nil && c.fn.Name != "" && !strings.HasPrefix(c.fn.Name, "<"):
		if d, ok := c.fn.Decl.(*syntax.FunDecl); ok && d.Property != "" {
			return d.Property
		}
		return c.fn.Name
	case c.fn == nil && c.defaultsOf != nil && !strings.HasPrefix(c.defaultsOf.Name, "<"):
		return c.defaultsOf.Name
	}
	return ""
}

// anonName names an object expression's class as kotlinc does: after the
// class or the facade, the function, and the variable or property, it is
// in, and numbered from 1.
func (c *Checker) anonName() string {
	defer c.leaveHeader()()
	name := c.outerName()
	if c.lambdaClass != "" {
		// In a suspend lambda, after its class.
		name = c.lambdaClass
	} else if fn := c.fnPart(); fn != "" {
		name += "$" + fn
	}
	if c.declName != "" {
		name += "$" + c.declName
	}
	if c.anonCount == nil {
		c.anonCount = map[string]int{}
	}
	base := name
	c.anonCount[base]++
	name += "$" + strconv.Itoa(c.anonCount[base])
	if c.file.Named == nil {
		c.file.Named = map[string]bool{}
	}
	c.file.Named[name] = true
	return name
}

// approx returns the type that a declaration whose value is an object
// expression, or an instance of a local class, has: its supertype, or
// Any, as Kotlin approximates them for declarations visible outside, in
// type arguments too: Inv<Any> for Inv(object { }).
func approx(t types.Type) types.Type {
	if n := t.NonNull(); n.K != types.Class || !localClass(n.C) {
		return mapTypeArgs(t, approx)
	}
	return approxTop(t)
}

// approxTop returns t approximated as approx does, but not in its type
// arguments: the type of a property's delegate, Lazy<anonymous> for
// by lazy { object { } }, whose value the property's type is.
//
// As K2's (ApproximateLocalTypesInPublicDeclarations), it is the first
// of its supertypes, breadth first, that isn't local, but Any: Base for
// run { class L : Base(); L() }, whose type the code outside can't name.
func approxTop(t types.Type) types.Type {
	n := t.NonNull()
	if n.K != types.Class || !localClass(n.C) {
		return t
	}
	a := types.AnyType
	seen := map[*types.ClassSym]bool{}
	for queue := []types.Type{n}; len(queue) > 0; queue = queue[1:] {
		u := queue[0]
		if seen[u.C] {
			continue
		}
		seen[u.C] = true
		if !localClass(u.C) {
			a = u
			break
		}
		for _, st := range u.C.Supers {
			// In terms of the type arguments for the type parameters it
			// sees, but Any: ReadOnlyProperty<Any, Wrapper<Boolean>> for
			// wrapper(true)'s object : ReadOnlyProperty<Any, Wrapper<T>>.
			if st = classSubst(u).Apply(st); st.K == types.Class {
				queue = append(queue, st)
			}
		}
	}
	switch {
	case t.P:
		// A platform type stays one, I! of J.flexibleId(object : I {}),
		// as K2 approximates the flexible type's bounds.
		a = a.Nullable().Platform()
	case types.MayBeNull(t):
		a = a.Nullable()
	}
	return a
}

// keepsAnon reports whether a declaration with modifiers m, in class cls
// or at the top level if it is nil, has an object expression's own type,
// as in Kotlin, where only the code that sees it uses it: a private one
// that isn't inline, or one of a local class or an object expression, or
// of a class nested in one.
func keepsAnon(m *syntax.Modifiers, cls *types.ClassSym) bool {
	return m.Visibility == syntax.Private && !m.Inline || cls != nil && localClass(cls)
}

// getterKeepsAnon makes the getter of property d, whose type is the
// getter's, keep an object expression's type where d does, as a
// delegated property's that is private: privateObj.x for a private val
// privateObj by MyDelegate { object { val x = 42 } }. It returns the
// function that undoes it, once the getter's type is inferred.
func getterKeepsAnon(d *syntax.PropDecl, cls *types.ClassSym) func() {
	g := d.Getter
	if g.Visibility != syntax.Public || !keepsAnon(&d.Modifiers, cls) || keepsAnon(&g.Modifiers, cls) {
		return func() {}
	}
	g.Visibility = d.Visibility
	return func() { g.Visibility = syntax.Public }
}
