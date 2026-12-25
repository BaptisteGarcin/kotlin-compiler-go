package check

import (
	"slices"

	"github.com/barteo/kotlin-compiler-go/internal/syntax"
	"github.com/barteo/kotlin-compiler-go/internal/types"
)

// checkProp checks a property's initializer or getter, unless inference
// already has.
func (c *Checker) checkProp(d *syntax.PropDecl, cls *types.ClassSym) {
	c.checkBackingField(d, cls)
	if d.Init != nil && !c.done[d] {
		c.checkPropInit(d, cls)
	}
	c.constInit(d)
	if d.Getter != nil && !c.done[d.Getter] && hasBody(d.Getter) {
		c.checkFun(d.Getter, cls)
	}
	if d.Setter != nil && d.Setter.Sym != nil && hasBody(d.Setter) { // nil: an extension property's without a getter
		c.checkFun(d.Setter, cls)
	}
	c.inlineAccessorChecks(d, cls)
}

// hasBody reports whether a function or an accessor has a body: an
// abstract extension property's accessors don't.
func hasBody(d *syntax.FunDecl) bool { return d.Body != nil || d.ExprBody != nil }

// initReported records that property v was reported as needing an
// initializer where it is declared, which the constructor's code assigning
// it doesn't change: its definite assignment isn't reported again.
func (c *Checker) initReported(v *types.VarSym) {
	if c.mustInit == nil {
		c.mustInit = map[*types.VarSym]bool{}
	}
	c.mustInit[v] = true
}

// lateinitChecks reports the uses of lateinit that Kotlin forbids, on a
// property or a local var (local). t is the type, or Invalid if it isn't
// known yet: see lateinitType.
func (c *Checker) lateinitChecks(p syntax.Pos, mutable, init, accessors, local bool, t types.Type) {
	switch {
	case !mutable:
		c.errorf(p, "INAPPLICABLE_LATEINIT_MODIFIER", "'lateinit' modifier is allowed only on mutable properties")
	case init:
		c.errorf(p, "INAPPLICABLE_LATEINIT_MODIFIER", "'lateinit' modifier is not allowed on properties with an initializer")
	case accessors:
		c.errorf(p, "INAPPLICABLE_LATEINIT_MODIFIER", "'lateinit' modifier is not allowed on properties with a custom getter or setter, or delegated ones")
	default:
		c.lateinitType(p, t, local)
	}
}

// lateinitType checks the type of a lateinit property, or a local var if
// local: neither nullable nor primitive, nor a type parameter that can be
// nullable, nor a value class's, as kotlinc's
// FirInapplicableLateinitChecker words them. A value class is told by its
// modifier, as its underlying value may not be resolved yet.
func (c *Checker) lateinitType(p syntax.Pos, t types.Type, local bool) {
	what := "properties"
	if local {
		what = "local variables"
	}
	switch {
	case t.K == types.Invalid:
	case types.MayBeNull(t):
		c.errorf(p, "INAPPLICABLE_LATEINIT_MODIFIER", "'lateinit' modifier is not allowed on properties of nullable types")
	case t.IsPrimitive():
		c.errorf(p, "INAPPLICABLE_LATEINIT_MODIFIER", "'lateinit' modifier is not allowed on %s of primitive types", what)
	case isUnsigned(t):
		c.errorf(p, "INAPPLICABLE_LATEINIT_MODIFIER", "'lateinit' modifier is not allowed on %s of unsigned types", what)
	case t.K == types.Class && t.C.Value:
		c.errorf(p, "INAPPLICABLE_LATEINIT_MODIFIER", "'lateinit' modifier is not allowed on %s of inline class types", what)
	}
}

// usesField reports whether a property's accessor reads or assigns its
// backing field, field. Like Kotlin, it goes by the name.
func usesField(a *syntax.FunDecl) bool {
	if a == nil {
		return false
	}
	if fieldShadowedByParam(a) {
		return false
	}
	found := false
	var f func(n any) bool
	f = func(n any) bool {
		switch n := n.(type) {
		case *syntax.Ident:
			if n.Name == "field" {
				found = true
			}
		case *syntax.Block:
			fieldInBlock(n, f)
			return false
		case *syntax.ObjectExpr:
			// An object literal's code sees the accessor's field, but its
			// properties' accessors have their own.
			for _, st := range n.Decl.Supers {
				if st.Call != nil {
					syntax.Inspect(st.Call, f)
				}
				syntax.Inspect(st.Delegate, f)
			}
			for _, m := range n.Decl.Members {
				switch m := m.(type) {
				case *syntax.PropDecl:
					syntax.Inspect(m.Init, f)
				case *syntax.FunDecl:
					syntax.Inspect(m.Body, f)
					syntax.Inspect(m.ExprBody, f)
				case *syntax.InitBlock:
					syntax.Inspect(m.Body, f)
				}
			}
		}
		return !found
	}
	if a.Body != nil {
		syntax.Inspect(a.Body, f)
	}
	if a.ExprBody != nil {
		syntax.Inspect(a.ExprBody, f)
	}
	return found
}

// noField reports whether field is unresolved in accessor d of property p,
// as in K2: p has context parameters, which rule out a field, or d is the
// getter p's type comes from, as p has neither a written type nor an
// initializer.
func noField(p *types.VarSym, d *syntax.FunDecl) bool {
	pd, ok := p.Decl.(*syntax.PropDecl)
	return ok && (len(pd.Contexts) > 0 || pd.Getter == d && pd.Type == nil && pd.Init == nil)
}

// getterRetType checks the return type written on property d's getter,
// get(): T, which must be the property's type, once that is known. One
// that isn't is kotlinc's WRONG_GETTER_RETURN_TYPE, and the getter's body
// is then checked with the type written.
func (c *Checker) getterRetType(d *syntax.PropDecl) {
	g := d.Getter
	if g.Ret == nil || g.Ret == d.Type || d.Field != nil || g.Sym == nil {
		return
	}
	t := c.resolveType(g.Ret)
	pt := d.Sym.Type
	if t.K == types.Invalid || pt.K == types.Invalid || t == pt || t.HasVars() || pt.HasVars() || c.subtype(t, pt) && c.subtype(pt, t) {
		return // the same type, or a platform type's other nullability
	}
	c.errorf(g.Ret.P, "WRONG_GETTER_RETURN_TYPE", "getter return type must be equal to the type of the property, i.e. '%s'", d.Sym.Type)
	g.Sym.Ret = t
}

// setterParamType checks the type written on a setter's parameter, set(v:
// T), which must be the property's.
func (c *Checker) setterParamType(d *syntax.PropDecl) {
	p := d.Setter.Params[0]
	if p.Vararg && p.Sym != nil && d.Sym != nil {
		// set(vararg value), reported: an array in the setter's body,
		// as in kotlinc.
		v := *p.Sym
		v.Type = types.VarargArray(d.Sym.Type)
		p.Sym = &v
	}
	if p.Type == nil || d.Field != nil {
		return
	}
	if t := c.resolveType(p.Type); t.K != types.Invalid && t != d.Sym.Type {
		c.errorf(p.P, "WRONG_SETTER_PARAMETER_TYPE", "setter parameter type must be equal to the type of the property, i.e. '%s'", d.Sym.Type)
		if p.Sym != nil {
			// In the setter's body, the parameter is of the type
			// written, as in kotlinc: field = value is a mismatch. Its
			// callers still pass the property's type.
			v := *p.Sym
			v.Type = t
			p.Sym = &v
		}
	}
}

// ctorScope makes primary constructor parameters visible, as they are in
// the superclass's constructor call and the delegates of delegated
// interfaces.
func (c *Checker) ctorScope(cls *types.ClassSym) *scope {
	s := &scope{}
	for _, p := range cls.CtorParams {
		s.declare(p)
	}
	return s
}

// inlinePropAccessor reports whether d is an accessor of an inline property,
// or an accessor marked inline.
func inlinePropAccessor(d *syntax.FunDecl) bool {
	if d.AccessorOf == nil {
		return false
	}
	pd, ok := d.AccessorOf.Decl.(*syntax.PropDecl)
	if !ok {
		return false
	}
	return pd.Inline || d == pd.Getter && pd.InlineGetter || d == pd.Setter && pd.InlineSetter
}

// initScope makes the primary constructor parameters visible in property
// initializers and init blocks, but for those that declare a property:
// there, as kotlinc resolves it, the name is the property's, which reads
// the property's current value, through an overriding getter if there is
// one, and takes no smart cast unless the property is stable.
func (c *Checker) initScope(cls *types.ClassSym) *scope {
	s := &scope{}
	props := map[*types.VarSym]bool{}
	if cd, ok := cls.Decl.(*syntax.ClassDecl); ok {
		for _, cp := range cd.CtorParams {
			if cp.IsProp {
				props[cp.Sym] = true
			}
		}
	}
	for _, p := range cls.CtorParams {
		if !props[p] {
			s.declare(p)
		}
	}
	return s
}

// mainArgs reports whether a function's only parameter is an
// Array<String>, as main's args.
func mainArgs(sym *types.FunSym) bool {
	if len(sym.Params) != 1 {
		return false
	}
	d, ok := types.Desc(sym.Params[0].Type)
	return ok && d == "[Ljava/lang/String;" && !sym.Params[0].Type.N
}

func (c *Checker) checkFun(d *syntax.FunDecl, cls *types.ClassSym) {
	defer c.assignFun(d)
	c.pluginSerializer(d)
	c.parcelBody(d, cls)
	if d.Inline {
		defer c.inlineBodyChecks(d, cls)
	} else if inlinePropAccessor(d) {
		// An inline property's accessor: its parameter, a setter's
		// value, is an inline parameter.
		defer c.inlineUsage(d)
	}
	sym := d.Sym
	s := &scope{}
	if p := d.AccessorOf; p != nil && p.HasField() && !noField(p, d) {
		// An accessor's field is its property's backing field, of the
		// type an explicit one, reported, is written with.
		t := p.Type
		if p.FieldT != nil {
			t = *p.FieldT
		}
		s.declare(&types.VarSym{Name: "field", Kind: types.BackingField, Type: t, Mutable: p.Mutable, Prop: p, Resolved: true})
	}
	declareNamedContexts(s, d)
	for i, p := range sym.Params {
		if d.Property != "" && i < len(d.Params) && d.Params[i].Sym != nil {
			p = d.Params[i].Sym // a setter's, of the type written (setterParamType)
		}
		s.declare(p)
	}
	if b, ok := c.equalsBodyBound(d, cls); ok {
		// The parameter of an equals with an equality bound is of the
		// bound in its body.
		p := sym.Params[0]
		if t := c.narrowedTo(p.Type, b, false); t != p.Type {
			s.narrows = append(s.narrows, narrow{sym: p, t: t})
		}
		if b.K == types.Class {
			d.EqualsBound = &b
		}
	}
	c.state = state{scope: s, cls: cls, this: newThis(cls), fn: sym, retType: sym.Ret, retAllowed: true, tparams: funTypeParams(sym, cls),
		recvs: extRecvs(d), ctxs: funContexts(d), plugin: d.Plugin, inInlineFun: d.Inline || inlineAccessorDecl(d) || c.anon[cls] != nil && c.anon[cls].inInline}
	if k := blockFunOwner(d); k != nil {
		defer c.enterStatic(k, sym.TypeParams)()
	} else if k := companionExtFunOwner(d); k != nil {
		defer c.enterCompanionExt(k, sym.TypeParams)()
	}
	c.inAnon(cls)
	if sym.Suspend {
		d.Continuation = c.anonName()
	}
	if sym.Composable {
		defer c.composeFunFlow(d)
	}
	deferred := c.deferred
	defer func() {
		if c.deferred != deferred {
			c.funAssignment(d) // only deferred locals are tracked
		}
	}()
	if sym.Suspend && cls == nil && d.Name == "main" && d.Recv == nil && (len(d.Params) == 0 || mainArgs(sym)) {
		defer func() { d.Entry = c.anonName() }()
	}
	if d.Tailrec {
		defer c.tailCalls(d)
	}
	if d.Body != nil {
		c.checkContractStmts(d.Body)
		t := c.block(d.Body, noWant, false)
		if sym.Ret.K != types.Unit && (sym.Ret.K != types.Invalid || placeholderRet(d)) && t.K != types.Nothing {
			c.errorf(closing(d.Body), "NO_RETURN_IN_FUNCTION_WITH_BLOCK_BODY", "missing return statement in function '%s'", d.Name)
		}
		return
	}
	if sym.Resolved && sym.Ret.K == types.Unit && delegateSetter(d) {
		c.value(d.ExprBody, noWant) // whatever setValue returns
		return
	}
	if sym.Resolved {
		if implicitGetter(d) {
			// var x = 1 get() = ...: of the initializer's type, which
			// a return needs written all the same.
			c.retAllowed = false
			rets := []exprRet{}
			c.exprRets = &rets
			defer func() { c.checkExprReturns(rets, sym.Ret) }()
		}
		name := "RETURN_TYPE_MISMATCH"
		if delegateGetter(d) {
			name = "DELEGATE_SPECIAL_FUNCTION_RETURN_TYPE_MISMATCH"
		}
		c.assignableExpr(c.checkedValue(d.ExprBody, name, func() types.Type { return c.returnValue(d.ExprBody, sym.Ret) }), sym.Ret, d.ExprBody, syntax.StartPos(d.ExprBody), name)
		return
	}
	c.retAllowed = false // `return` needs an explicit return type
	rets := []exprRet{}
	c.exprRets = &rets
	t := c.safeUnit(d.ExprBody, types.ApproxFlexNothing(c.expr(c.standalone(d.ExprBody), noWant)))
	defer func() { c.checkExprReturns(rets, sym.Ret) }()
	if t.K == types.Range {
		c.errorf(d.ExprBody.Pos(), "", "ranges are only supported in 'for' loops and 'in' checks")
		t = types.InvalidType
	}
	c.ambiguousAnon(d, cls, t)
	if sym.Ret = c.approxIntersections(t); !keepsAnon(&d.Modifiers, cls) {
		sym.Ret = approx(sym.Ret)
	}
}

// unitGetter marks getter g of a property as kotlinc's: a Unit property's
// returns the kotlin.Unit object.
func unitGetter(g *types.FunSym) {
	if g.Ret.K == types.Unit {
		g.BoxedRet = true
	}
}

func (c *Checker) checkPropInit(d *syntax.PropDecl, cls *types.ClassSym) {
	c.state = state{scope: &scope{}, cls: cls, this: newThis(cls), init: cls != nil, declName: d.Name, plugin: d.Plugin}
	c.state.fileInit = cls == nil && blockPropOwner(d) == nil && d.CompanionRecv == nil && d.Recv == nil
	if k := blockPropOwner(d); k != nil {
		defer c.enterStatic(k, nil)()
	} else if d.CompanionRecv != nil && d.Sym != nil && d.Sym.CompanionRecv != nil {
		defer c.enterCompanionExt(d.Sym.CompanionRecv, nil)()
	} else if cls != nil {
		c.scope = c.initScope(cls)
		c.tparams = cls.TypeParams
	}
	c.inAnon(cls)
	if d.DelegateOf == nil && d.Recv == nil {
		// val <T> x = T::class: the initializer sees T (see resolveProp).
		for _, tp := range d.TypeParams {
			if tp.Sym != nil {
				c.tparams = append(slices.Clip(c.tparams), tp.Sym)
			}
		}
	}
	if p := d.DelegateOf; p != nil {
		// The delegate sees the property's own type parameters.
		for _, tp := range p.TypeParams {
			if tp.Sym != nil {
				c.tparams = append(slices.Clip(c.tparams), tp.Sym)
			}
		}
	}
	sym := d.Sym
	if d.DelegateOf == nil {
		c.jvmFunctionInit(d.Type, d.Init)
	}
	if sym.Resolved {
		c.markRecvParam(d.Init)
		prev := c.initExpr
		c.initExpr = d.Init
		v := c.value(d.Init, sym.Type)
		c.initExpr = prev
		n := len(c.errs)
		c.assignableExpr(v, sym.Type, d.Init, initMismatchPos(d.Init, d.EqP), "INITIALIZER_TYPE_MISMATCH")
		c.noInferInit(d.Init, n)
		return
	}
	var t types.Type
	provided := noWant
	inferred := false
	if d.DelegateOf != nil {
		c.markDelegateRef(d.Init)
	}
	n := len(c.errs)
	if d.DelegateOf != nil {
		defer c.recursiveRead(d.Init, n)
	}
	if want := c.delegateWant(d); want.K == types.Invalid && (delegateTyped(d.DelegateOf) || untypedDelegate(d.DelegateOf)) {
		inferred = true
		p := d.DelegateOf
		owner := types.NothingType.Nullable()
		if p.Ref != nil && p.Ref.Recv {
			owner = p.Sym.Owner.This()
		}
		pt := p.Sym.Type
		if p.Type == nil {
			pt = noWant
		}
		t, provided = c.inferDelegate(d.Init, pt, owner, c.delegateThis(p), p.Mutable)
	} else {
		t = types.ApproxFlexNothing(c.delegateValueOf(c.standalone(d.Init), want))
	}
	if p := d.DelegateOf; p != nil && p.Recv != nil && len(p.TypeParams) > 0 {
		c.delegateUsesTypeParam(d.Init, p, t)
	}
	if p := d.DelegateOf; p != nil && p.Ref != nil && t.K != types.Invalid {
		t = c.provideDelegate(d, p, t, provided, inferred)
	}
	c.ambiguousAnon(d, cls, t)
	if _, obj := d.Init.(*syntax.ObjectExpr); obj && d.DelegateOf != nil {
		// by object { operator fun getValue(...) }: its field, private,
		// has the object's own type, whose operators the accessors call,
		// as kotlinc's.
		sym.Type = t
	} else if sym.Type = c.approxIntersections(t); d.DelegateOf != nil && !keepsAnon(&d.Modifiers, cls) {
		sym.Type = approxTop(sym.Type)
	} else if !keepsAnon(&d.Modifiers, cls) {
		sym.Type = approx(sym.Type)
	}
	if d.Const && sym.Type.P {
		// A constant is never null: one of a Java constant has its type
		// without the platform nullability.
		sym.Type = sym.Type.NonNull()
	}
}

// closing returns the position of b's closing brace, where kotlinc reports
// what a block lacks at its end, or of b if it has none.
func closing(b *syntax.Block) syntax.Pos {
	if b.End.Line > 0 {
		return b.End
	}
	return b.P
}

// nothingLike reports whether t is Nothing, Nothing? or a type parameter
// bounded by one, which no array can hold elements of.
func nothingLike(t types.Type) bool {
	switch t.K {
	case types.Nothing, types.Null:
		return true
	case types.TypeParam:
		if tp := t.Param(); tp != nil {
			return slices.ContainsFunc(tp.Bounds, func(b types.Type) bool { return b.K == types.Nothing || b.K == types.Null })
		}
	}
	return false
}

// varargPos returns the position of p's vararg modifier, where kotlinc
// reports what is wrong with a vararg parameter, or of p.
func varargPos(p *syntax.Param) syntax.Pos {
	for _, m := range p.Mods {
		if m.Name == "vararg" {
			return m.P
		}
	}
	return p.P
}

// jvmStaticNonPublic is the message of JVM_STATIC_ON_NON_PUBLIC_MEMBER.
const jvmStaticNonPublic = "only public members in interface companion objects can be annotated with '@JvmStatic'"

// jvmStaticInInterfaceCompanion reports @JvmStatic on a property of an
// interface's companion object, or on its accessors, that isn't public,
// or whose setter isn't (JVM_STATIC_ON_NON_PUBLIC_MEMBER): an
// interface's static methods are public.
func (c *Checker) jvmStaticInInterfaceCompanion(d *syntax.PropDecl) {
	setter := d.Visibility
	if d.SetterVisP.Line != 0 {
		setter = d.SetterVis
	}
	if a := d.Find("", "JvmStatic"); a != nil && (d.Visibility != syntax.Public || d.Mutable && setter != syntax.Public) {
		c.errorf(a.P, "JVM_STATIC_ON_NON_PUBLIC_MEMBER", jvmStaticNonPublic)
	}
	if a := d.Find("get", "JvmStatic"); a != nil && d.Visibility != syntax.Public {
		c.errorf(a.P, "JVM_STATIC_ON_NON_PUBLIC_MEMBER", jvmStaticNonPublic)
	}
	if a := d.Find("set", "JvmStatic"); a != nil && d.Mutable && setter != syntax.Public {
		c.errorf(a.P, "JVM_STATIC_ON_NON_PUBLIC_MEMBER", jvmStaticNonPublic)
	}
}

// inlineAccessorDecl reports whether d is an inline property's accessor, or
// one declared inline: inline val p get() = ..., val p inline get() = ....
func inlineAccessorDecl(d *syntax.FunDecl) bool {
	if d.AccessorOf == nil {
		return false
	}
	pd, ok := d.AccessorOf.Decl.(*syntax.PropDecl)
	return ok && (pd.Inline || d.Name == "get" && pd.InlineGetter || d.Name == "set" && pd.InlineSetter)
}

// inlineAccessorBody reports whether the code is in an inline accessor's
// body (see inlineAccessorDecl).
func (c *Checker) inlineAccessorBody() bool {
	if c.fn == nil {
		return false
	}
	d, ok := c.fn.Decl.(*syntax.FunDecl)
	return ok && inlineAccessorDecl(d)
}

// abstractAccessor reports whether property d's getter, or setter if set,
// is written abstract, without a body.
func abstractAccessor(d *syntax.PropDecl, set bool) bool {
	for i, ms := range d.AccessorMods {
		if d.AccessorSets[i] != set {
			continue
		}
		for _, m := range ms {
			if m.Name == "abstract" {
				return true
			}
		}
	}
	return false
}
