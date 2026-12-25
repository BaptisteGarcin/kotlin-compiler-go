package check

import (
	"slices"
	"strings"

	"github.com/barteo/kotlin-compiler-go/internal/syntax"
	"github.com/barteo/kotlin-compiler-go/internal/types"
)

// receiver checks the receiver of a member access or member call.
func (c *Checker) receiver(x syntax.Expr, safe bool, name string, p syntax.Pos) (types.Type, bool) {
	t := c.value(x, noWant)
	if t.K == types.Invalid {
		return t, false
	}
	if types.MayBeNull(t) && !t.P && !safe {
		c.errorf(p, "UNSAFE_CALL", "only safe (?.) or non-null asserted (!!.) calls are allowed on a nullable receiver of type %s", t)
		return types.InvalidType, false
	}
	return t.NonNull(), true
}

// safeInvoke checks x?.f(args), for a property f of function type, with x
// checked: x?.let { r -> r.f(args) }, which evaluates the arguments only
// if x isn't null.
func (c *Checker) safeInvoke(x *syntax.Call, fn *syntax.Member, want types.Type, sink *system) types.Type {
	r := &syntax.Ident{Name: "$receiver"}
	r.P = fn.X.Pos()
	m := &syntax.Member{X: r, Name: fn.Name}
	m.P = fn.P
	inner := &syntax.Call{Fun: m, Args: x.Args, Names: x.Names}
	inner.P = x.P
	lam := &syntax.Lambda{Arrow: true, Params: []*syntax.LambdaParam{{P: r.P, Name: r.Name}},
		Body: &syntax.Block{P: x.P, Stmts: []syntax.Stmt{&syntax.ExprStmt{X: inner}}}}
	lam.P = x.P
	let := &syntax.Member{X: checked(fn.X, fn.X.Type()), Name: "let", Safe: true}
	let.P = fn.P
	x.Fun, x.Args, x.Names = let, []syntax.Expr{lam}, nil
	return c.call(x, want, sink)
}

// builtinBound returns x as the bound of its type t, and the bound, if t
// is a type parameter bounded by a built-in type or a value class, whose
// members and operators x has: x + 1 for T : Int, and the unboxed value
// that a value class's methods take. Otherwise it returns x and t.
func builtinBound(x syntax.Expr, t types.Type) (syntax.Expr, types.Type) {
	if t.K != types.TypeParam {
		return x, t
	}
	b := t.Param().Bound().NonNull()
	for b.K == types.TypeParam {
		// T : X, X : Char.
		b = b.Param().Bound().NonNull()
	}
	if !b.IsPrimitive() && b.K != types.String && !types.IsValue(b) {
		return x, t
	}
	if types.MayBeNull(t) {
		b = b.Nullable()
	}
	return checked(x, b), b
}

// opBound returns operand x of an operator named name as the component
// of its intersection type t that has the operator, and that component:
// the one built-in type whose built-in operators have it, or the
// component intersectionView gives. x..2 of an Int & String x, after a
// mismatched x = "a" of an x: Int?, is Int's rangeTo, as in K2, not the
// generic Comparable one. Otherwise it returns x and t.
func (c *Checker) opBound(x syntax.Expr, t types.Type, name string) (syntax.Expr, types.Type) {
	if name == "" || !t.IsIntersection() {
		return x, t
	}
	b, n := types.InvalidType, 0
	for _, u := range t.Param().Bounds {
		if u = u.NonNull(); builtinOpOf(u, name) {
			b, n = u, n+1
		}
	}
	if n != 1 {
		var ok bool
		if b, ok = c.intersectionView(t, name); !ok {
			return x, t
		}
	}
	if types.MayBeNull(t) {
		b = b.Nullable()
	}
	return checked(x, b), b
}

// builtinOpOf reports whether built-in type t has built-in operator name:
// a number's arithmetic, ranges and comparison, a Char's plus, minus,
// ranges and comparison, a String's plus and comparison.
func builtinOpOf(t types.Type, name string) bool {
	switch {
	case t.IsNumeric():
		return slices.Contains([]string{"plus", "minus", "times", "div", "rem", "rangeTo", "rangeUntil", "compareTo"}, name)
	case t == types.CharType:
		return slices.Contains([]string{"plus", "minus", "rangeTo", "rangeUntil", "compareTo"}, name)
	case t == types.StringType:
		return name == "plus" || name == "compareTo"
	}
	return false
}

// intersectionView returns the type of an intersection t, of smart
// casts, whose member or extension name a call or a property read on it
// finds, where kc's
// lookup in t itself wouldn't find it: a built-in type's, String's or
// Int's, that none of its class types has, wherever it is in t, as
// x.length after x is A and x is String, or of an Int & String x after
// x is String and x is Int; and o.trim() of a String & T is a String,
// not CharSequence.trim()'s CharSequence, but not o.compareTo(p) for
// T : Comparable<T>, whose bound has it too. Of an intersection whose
// first type is a built-in one without name, its first class type with
// it: x.foo() after x is A and x is Int.
func (c *Checker) intersectionView(t types.Type, name string) (types.Type, bool) {
	if !t.IsIntersection() {
		return types.InvalidType, false
	}
	bounds := t.Param().Bounds
	others := func(i int) bool {
		for j, b := range bounds {
			if j != i && !finalBuiltin(b.NonNull()) && c.hasNamed(b, name) {
				return true
			}
		}
		return false
	}
	builtin := func(b types.Type) bool {
		// String's length and Char's code are built-in properties.
		return b == types.StringType && name == "length" || b == types.CharType && name == "code" || c.builtinNamed(b, name)
	}
	for i, b := range bounds {
		if b = b.NonNull(); finalBuiltin(b) && builtin(b) {
			if others(i) {
				break
			}
			return b, true
		}
	}
	if first := bounds[0].NonNull(); finalBuiltin(first) && !builtin(first) {
		for _, b := range bounds[1:] {
			if b.K == types.Class && c.hasNamed(b, name) {
				return b.NonNull(), true
			}
		}
	}
	return types.InvalidType, false
}

// recursiveRecv reports whether checking receiver recv, which began with
// n errors, reported TYPECHECKER_HAS_RUN_INTO_RECURSIVE_PROBLEM at the
// call it is, as at f() of f().foo(): K2 finds no member of its error type, kotlinc's
// UNRESOLVED_REFERENCE of foo too.
func (c *Checker) recursiveRecv(n int, recv syntax.Expr) bool {
	if n > len(c.errs) {
		return false
	}
	switch r := recv.(type) {
	case *syntax.Call:
	case *syntax.Ident:
		// A property whose inference is in progress, a of a.x in b's
		// initializer for val a = object { init { b } ... }: K2 gives the
		// read its recursion's error type too.
		if !inProgressVar(r) {
			return false
		}
	default:
		return false
	}
	for _, e := range c.errs[n:] {
		if e.Name == "TYPECHECKER_HAS_RUN_INTO_RECURSIVE_PROBLEM" && e.Pos == recv.Pos() {
			return true
		}
	}
	return false
}

// smartStub returns vt, the type of receiver x, for a variable declared
// with a builder's variable for its type and smart-cast: a member of it
// fixes the variable, as one on the variable does, and the receiver is
// the smart cast's type and the variable's value: PTV & TargetType after
// an assignment, IntersectionArgument & ScopeOwner after an is check, as
// in K2.
func (c *Checker) smartStub(x syntax.Expr, vt types.Type) types.Type {
	id, ok := x.(*syntax.Ident)
	if !ok || id.Sym == nil || len(c.stubs) == 0 || c.stub(vt.Flex()) != nil {
		return vt
	}
	decl := id.Sym.Type
	if c.stub(decl.Flex()) == nil {
		return vt
	}
	if vt.IsIntersection() {
		// OTv & IntersectionArgument, as narrowedTo makes it: the
		// variable is the fixed one here.
		var rest []types.Type
		for _, u := range vt.Param().Bounds {
			if c.stub(u.Flex().NonNull()) == nil {
				rest = append(rest, u)
			}
		}
		if len(rest) > 0 && len(rest) < len(vt.Param().Bounds) {
			n := types.MayBeNull(vt)
			vt = c.intersect(rest)
			if n {
				vt = vt.Nullable()
			}
		}
	}
	fixed := c.fixedStub(decl)
	if fixed == decl || fixed.K == types.Invalid || vt.K == types.Invalid || vt.HasVars() || c.subtype(vt, fixed) {
		return vt
	}
	return c.intersect([]types.Type{vt, fixed})
}

// callReceiver checks the receiver of a member call, expecting want. A
// nullable receiver can be called without ?. if extensions for nullable
// receivers take it, as String?.isNullOrEmpty() does: callReceiver
// returns them, and the receiver's type stays nullable.
// call is the call of fn, x.f(args).
func (c *Checker) callReceiver(fn *syntax.Member, call *syntax.Call, want types.Type) (types.Type, []callee, bool) {
	c.entriesQualifier(fn.X)
	c.dotRecv = fn
	nerrs := len(c.errs)
	vt := c.value(c.standalone(fn.X), want)
	c.dotRecv = nil
	vt = c.smartStub(fn.X, vt)
	t := c.recvStub(fn.X, c.declaredIfNull(fn.X, vt))
	if c.pclaRun() != nil && c.hasStub(vt) && !c.hasStub(t) {
		if c.fixedRecvs == nil {
			c.fixedRecvs = map[syntax.Expr]bool{}
		}
		c.fixedRecvs[fn.X] = true
	}
	if t.K == types.Invalid {
		if (reportedError(t) || fn.Written && c.recursiveRecv(nerrs, fn.X)) && !anyMember[fn.Name] { // K2 finds Any's members
			if call != nil && reportedError(t) && len(c.errorRecvExts(fn.Name, call, t)) > 0 {
				return t, nil, false // see errorRecvExt
			}
			c.errorf(fn.P, "UNRESOLVED_REFERENCE", "unresolved reference: %s", fn.Name)
			return types.InvalidType, nil, false
		}
		return t, nil, false
	}
	if c.unfixedReceiver(fn.X, t, fn.Name, fn.P) {
		if call != nil {
			c.stubRecvTypeParam(fn, t)
		}
		return types.InvalidType, nil, false
	}
	t = c.castView(fn.X, t, fn.Name)
	if b, ok := c.unionView(fn, t); ok {
		fn.X, t = checked(fn.X, b), b
	}
	if b, ok := c.intersectionView(t, fn.Name); ok {
		if types.MayBeNull(t) {
			b = b.Nullable()
		}
		fn.X, t = checked(fn.X, b), b
	}
	if vt.K == types.Null && t.K != types.Null && !fn.Safe && c.extCallees(fn.Name, t) == nil {
		// A variable known to be null is a Nothing?, which any extension
		// of a nullable receiver takes: i.foo() for a String?.foo()
		// after i == null, of an Int? i.
		if cands := c.extCallees(fn.Name, vt); len(cands) > 0 {
			fn.X = checked(fn.X, vt)
			return vt, cands, true
		}
	}
	if c.extCallees(fn.Name, t) == nil {
		fn.X, t = builtinBound(fn.X, t)
	}
	if types.MayBeNull(t) && !t.P && !fn.Safe {
		if cands := c.extCallees(fn.Name, t); len(cands) > 0 {
			return t, cands, true
		}
		if fn.Name == "toString" {
			return t, nil, true // Any?.toString(), a built-in extension
		}
		if fn.Name == "plus" && (t.NonNull() == types.StringType || t.K == types.Null) {
			return t, nil, true // String?.plus(Any?), a built-in extension
		}
		if w, ok := c.smartcastImpossible(fn.X, fn.Name, true); ok {
			fn.X = checked(fn.X, w)
			return w, nil, true
		}
		if !c.namedOnNonNull(t, fn.Name) {
			if w, ok := c.shadowCastImpossible(fn, t); ok {
				return w, nil, true
			}
		}
		if c.namedOnNonNull(t, fn.Name) && c.shadowImpossible(fn.X) {
			return t, nil, false
		}
		if nn := t.NonNull(); (nn.IsPrimitive() || nn == types.StringType) && !c.builtinNamed(nn, fn.Name) && c.wrongReceiver(fn.P, fn.Name, false) {
			// Only another receiver's extensions of the name: s.foo()
			// of a String? s, for an Int.foo().
			return t, nil, false
		}
		if nn := t.NonNull(); !c.namedOnNonNull(t, fn.Name) && !(call != nil && c.innerOf(nn, fn.Name)) || call != nil && (nn.IsPrimitive() || nn == types.StringType) && !c.builtinNamed(nn, fn.Name) {
			// kotlinc reports the unsafe call of a function it resolves
			// on the non-null receiver, and an unresolved one otherwise:
			// x.inc() of an Any? x, -s of a String? s.
			if !c.wrongReceiverOn(fn.P, fn.Name, t, fn.X) {
				c.errorf(fn.P, "UNRESOLVED_REFERENCE", "unresolved reference: %s", fn.Name)
			}
			return t, nil, false
		}
		if call != nil {
			nn := t.NonNull()
			if pt, ok := c.extPropInvokedType(fn, nn, c.classOf(nn), call); ok {
				// An extension property of the non-null type, invoked:
				// kotlinc finds the property, whose receiver doesn't fit,
				// and no invoke.
				c.errorf(fn.P, "FUNCTION_EXPECTED", "expression '%s' of type %s cannot be invoked as a function", fn.Name, pt)
				return t, nil, false
			}
		}
		if f := c.onlyInvisibleMember(fn, t); f != nil {
			// As K2, a member the code can't see is that error, not the
			// unsafe call: x.foo() of a Base? x, with a protected foo.
			c.invisibleFun(fn.P, f)
			return t, nil, false
		}
		c.errorf(fn.P, "UNSAFE_CALL", "only safe (?.) or non-null asserted (!!.) calls are allowed on a nullable receiver of type %s", t)
		return t, nil, false
	}
	if !fn.Safe && !c.namedOnNonNull(t, fn.Name) && len(c.extCallees(fn.Name, t)) == 0 {
		// Nor does the declared type take it: kotlinc resolves it on the
		// smart-cast type that a closure's assignment rules out.
		if w, ok := c.smartcastImpossible(fn.X, fn.Name, false); ok {
			fn.X = checked(fn.X, w)
			return w, nil, true
		}
		if w, ok := c.shadowCastImpossible(fn, t); ok {
			return w, nil, true
		}
	}
	if !fn.Safe && call != nil && !types.MayBeNull(t) && c.namedOnNonNull(t, fn.Name) && !c.arityTakes(t, fn.Name, call) && len(c.extCallees(fn.Name, t)) == 0 {
		// The declared type's functions of the name don't take the
		// arguments, but the unstable smart cast's do: as K2, which
		// resolves the call on it, SMARTCAST_IMPOSSIBLE. x.baz(1, 2) of
		// an A with baz(x: Any), smart cast to a B with baz(x: Int, y:
		// Int) (smartCasts/intersectionScope/unstableSmartCast.kt).
		if k, ok := c.shadowKeyOf(fn.X); ok && k.t.K == types.Class && c.arityTakes(k.t, fn.Name, call) {
			if w, ok := c.shadowCastImpossible(fn, t); ok {
				return w, nil, true
			}
		}
	}
	return t.NonNull(), nil, true
}

// arityTakes reports whether a member function named name of class type
// t takes call's arguments by their number and names (see mapArgs).
func (c *Checker) arityTakes(t types.Type, name string, call *syntax.Call) bool {
	cls := c.classOf(t)
	if cls == nil {
		return true
	}
	return slices.ContainsFunc(c.javaMethods(cls, name), func(f *types.FunSym) bool {
		_, ok := mapArgs(f, call)
		return ok
	})
}

// shadowCastImpossible reports SMARTCAST_IMPOSSIBLE for the receiver of
// fn, of type t, a property that isn't stable (see shadowKeyOf), if its
// smart cast's type has fn's name and t hasn't: x.inc() after x is Int
// of a local delegated val x: Any?, or ctx.doJob(2) of an open val ctx.
// It returns the type of the smart cast, which the call resolves on.
func (c *Checker) shadowCastImpossible(fn *syntax.Member, t types.Type) (types.Type, bool) {
	k, ok := c.shadowKeyOf(fn.X)
	if !ok || types.MayBeNull(k.t) || k.t == t || k.t.K == types.Invalid {
		return types.Type{}, false
	}
	switch n := k.t; {
	case n.K == types.Class:
		if !c.hasNamed(n, fn.Name) {
			return types.Type{}, false
		}
	case n.IsPrimitive() || n == types.StringType:
		if !c.builtinNamed(n, fn.Name) {
			return types.Type{}, false
		}
	default:
		return types.Type{}, false
	}
	why := "a property that can change"
	if id, ok := fn.X.(*syntax.Ident); ok && id.Sym != nil && id.Sym.Delegate != nil {
		why = "a delegated property"
	}
	c.errorf(syntax.StartPos(fn.X), "SMARTCAST_IMPOSSIBLE", "smart cast to '%s' is impossible, because '%s' is %s", k.t, k.sym.Name, why)
	fn.X = checked(fn.X, k.t)
	return k.t, true
}

// inaccessibleOuters returns the classes around the current one whose
// instances its code has no receivers of, innermost first: those outside
// a nested class that isn't inner. A companion object isn't such a class
// for kotlinc, which reports an outer class's member there unresolved.
func (c *Checker) inaccessibleOuters() []*types.ClassSym {
	return inaccessibleOutersOf(c.cls)
}

// inaccessibleOutersOf returns the outer classes of class cls past a
// nested class (or object) that isn't inner, local or a companion, whose
// instances code in cls can't reach.
func inaccessibleOutersOf(cls *types.ClassSym) []*types.ClassSym {
	var out []*types.ClassSym
	cut := false
	for k := cls; k != nil; k = k.Outer {
		if cut {
			out = append(out, k)
		} else if o := k.Outer; o != nil && !k.Inner && !k.Local && !k.Anonymous && o.Companion != k {
			cut = true
		}
	}
	return out
}

// outerInaccessible reports whether an instance of class outer would be
// an outer instance that a nested class (or object) around the code cuts
// off: an inner class's constructor needs it, which kotlinc reports as
// INACCESSIBLE_OUTER_CLASS_RECEIVER. In a class's header, its own outer
// classes count.
func (c *Checker) outerInaccessible(outer *types.ClassSym) bool {
	return slices.ContainsFunc(c.headerInaccessibleOuters(), func(o *types.ClassSym) bool { return o.IsSubclassOf(outer) })
}

// headerInaccessibleOuters returns inaccessibleOuters, of the class
// whose header the code is in outside a class's body: Outer for prop in
// @Anno("$prop") class N<@Anno("$prop") T> : @Anno("$prop") A() of a
// nested class N.
func (c *Checker) headerInaccessibleOuters() []*types.ClassSym {
	if c.cls == nil && c.aliasIn != nil {
		var out []*types.ClassSym
		for k := c.aliasIn; k != nil; k = k.Outer {
			out = append(out, k)
		}
		return out
	}
	saved := c.cls
	if c.cls == nil && c.annotCls != nil {
		c.cls = c.annotCls
	} else if c.cls == nil && c.staticCls != nil {
		c.cls = c.staticCls
	}
	os := c.inaccessibleOuters()
	c.cls = saved
	return os
}

// inaccessibleOuterCall reports at p a call of function name, with a
// receiver of type *recv or else none, that resolves only to a function
// of a class of inaccessibleOuters, which needs an instance of it: a
// member, a member extension taking the receiver, or, without one, an
// extension of the class. As kotlinc, which reports the call
// (INACCESSIBLE_OUTER_CLASS_RECEIVER), it has the function's result
// type, if the call doesn't infer it. It reports whether there is one.
func (c *Checker) inaccessibleOuterCall(p syntax.Pos, name string, recv *types.Type) (types.Type, bool) {
	for _, o := range c.inaccessibleOuters() {
		var fs []*types.FunSym
		if recv == nil {
			for _, f := range c.javaMethods(o, name) {
				if !f.Static {
					fs = append(fs, f)
				}
			}
		}
		for _, f := range o.ExtMethods[name] {
			// Without a receiver, an implicit one's, as with(s) { f() }.
			if recv == nil || f.Recv.K != types.Invalid && c.recvFits(*recv, f.Recv) {
				fs = append(fs, f)
			}
		}
		if len(fs) == 0 && recv == nil {
			fs = calleeFuns(c.extCallees(name, o.This()))
		}
		if len(fs) == 0 {
			continue
		}
		c.errorf(p, "INACCESSIBLE_OUTER_CLASS_RECEIVER", "outer class '%s' of non-inner class cannot be used as receiver", o.DisplayName())
		if len(fs) > 1 {
			return types.InvalidType, true
		}
		f := fs[0]
		if ensureFun(f); !f.Resolved || len(f.TypeParams) > 0 || f.Ret.K == types.Invalid || f.Ret.HasParams() || f.Ret.HasVars() {
			return types.InvalidType, true
		}
		return f.Ret, true
	}
	return types.InvalidType, false
}

// inaccessibleOuterProp reports the read x of a property of a class of
// inaccessibleOuters, which needs an instance of it, and returns the
// property's type, as kotlinc's. It reports whether there is one.
func (c *Checker) inaccessibleOuterProp(x *syntax.Ident) (types.Type, bool) {
	for _, o := range c.headerInaccessibleOuters() {
		p := c.userProp(o, x.Name)
		if p == nil {
			continue
		}
		if ip := c.privateOfThis(x.Name); ip != nil {
			// x in a nested class Nested : A() of A's private x: K2
			// finds it on this first, where it is invisible.
			c.errorf(x.P, "INVISIBLE_REFERENCE", "cannot access '%s': it is private in '%s'", x.Name, ip.Owner.DisplayName())
		} else {
			c.errorf(x.P, "INACCESSIBLE_OUTER_CLASS_RECEIVER", "outer class '%s' of non-inner class cannot be used as receiver", o.DisplayName())
		}
		// The property it resolves to, which isn't const in an
		// annotation's argument either (see annotationElem).
		x.Sym = p
		if ensureVar(p); !p.Resolved || p.Type.HasParams() || p.Type.HasVars() {
			return types.InvalidType, true
		}
		return p.Type, true
	}
	return types.InvalidType, false
}

// privateOfThis returns the private property named name of a superclass
// of the class whose code this is, which its instances don't have.
func (c *Checker) privateOfThis(name string) *types.VarSym {
	if c.cls == nil {
		return nil
	}
	return c.inheritedPrivate(c.cls, name)
}

// nullableImplicit returns the type of the innermost implicit receiver
// whose type is nullable and whose non-null type has a member or an
// extension named name, a property if call is nil, else a function call
// may call: where nothing else has the name, kotlinc resolves it on that
// receiver and reports the unsafe call, as length in with(s) { length }
// for a String? s.
func (c *Checker) nullableImplicit(name string, call *syntax.Call) (types.Type, bool) {
	for i := len(c.recvs) - 1; i >= 0; i-- {
		t := c.scope.narrowed(c.recvs[i].sym)
		if t.K == types.Invalid || !types.MayBeNull(t) || t.P {
			continue
		}
		for _, nn := range implicitLookups(t) {
			if call != nil {
				if cls := c.classOf(nn); cls != nil && len(c.javaMethods(cls, name)) > 0 || len(c.extCallees(name, nn)) > 0 {
					return t, true
				}
				continue
			}
			if c.hasPropOn(nn, name) {
				return t, true
			}
		}
	}
	return types.InvalidType, false
}

// implicitLookups returns the types to look a name up on for a nullable
// implicit receiver of type t: its non-null type, and for a type
// parameter of one bound that bound's, as K2 finds length on this of
// T.foo() for a T : String?.
func implicitLookups(t types.Type) []types.Type {
	nn := t.NonNull()
	if t.K == types.TypeParam && !t.IsIntersection() {
		if bs := t.Param().Bounds; len(bs) == 1 && bs[0].K != types.TypeParam {
			return []types.Type{nn, bs[0].NonNull()}
		}
	}
	return []types.Type{nn}
}

// nullableImplicitInvoke returns the type of the extension property named
// name of an implicit receiver, if call x, f(args), would invoke its
// value but for its being nullable: val C.f: Invokable? in a member of C.
func (c *Checker) nullableImplicitInvoke(p syntax.Pos, name string, x *syntax.Call) (types.Type, bool) {
	for i := len(c.recvs) - 1; i >= 0; i-- {
		r := &c.recvs[i]
		t := c.scope.narrowed(r.sym)
		if t.K == types.Invalid {
			continue
		}
		m := &syntax.Member{X: recvThis(r, p), Name: name}
		m.P = p
		if pt, ok := c.extPropInvokedType(m, t, c.classOf(t), x); ok && types.MayBeNull(pt) && !pt.P {
			return pt, true
		}
	}
	if c.cls != nil {
		this := &syntax.This{Class: true}
		this.P = p
		m := &syntax.Member{X: this, Name: name}
		m.P = p
		if pt, ok := c.extPropInvokedType(m, c.cls.This(), c.cls, x); ok && types.MayBeNull(pt) && !pt.P {
			return pt, true
		}
	}
	return types.InvalidType, false
}

// hasPropOn reports whether a receiver of type t, not nullable, has a
// property named name: a read of it checks without errors.
func (c *Checker) hasPropOn(t types.Type, name string) bool {
	n := len(c.errs)
	_, ok := c.propOn(t, name)
	c.errs = c.errs[:n]
	return ok
}

// propOn checks the read of property name on a receiver of type t, and
// returns its type and whether it checks without errors, which it leaves
// for the caller to roll back.
func (c *Checker) propOn(t types.Type, name string) (types.Type, bool) {
	r := &syntax.Ident{Name: "$receiver"}
	m := &syntax.Member{X: checked(r, t), Name: name}
	n := len(c.errs)
	pt := c.memberOn(m, t)
	return pt, len(c.errs) == n && pt.K != types.Invalid
}

// unsafeImplicitProp reports the read x of a property of the implicit
// receiver of nullable type rt, which nullableImplicit found, and returns
// the property's type, as kotlinc's on the non-null receiver.
func (c *Checker) unsafeImplicitProp(x *syntax.Ident, rt types.Type) types.Type {
	c.errorf(x.P, "UNSAFE_CALL", "only safe (?.) or non-null asserted (!!.) calls are allowed on a nullable receiver of type %s", rt)
	n := len(c.errs)
	t, ok := c.propOn(rt.NonNull(), x.Name)
	c.errs = c.errs[:n]
	if !ok {
		return types.InvalidType
	}
	return t
}

// unsafeCallResult returns the type of call x, x.name(...), whose receiver is of
// nullable type rt, an error kotlinc reports while it still resolves the
// call on the non-null receiver, which then has its function's result
// type: run { x.foo() } infers its R from it. kc takes the result type
// that all the receiver's functions of the name share, if it doesn't
// depend on their type parameters, and otherwise the error type.
func (c *Checker) unsafeCallResult(x *syntax.Call, rt types.Type, name string) types.Type {
	if rt.K == types.Invalid {
		// Or of an error type's: K2 finds Any's members, so that
		// unresolved.toString() is a String.
		switch {
		case len(c.errs) == 0 || x.Names != nil:
		case name == "toString" && len(x.Args) == 0:
			return types.StringType
		case name == "hashCode" && len(x.Args) == 0:
			return types.IntType
		case name == "equals" && len(x.Args) == 1:
			return types.BoolType
		}
		return types.InvalidType
	}
	rt = rt.NonNull()
	if rt.IsNumeric() || rt == types.CharType {
		// A number's operator function, which is an instruction: x.inc()
		// is an Int for an Int? x, as K2 resolves it on the number.
		var arg types.Type
		if n, ok := types.OperatorFuns[name]; ok && n == len(x.Args) && x.Names == nil {
			if n == 1 {
				arg = x.Args[0].Type().NonNull()
			}
			if _, t, ok := types.OperatorFunType(name, rt, arg); ok {
				return t
			}
		}
	}
	var ms []*types.FunSym
	if cls := c.classOf(rt); cls != nil {
		ms = c.javaMethods(cls, name)
	}
	ext := len(ms) == 0
	if ext {
		// Or its extensions', as foo() of fun J.foo() in
		// with(j) { foo() } for a J? j.
		ms = calleeFuns(c.extCallees(name, rt))
	}
	if len(ms) == 0 {
		return types.InvalidType
	}
	res := types.InvalidType
	for _, f := range ms {
		if ensureFun(f); !f.Resolved || len(f.TypeParams) > 0 || f.Ret.K == types.Invalid {
			return types.InvalidType
		}
		t := f.Ret
		if !ext {
			t = c.memberSubst(rt, f.Owner).Apply(f.Ret)
		}
		classParam := func(u types.Type) bool {
			if !u.IsParam() {
				return false
			}
			_, ok := u.Param().Owner.(*types.ClassSym)
			return ok
		}
		if t.HasVars() || t.Has(classParam) {
			return types.InvalidType
		}
		if res.K != types.Invalid && res != t {
			return types.InvalidType
		}
		res = t
	}
	return res
}

func (c *Checker) member(x *syntax.Member) types.Type {
	if c.dotRecv == nil || c.dotRecv.X != syntax.Expr(x) {
		// A package or a class without a companion as a value: a.b, a.b.C.
		if name := c.qualifiedName(x); strings.Contains(name, ".") && c.packageName(name) {
			if c.hasAnnotations(x) && c.annotatedPackage(x) {
				return types.InvalidType // @A p1.p2
			}
			c.errorf(x.P, "EXPRESSION_EXPECTED_PACKAGE_FOUND", "expression expected, but a package name found")
			return c.qualifierAsValue(x)
		}
	}
	if t, ok := c.typedMember(x); ok {
		return t
	}
	c.parenthesizedPackage(x)
	n := len(c.errs)
	t := c.member1(x)
	c.headerFieldRead(x)
	if len(c.errs) > n {
		if e := c.errs[n]; e.Name == "UNRESOLVED_REFERENCE" && e.Pos == x.P && strings.HasPrefix(e.Msg, "unresolved reference: ") {
			if cls := c.classRef(x); cls != nil && !cls.Object {
				// A.B, of a class B without a companion, as K2 has it,
				// and INVISIBLE_REFERENCE too if the code can't see it:
				// foo.PrivateBar (visibility/privateSealedNested.kt).
				e.Name, e.Msg = "NO_COMPANION_OBJECT", "class '"+cls.DisplayName()+"' cannot be used as a value"
				c.checkClassVisible(cls, c.invisibleQualifierPos(x, cls))
				if c.dotRecv == nil || c.dotRecv.X != syntax.Expr(x) {
					return c.qualifierAsValue(x)
				}
			}
		} else if e.Name == "UNRESOLVED_REFERENCE" && e.Pos == rootPos(x) && strings.HasPrefix(e.Msg, "unresolved reference: ") {
			if cls := c.classRef(x); cls != nil && objectOf(cls) == nil && (c.dotRecv == nil || c.dotRecv.X != syntax.Expr(x)) {
				// a.b.C, of a class path class C without a companion,
				// whose package a.b isn't a value.
				e.Pos, e.Name, e.Msg = x.P, "NO_COMPANION_OBJECT", "class '"+cls.DisplayName()+"' cannot be used as a value"
				return c.qualifierAsValue(x)
			}
		}
	}
	return t
}

// invisibleQualifierPos returns where K2 reports the class of x, cls,
// that the code can't see: at the qualifier that names the invisible
// class it is nested in, Some.Private of Some.Private.Public, or at x.
func (c *Checker) invisibleQualifierPos(x *syntax.Member, cls *types.ClassSym) syntax.Pos {
	k := c.invisibleOuter(cls)
	if k == nil || k == cls {
		return x.P
	}
	for q := x.X; q != nil; {
		switch m := q.(type) {
		case *syntax.Member:
			if c.classRef(m) == k {
				return m.P
			}
			q = m.X
		case *syntax.Ident:
			if c.classRef(m) == k {
				return m.P
			}
			return x.P
		default:
			return x.P
		}
	}
	return x.P
}

func (c *Checker) member1(x *syntax.Member) types.Type {
	if cl, ok := x.X.(*syntax.ClassLit); ok && x.Name == "java" && !x.Safe {
		// X::class.java is the Java class, without a KClass.
		n := len(c.errs)
		t := c.classLit(cl, true)
		cl.SetType(t)
		if t.K == types.Invalid && len(c.errs) == n+1 && c.errs[n].Name == "UNRESOLVED_REFERENCE" && c.u.ext.class("kotlin/jvm/JvmClassMappingKt") != nil {
			// Unresolved::class.java: K2's KClass of the error type isn't
			// the KClass<T & Any> that java extends, and its T is left
			// uninferred (richErrorsDisabled.kt).
			c.errorf(x.P, "CANNOT_INFER_PARAMETER_TYPE", "cannot infer type for type parameter 'T'. Specify it explicitly.")
			c.errorf(x.P, "UNRESOLVED_REFERENCE_WRONG_RECEIVER", "unresolved reference: java, which needs a receiver of type KClass<T & Any>")
		}
		if t.K == types.Class && t.A != nil && len(t.A.List) == 1 {
			// T of the extension property KClass<T>.java.
			if a := t.A.List[0].T; a.K == types.Class && boxedPlatform[a.C.Name] {
				if c.platformArgs == nil {
					c.platformArgs = map[any]string{}
				}
				c.platformArgs[x] = platformMapped[a.C.Name]
			}
		}
		return t
	}
	if x.Object != nil {
		return types.ClassType(x.Object) // an object, already resolved
	}
	if x.Safe && c.qualifierValue(x.X) {
		c.noteQualifierSafe(x)
		return types.InvalidType
	}
	if id, ok := x.X.(*syntax.Ident); ok && c.starQualifierAmbiguity(id, x) {
		return types.InvalidType
	}
	c.entriesQualifier(x.X)
	if obj := c.aliasCompanion(x); obj != nil {
		return objectValue(x, obj) // A.S, of typealias S = String nested in A
	}
	if cls := c.classRef(x); cls != nil && !c.hasStatic(c.classRef(x.X), x.Name) {
		if obj := objectOf(cls); obj != nil && !c.hiddenForProp(x, cls, obj) {
			c.checkClassVisible(obj, x.P)
			if !c.usable(obj, x.P) {
				return types.InvalidType // a library's internal object
			}
			return objectValue(x, obj) // a.b.Obj, Outer.Companion, kotlin.random.Random
		}
	}
	if pkg := c.packageRef(x.X); pkg != nil {
		// A top-level property by its qualified name: a.b.x.
		v, ok := pkg.Vars[x.Name]
		if !ok {
			c.errorf(x.P, "UNRESOLVED_REFERENCE", "unresolved reference: %s", x.Name)
			return types.InvalidType
		}
		ensureVar(v)
		x.Prop = v
		x.T = v.Type
		if k, ok := c.narrowKeyOf(x); ok && k.t.K != types.Invalid && k.t != v.Type {
			x.Cast = needsCast(v.Type, k.t) // a smart cast of a.b.x
			return k.t
		}
		return v.Type
	}
	if v := c.libraryPackageVar(x); v != nil {
		// A library's: kotlin.coroutines.coroutineContext.
		x.Prop = v
		if v.Suspend {
			c.suspendPropRead(x.P, v.Name)
		}
		return v.Type
	}
	if cls := c.classRef(x.X); cls != nil && (objectOf(cls) == nil || c.hasStatic(cls, x.Name) || len(c.companionVarsOf(cls, x.Name)) > 0) {
		return c.staticField(x, cls)
	}
	if k := c.builtinQualifier(x.X); k != nil && len(c.companionVarsOf(k, x.Name)) > 0 {
		return c.staticField(x, k) // String.p, of companion val String.p
	}
	if obj := c.aliasCompanion(x.X); obj != nil && c.hasStatic(obj, x.Name) {
		return c.staticField(x, obj) // S.CASE_INSENSITIVE_ORDER, through typealias S = String
	}
	c.rootObject(x.X)
	if id, ok := x.X.(*syntax.Ident); ok && !c.isVar(id.Name) {
		// A constant of a built-in type's companion: Int.MAX_VALUE.
		if obj := c.builtinCompanion(id.Name); obj != nil && c.hasStatic(obj, x.Name) {
			return c.staticField(x, obj)
		}
		if obj := c.builtinCompanion(id.Name); obj != nil && x.Name == "Companion" {
			return objectValue(x, obj) // Int.Companion
		}
	}
	if s, ok := x.X.(*syntax.Super); ok {
		c.superSafeCall(x)
		return c.superMember(x, s)
	}
	if l, ok := x.X.(*syntax.Lambda); ok && l.Ref != nil && x.Name == "isInitialized" && !x.Safe {
		return c.isInitialized(x, l.Ref)
	} else if x.Name == "isInitialized" {
		defer c.lateinitIntrinsic(x)
	}
	if l, ok := x.X.(*syntax.Lambda); ok && l.Ref != nil && x.Name == "name" && !x.Safe {
		// A reference's name is a constant, as with kotlinc: ktor's
		// StackWalkingFailed::failedToCaptureStackFrame.name.
		if c.value(l, noWant).K == types.Invalid {
			return types.InvalidType
		}
		x.Builtin = types.RefName
		if c.explaining {
			return types.StringType // power-assert shows the reference
		}
		if l.Ref.BoundExpr != nil && (!effectless(l.Ref.BoundExpr) || objectRef(l.Ref.BoundExpr)) {
			// (i++)::toString.name evaluates i++, and O::f.name reads O,
			// which initializes it, as kotlinc's.
			return types.StringType
		}
		if l.Ref.BoundExpr != nil {
			if c.refNames == nil {
				c.refNames = map[*syntax.Member]*syntax.Lambda{}
			}
			c.refNames[x] = l
		}
		lit := &syntax.StringLit{Parts: []syntax.TmplPart{{Lit: l.RefName()}}}
		lit.P = l.P
		lit.T = types.StringType
		x.X = lit
		return types.StringType
	}
	c.dotRecv = x
	nerrs := len(c.errs)
	xv := c.smartStub(x.X, c.value(c.standalone(x.X), noWant))
	c.dotRecv = nil
	xt := c.recvStub(x.X, c.declaredIfNull(x.X, xv))
	if xt.K == types.Invalid {
		if reportedError(xt) || x.Written && c.recursiveRecv(nerrs, x.X) {
			c.errorf(x.P, "UNRESOLVED_REFERENCE", "unresolved reference: %s", x.Name)
			return types.InvalidType
		}
		return xt
	}
	if c.unfixedReceiver(x.X, xt, x.Name, x.P) {
		return types.InvalidType
	}
	xt = c.castView(x.X, xt, x.Name)
	if b, ok := c.unionView(x, xt); ok {
		x.X, xt = checked(x.X, b), b
	}
	if b, ok := c.intersectionView(xt, x.Name); ok {
		if types.MayBeNull(xt) {
			b = b.Nullable()
		}
		x.X, xt = checked(x.X, b), b
	}
	x.X, xt = builtinBound(x.X, xt)
	if types.MayBeNull(xt) && !xt.P && !x.Safe {
		// Only an extension property for nullable receivers takes it.
		if t, ok := c.extProp(x, xt); ok {
			return t
		}
		// As kotlinc, the property is still read, on the non-null
		// receiver, and has its type: val s: String = x.length, of a
		// String? x, is a mismatch too, and run { x.length } an Int. If
		// that takes another error, the read is the error type; if the
		// non-null receiver has no property of the name, kotlinc reports
		// it unresolved rather than the unsafe call: x.length of an Any? x.
		if w, ok := c.smartcastImpossible(x.X, x.Name, true); ok {
			x.X = checked(x.X, w)
			return c.memberOn(x, w)
		}
		n := len(c.errs)
		t := c.memberOn(x, xt)
		if len(c.errs) > n && c.errs[n].Name == "UNRESOLVED_REFERENCE" && c.errs[n].Pos == x.P && (!c.namedOnNonNull(xt, x.Name) || xt.NonNull().IsPrimitive() && !anyMember[x.Name] && !c.builtinNamed(xt.NonNull(), x.Name)) {
			c.errs = c.errs[:n+1]
			return types.InvalidType
		}
		if len(c.errs) > n && c.errs[n].Name == "SMARTCAST_IMPOSSIBLE" && c.errs[n].Pos == syntax.StartPos(unchecked(x.X)) {
			// shadowMember found x.Name on x.X's smart cast.
			return t
		}
		if len(c.errs) > n && c.errs[n].Name == "INVISIBLE_REFERENCE" && c.errs[n].Pos == x.P {
			// As K2, a property the code can't see is that error, not
			// the unsafe call: x.x of a Base? x, with a protected x.
			c.errs = c.errs[:n+1]
			return types.InvalidType
		}
		ok := len(c.errs) == n
		c.errs = c.errs[:n]
		if c.shadowImpossible(x.X) {
			if ok {
				return t
			}
			return types.InvalidType
		}
		c.errorf(x.P, "UNSAFE_CALL", "only safe (?.) or non-null asserted (!!.) calls are allowed on a nullable receiver of type %s", xt)
		if ok {
			return t
		}
		return types.InvalidType
	}
	return c.memberOn(x, xt)
}

// memberOn checks the read of property x.Name on x.X, of type xt, which
// takes it: xt's non-null type does.
func (c *Checker) memberOn(x *syntax.Member, xt types.Type) types.Type {
	rt := c.propBound(x, xt.NonNull())
	var t types.Type
	cls := c.classOf(rt)
	found := true
	switch {
	case rt == types.StringType && x.Name == "length":
		x.Builtin = types.StrLength
		t = types.IntType
	case rt == types.CharType && x.Name == "code":
		x.Builtin = types.CharCode
		t = types.IntType
	case cls != nil && (builtinCompanions[cls.Name] || cls.External && ensured(cls).Object) && c.hasStatic(cls, x.Name) && !x.Safe:
		// A constant of a built-in type's companion, or of an object, on
		// an instance of it, MAX_VALUE in fun Int.Companion.f(): a static
		// field, after the instance's effects.
		x.EvalX = !effectless(x.X)
		return c.staticField(x, cls)
	case cls != nil && cls.External && cls.Value && cls.Underlying != nil && x.Name == cls.Underlying.Name && !c.contextKProp(cls, x.Name):
		// A class-path value class's value: the unboxed value itself,
		// unless it is a property of the name with context parameters.
		x.Prop = cls.Underlying
		t = c.memberSubst(rt, cls).Apply(cls.Underlying.Type)
	case cls != nil && (!cls.External || c.kotlinSuperProp(cls, x.Name)):
		x.Prop = c.memberProp(cls, x.Name)
		if d := c.declaredClass(x.X, cls); x.Prop == nil && d != nil && !d.External {
			// A private property of a smart-cast variable's declared
			// type: a.p for a: A smart-cast to B, in A's code.
			if p := c.memberProp(d, x.Name); p != nil && cls.IsSubclassOf(p.Owner) {
				x.Prop = p
			}
		}
		if p := x.Prop; p != nil && protectedMember(p) {
			if d := c.declaredClass(x.X, cls); d != nil && p.Owner != d && !c.strictProtectedVia(p.Owner, cls) {
				// As in K2, the protected override of a smart-cast
				// variable's class that the code sees only as an override
				// of what it sees gives way to the declared type's
				// member: other.a of other: A smart-cast to B, in A's
				// code, is A's a, not B's override.
				if q := c.memberProp(d, x.Name); q != nil && cls.IsSubclassOf(q.Owner) {
					x.Prop = q
				}
			}
		}
		if x.Prop == nil {
			t, found = c.javaProperty(x, rt)
			c.protectedGetter(x)
			break
		}
		if p := x.Prop; !c.propVisible(p) || protectedMember(p) && !c.protectedVia(p.Owner, x.X) {
			// An extension of the name is read instead, as with calls.
			x.Prop = nil
			if t, found = c.extProp(x, rt); found {
				break
			}
			if c.redeclaredInvisible(p) {
				c.errorf(x.P, "NONE_APPLICABLE", "none of the candidates for '%s' is applicable", x.Name)
			} else {
				c.invisibleProp(x.P, p)
			}
			x.Prop, found = p, true
		} else if ensureVar(p); p.PrivateToThis {
			c.checkPrivateToThis(x.X, x.Name, p.Owner, x.P)
		} else {
			c.shadowedField(cls, p, x.P)
			if id, ok := x.X.(*syntax.Ident); !ok || !id.Implicit {
				// A.x of a companion's x; receiverProp reports x of the
				// companion in scope, whose errors objectMember drops.
				c.companionProtectedProp(p, x.P)
			}
		}
		ensureVar(x.Prop)
		c.recursiveVarRef(x.Prop, x.P)
		// A T? that is Unit is Unit?, which keeps its value.
		t = c.unitResult(x.Prop.Type, c.memberSubst(rt, x.Prop.Owner).Apply(x.Prop.Type))
		t = c.intersectionProp(xt.NonNull(), rt, x.Prop, t)
		declared := t
		t = c.componentsResult(xt, x.Prop.Owner, t, func(b types.Type, cls *types.ClassSym) (types.Type, bool) {
			p := c.userProp(cls, x.Name)
			if p == nil || p.Owner == nil || p == x.Prop || p.Mutable || x.Prop.Mutable {
				return types.InvalidType, false
			}
			ensureVar(p)
			return c.memberSubst(b, p.Owner).Apply(p.Type), true
		})
		x.Cast = x.Cast || needsCast(declared, t)
		t = c.starBoundsProp(rt, x.Prop, t)
		if !x.Safe && c.stableOn(x.Prop, rt) {
			// A smart cast of a.b.
			x.T = t
			if k, ok := c.narrowKeyOf(x); ok && k.t != t {
				x.Cast = needsCast(declared, k.t)
				t = k.t
			}
		}
		t = c.memberField(x, rt, t)
	case cls != nil && c.visibleField(instanceField(cls, x.Name)):
		x.Prop = instanceField(cls, x.Name)
		if x.Prop.Protected && !c.protectedVia(x.Prop.Owner, x.X) {
			c.invisibleProp(x.P, x.Prop)
		} else {
			c.shadowedField(cls, x.Prop, x.P)
		}
		t = c.unitResult(x.Prop.Type, c.memberSubst(rt, x.Prop.Owner).Apply(x.Prop.Type))
	default:
		t, found = c.javaProperty(x, rt)
		c.protectedGetter(x)
	}
	if x.Prop != nil && x.Prop.Ambiguous {
		c.errorf(x.P, "OVERLOAD_RESOLUTION_AMBIGUITY", "overload resolution ambiguity: %s", x.Name)
	}
	if found && x.Prop == nil && x.Getter != nil && !x.Safe {
		// A smart cast of a.b, for a friend path's stable property.
		x.T = t
		if k, ok := c.narrowKeyOf(x); ok && k.t != t {
			x.Cast = needsCast(t, k.t)
			t = k.t
		}
	}
	if !found {
		if t, found = c.extProp(x, rt); !found {
			if t, ok := c.unstableMember(x); ok {
				return t
			}
			if t, ok := c.shadowMember(x); ok {
				return t
			}
			if t, ok := c.invisibleMemberProp(x, rt); ok {
				return t
			}
			if c.assignTarget != x && c.nameBasedRead != x && c.hasFun(rt, x.Name, &syntax.Call{P: x.P, Fun: x}) {
				// K2 resolves x.f as the call x.f() of a function f, but
				// for the read of a name-based destructuring's entry,
				// whose errors it reports: K.e of a fun <T> e().
				if x.Written {
					c.callWithoutArgs(x)
					return types.InvalidType
				}
				c.errorf(x.P, "FUNCTION_CALL_EXPECTED", "function invocation '%s()' expected", x.Name)
				return types.InvalidType
			}
			if c.assignTarget != x && x.Written && c.hasNamedFun(rt, x.Name) {
				// And of one that takes arguments, with the errors of
				// the call without them: f.bar of a bar(i: Int).
				return c.callWithoutArgs(x)
			}
			if k := c.classRef(x.X); k != nil && !k.Object && c.companionWrongRecv(x.P, x.Name, false) {
				return types.InvalidType // D.p on D's companion, for a companion extension of C
			}
			if c.intersectionWrongRecv(x.P, x.Name, rt, true) || c.wrongReceiverProp(x.P, x.Name, false) {
				return c.wrongRecvRet
			}
			if c.assignTarget != x && c.nameBasedRead != x && x.Written && len(c.wrongRecvFuns(x.Name)) > 0 {
				// f.qux of extension functions qux of other receivers:
				// K2 resolves it as the call f.qux(), whose receiver none
				// takes.
				c.errorf(x.P, "FUNCTION_CALL_EXPECTED", "function invocation '%s()' expected", x.Name)
				c.wrongReceiver1(x.P, x.Name, false, c.wrongRecvFuns)
				return types.InvalidType
			}
			if c.assignTarget != x && c.nameBasedRead != x && (x.Written || x.Grouped) && !x.Safe && c.implicitPropInvoked(x, rt) {
				c.propCall = x
				return c.callWithoutArgs(x)
			}
			c.errorf(x.P, "UNRESOLVED_REFERENCE", "unresolved reference: %s", x.Name)
		}
	}
	if t.K == types.Invalid {
		return t
	}
	if x.Safe {
		x.SelNonNull = !types.MayBeNull(t)
		x.SafeT = t
		t = t.Nullable()
	}
	return t
}

// implicitPropInvoked reports whether x, r.f read on a receiver of type
// rt that has no f, is the call r.f() K2 resolves it to: of the value of
// a member property f of an implicit receiver, of a function type whose
// receiver takes rt, b.foo in with(a) for an A's val foo: B.() -> Unit.
func (c *Checker) implicitPropInvoked(x *syntax.Member, rt types.Type) bool {
	if rt.K == types.Invalid {
		return false
	}
	for _, it := range c.implicitRecvTypes() {
		it = it.Flex().NonNull()
		if it.K != types.Class || it.C == nil {
			continue
		}
		p := c.memberProp(it.C, x.Name)
		if p == nil || p.InProgress || p.Private || p.Owner == nil {
			continue
		}
		ensureVar(p)
		ft := c.memberSubst(it, p.Owner).Apply(p.Type).Flex()
		if ft.IsExtFunc() && !ft.N && ft.Contexts() == 0 && ft.A.Len() >= 2 && c.subtype(rt, ft.A.Get(0).T) {
			return true
		}
	}
	return false
}

// callWithoutArgs reports FUNCTION_CALL_EXPECTED of x, a function's name
// read as a property, and checks x as the call without arguments that K2
// resolves it to, reporting that call's errors: f.bar of a bar(i: Int),
// Collections.emptyList, whose T is not inferred.
func (c *Checker) callWithoutArgs(x *syntax.Member) types.Type {
	c.errorf(x.P, "FUNCTION_CALL_EXPECTED", "function invocation '%s()' expected", x.Name)
	call := &syntax.Call{Fun: &syntax.Member{X: x.X, Name: x.Name, Safe: x.Safe}, TypeArgs: c.file.PropTypeArgLists[x]}
	call.P = x.P
	call.Fun.(*syntax.Member).P = x.P
	t := c.expr(call, noWant)
	if t.K == types.Invalid {
		c.noArgsCall = x
	}
	return t
}

// callWithoutArgsErrors reports, of x, the name of a top-level function
// used as a value, the errors K2 reports of it as the call x() it
// resolves it to: the parameters it isn't given values for, and the type
// parameters nothing then infers, foo of a fun <K, T> foo(x: (K) -> T).
// Its other errors and warnings, the deprecation K2 reports of the name
// once (see callExpected), aren't. It returns the call's type.
func (c *Checker) callWithoutArgsErrors(x *syntax.Ident) types.Type {
	fn := &syntax.Ident{Name: x.Name}
	fn.P = x.P
	call := &syntax.Call{Fun: fn}
	call.P = x.P
	ne, nw := len(c.errs), len(c.warns)
	t := c.expr(call, noWant)
	kept := c.errs[:ne]
	for _, e := range c.errs[ne:] {
		if e.Name == "NO_VALUE_FOR_PARAMETER" || e.Name == "CANNOT_INFER_PARAMETER_TYPE" {
			kept = append(kept, e)
		}
	}
	c.errs = kept
	for _, w := range c.warns[nw:] {
		delete(c.warned, warnKey{w.Pos, w.Name, w.Msg})
	}
	c.warns = c.warns[:nw]
	return t
}

// intersectionProp returns the type of property p, of type t seen
// through rt, read on a receiver of intersection type xt: the
// intersection of its types seen through each component of rt's class,
// as K2's intersection scope has it. value of a C<out T> & C<out V> is a
// T & V.
func (c *Checker) intersectionProp(xt, rt types.Type, p *types.VarSym, t types.Type) types.Type {
	if !xt.IsIntersection() || rt.K != types.Class || p.Owner == nil {
		return t
	}
	ts := []types.Type{t}
	for _, o := range xt.Param().Bounds {
		if o = o.NonNull(); o == rt || o.K != types.Class || o.C != rt.C {
			continue
		}
		u := c.memberSubst(o, p.Owner).Apply(p.Type)
		if u.K == types.Invalid || u.HasVars() {
			return t
		}
		ts = append(ts, u)
	}
	if len(ts) == 1 || t.HasVars() {
		return t
	}
	// The components as they are, T & V of two type parameters that may
	// be null, not (T & Any & V & Any)?: of equal ones the first stays.
	var comps []types.Type
	for i, u := range ts {
		if !slices.ContainsFunc(ts[:i], func(o types.Type) bool { return c.subtype(o, u) }) &&
			!slices.ContainsFunc(ts[i+1:], func(o types.Type) bool { return c.subtype(o, u) && !c.subtype(u, o) }) {
			comps = append(comps, u)
		}
	}
	if len(comps) == 1 {
		return comps[0]
	}
	if slices.ContainsFunc(comps, func(u types.Type) bool { return u.N || u.D || u.P || u.IsIntersection() }) {
		if r := c.intersect(comps); r.K != types.Invalid {
			return r
		}
		return t
	}
	return c.internIntersection(comps)
}

// kotlinSuperProp reports whether Java class cls inherits property name
// of a Kotlin class of the program: the property of JavaClass().some for
// a JavaClass extends Derived, Derived declaring or inheriting val some.
func (c *Checker) kotlinSuperProp(cls *types.ClassSym, name string) bool {
	if cls.KotlinName != "" || cls.Java != nil || cls.Value {
		return false
	}
	p := c.memberProp(cls, name)
	return p != nil && p.Owner != nil && !p.Owner.External
}

// effectless reports whether evaluating x has no effects to keep when
// its value isn't used: this or a name.
func effectless(x syntax.Expr) bool {
	switch x.(type) {
	case *syntax.This, *syntax.Ident:
		return true
	}
	return false
}

// invokableProp reports whether name is a property of this class or a
// top-level one that can be invoked: local functions that don't take a
// call give way to it, as context(a: String) fun c() to val c:
// context(String) () -> String in c("1").
func (c *Checker) invokableProp(name string) bool {
	if c.cls != nil {
		if p := c.userProp(c.cls, name); p != nil && !p.InProgress {
			ensureVar(p)
			return c.invokable(p.Type)
		}
	}
	v := c.topVar(name)
	return v != nil && !c.uninvokable(v, name)
}

// invokable reports whether a value of type t can be called: a function
// type, or a class with an invoke operator.
func (c *Checker) invokable(t types.Type) bool {
	t = t.Flex()
	switch {
	case t.K == types.Invalid || t.IsFunc():
		return true
	case t.K == types.Nothing || t.K == types.Null:
		return false
	case t.K != types.Class:
		// A built-in type with an extension invoke in scope: foo() of a
		// val foo: Int next to operator fun Any.invoke().
		return len(c.extCallees("invoke", t)) > 0
	}
	return len(c.javaMethods(t.C, "invoke")) > 0 || len(c.extCallees("invoke", t)) > 0
}

// qualifierAsValue is the type of x, a package or a class without a
// companion object used as a value, which K2 types as Unit: f(a.B) for
// a KClass<*> is a mismatch of its argument. No warning judges it by
// that type (see classValues).
func (c *Checker) qualifierAsValue(x syntax.Expr) types.Type {
	if c.classValues == nil {
		c.classValues = map[syntax.Expr]bool{}
	}
	c.classValues[x] = true
	return types.UnitType
}
