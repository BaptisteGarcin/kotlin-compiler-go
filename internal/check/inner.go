package check

import (
	"fmt"
	"slices"
	"strings"

	"github.com/barteo/kotlin-compiler-go/internal/syntax"
	"github.com/barteo/kotlin-compiler-go/internal/types"
)

// Inner classes.
//
// An inner class's instances hold their outer class's instance, in a
// field this$0, as kotlinc writes it. Its code sees the outer class's
// members and this@Outer as an object expression's sees the enclosing
// class's: as an implicit receiver after its own members, the capture
// this$0, which its constructor takes first. Its type parameters are its
// own, then its outer class's, so that Outer<Int>.Inner's members see the
// outer class's arguments.

// declareInner makes class sym, declared by d in class outer, an inner
// class.
func (c *Checker) declareInner(d *syntax.ClassDecl, sym, outer *types.ClassSym) {
	if outer != nil && outer.Value {
		// Its instances would hold a boxed value of the outer class.
		c.errorf(d.PosOf("inner", d.P), "INNER_CLASS_INSIDE_VALUE_CLASS", "value class cannot have inner classes")
	}
	switch {
	case outer == nil:
		c.errorf(d.P, "WRONG_MODIFIER_TARGET", "modifier 'inner' is not applicable to 'top level class'")
		return
	case outer.Interface || outer.Object:
		c.errorf(d.P, "WRONG_MODIFIER_CONTAINING_DECLARATION", "modifier 'inner' is not applicable inside an object or an interface")
		return
	case d.Interface || d.Object || d.Enum || d.Annotation:
		c.errorf(d.PosOf("inner", d.P), "WRONG_MODIFIER_TARGET", "modifier 'inner' is only applicable to classes")
		return
	}
	sym.Inner = true
	sym.OuterParams = len(outer.TypeParams)
	sym.TypeParams = append(sym.TypeParams[:len(sym.TypeParams):len(sym.TypeParams)], outer.TypeParams...)
	this := &types.VarSym{Name: "this$0", Kind: types.Local, Type: outer.This()}
	d.Captures, d.OuterThis = []*types.VarSym{this}, this
	name := outer.DisplayName()
	if c.anon == nil {
		c.anon = map[*types.ClassSym]*anonCtx{}
	}
	// An inner class of an inner class also sees the outer classes of its
	// outer class, through this$0.this$0.
	var recvs []implicitRecv
	if ctx := c.anon[outer]; ctx != nil && outer.Inner {
		// Each is read as the outer class reads it, from this$0.this$0
		// instead of its this$0.
		var rebase func(v *types.VarSym) *types.VarSym
		rebase = func(v *types.VarSym) *types.VarSym {
			if v.OuterOf == nil {
				return &types.VarSym{Name: v.Name, Kind: types.Local, Type: v.Type, OuterOf: this, OuterCls: outer}
			}
			return &types.VarSym{Name: v.Name, Kind: types.Local, Type: v.Type, OuterOf: rebase(v.OuterOf), OuterCls: v.OuterCls}
		}
		for _, r := range ctx.recvs {
			recvs = append(recvs, implicitRecv{sym: rebase(r.sym), label: r.label, outer: true, class: r.class})
		}
	}
	recvs = append(recvs, implicitRecv{sym: this, label: name[strings.LastIndexByte(name, '.')+1:], outer: true, class: true})
	c.anon[sym] = &anonCtx{scope: &scope{}, recvs: recvs}
}

// implicitOuter returns this for the innermost implicit receiver that is
// an instance of class outer, which Inner() passes to the constructor of
// an inner class of outer, checked, and its type; or nil if there is none.
func (c *Checker) implicitOuter(outer *types.ClassSym, p syntax.Pos) (syntax.Expr, types.Type) {
	own := func() (syntax.Expr, types.Type) {
		th := &syntax.This{Class: true} // not an extension's receiver
		th.P = p
		return th, c.value(th, noWant)
	}
	for i := len(c.recvs) - 1; i >= 0; i-- {
		r := &c.recvs[i]
		if r.outer && c.cls != nil && c.cls.IsSubclassOf(outer) {
			return own() // the class's own this comes before outer ones
		}
		if t := r.sym.Type.NonNull(); t.K == types.Class && t.C.IsSubclassOf(outer) {
			th := recvThis(r, p)
			return th, c.value(th, noWant)
		}
	}
	if c.cls != nil && c.cls.IsSubclassOf(outer) {
		return own()
	}
	return nil, types.InvalidType
}

// hasImplicitOuter reports whether implicitOuter finds an instance of
// outer, without checking it.
func (c *Checker) hasImplicitOuter(outer *types.ClassSym) bool {
	for i := len(c.recvs) - 1; i >= 0; i-- {
		if t := c.recvs[i].sym.Type.NonNull(); t.K == types.Class && t.C.IsSubclassOf(outer) {
			return true
		}
	}
	return c.cls != nil && c.cls.IsSubclassOf(outer)
}

// outerRecv returns the receiver this@label refers to around the code of
// an inner class, a local class or an object expression, if it is an
// outer class's this; or nil.
func (c *Checker) outerRecv(label string) *implicitRecv {
	for i := len(c.recvs) - 1; i >= 0; i-- {
		if r := &c.recvs[i]; r.outer && r.label == label && r.sym.Type.K == types.Class {
			return r
		}
	}
	return nil
}

// inCycle reports whether cls or a class it is nested in inherits from
// itself.
func (c *Checker) inCycle(cls *types.ClassSym) bool {
	for ; cls != nil; cls = cls.Outer {
		for _, cd := range c.cyclic {
			if cd.Sym == cls {
				return true
			}
		}
	}
	return false
}

// superOuter finds the outer instance of x, cls's call of its
// superclass's constructor, if the superclass is an inner class: the
// innermost implicit receiver that is an instance of its outer class, as
// for object : Inner() in the outer class's code. An inner class of that
// outer class passes its own, this$0. It reports false if there is none.
// hasSuperOuter reports whether superOuter finds the outer instance of
// x's inner superclass, if it is one, without reporting anything.
func (c *Checker) hasSuperOuter(cls *types.ClassSym, x *syntax.Call) bool {
	sc := x.Ctor
	if !sc.Inner || cls.Inner && cls.Outer.IsSubclassOf(sc.Outer) {
		return true
	}
	n := len(c.errs)
	outer, _ := c.implicitOuter(sc.Outer, x.P)
	c.errs = c.errs[:n]
	return outer != nil || c.inCycle(cls)
}

func (c *Checker) superOuter(cls *types.ClassSym, x *syntax.Call) bool {
	sc := x.Ctor
	if !sc.Inner || cls.Inner && cls.Outer.IsSubclassOf(sc.Outer) {
		return true
	}
	outer, _ := c.implicitOuter(sc.Outer, x.P)
	if outer == nil && c.inCycle(cls) {
		// The outer class's cycle was broken (checkSupers), and with it
		// the receiver kotlinc finds: class K : J() { class Q : Nested() }
		// for J extends K with inner class Nested.
		c.args(x, nil)
		return false
	}
	if outer == nil {
		if c.outerInaccessible(sc.Outer) {
			c.errorf(x.P, "INACCESSIBLE_OUTER_CLASS_RECEIVER", "outer class '%s' of non-inner class cannot be used as receiver", sc.Outer.DisplayName())
		} else {
			c.errorf(x.P, "INNER_CLASS_CONSTRUCTOR_NO_RECEIVER", "constructor of inner class %s can be called only with receiver of containing class", sc.DisplayName())
		}
		c.args(x, nil)
		return false
	}
	x.Outer = outer
	return true
}

// innerConstruct checks a call of the constructor of inner class cls on
// outer, an instance of its outer class of type ot: outer.Inner(x), or
// Inner(x) in the outer class's code. The outer class's type arguments
// are ot's.
func (c *Checker) innerConstruct(x *syntax.Call, cls *types.ClassSym, outer syntax.Expr, ot types.Type, p syntax.Pos, want types.Type, sink *system) types.Type {
	x.Outer = outer
	sub := types.Subst{}
	if sup, ok := c.asSuper(ot, cls.Outer); ok {
		own := len(cls.TypeParams) - cls.OuterParams
		if sup.A == nil {
			// A raw outer, from Java: the inner class is raw too, its
			// own type parameters erased as the outer's, as in Kotlin,
			// where rawA.Inner<Double>("") takes the "".
			for _, tp := range cls.TypeParams {
				sub[tp] = types.Arg{T: erasure(tp), Raw: true}
			}
		}
		for i, tp := range cls.TypeParams[own:] {
			if sup.A != nil && i < sup.A.Len() {
				sub[tp] = sup.A.Get(i)
			}
		}
	}
	saved := c.outerSubst
	c.outerSubst = sub
	defer func() { c.outerSubst = saved }()
	return c.construct(x, cls, p, want, sink)
}

// innerOf returns the inner class name of program class cls or of one of
// its program superclasses, or nil: outer.Inner() for an outer whose
// superclass declares Inner.
func innerOf(cls *types.ClassSym, name string) *types.ClassSym {
	var in *types.ClassSym
	cls.Supertypes(func(s *types.ClassSym) bool {
		if n := s.Nested[name]; !s.External && n != nil && n.Inner {
			in = n
		}
		return in == nil
	})
	return in
}

// extInnerOf returns the inner class name of a class of the class path
// that is cls or one of its superclasses, or nil: Outer("O").Middle("K")
// for a library's Outer, or Inner() in an extension of a library's Outer.
func (c *Checker) extInnerOf(cls *types.ClassSym, name string) *types.ClassSym {
	var in *types.ClassSym
	cls.Supertypes(func(s *types.ClassSym) bool {
		if s.External {
			if n := c.nestedOf(s, name); n != nil {
				if n.Ensure(); n.Inner && !n.Missing {
					in = n
				}
			}
		}
		return in == nil
	})
	return in
}

// innerNamed returns the inner class name of class cls or of one of its
// superclasses, as innerOf does but also of the class path's, or the one
// a typealias name expands to: outer.Alias() for typealias Alias =
// Outer.Inner. It returns the alias too, or nil.
func (c *Checker) innerNamed(cls *types.ClassSym, name string) (*types.ClassSym, *types.AliasSym) {
	// A nested class that isn't inner hides its superclasses' inner
	// classes of the name: b.Inner() for a B with a class Inner is
	// unresolved, whatever B's superclass has.
	for s := cls; s != nil; s = s.Super {
		s.Ensure()
		if n := c.nestedOf(s, name); n != nil {
			if n.Ensure(); !n.Inner {
				return nil, nil
			}
			break
		}
	}
	if n := innerOf(cls, name); n != nil {
		return n, nil
	}
	if n := c.extInnerOf(cls, name); n != nil {
		return n, nil
	}
	a := c.lookupAlias(name)
	if a == nil {
		return nil, nil
	}
	if n := c.aliasClass(a); n != nil && !n.External && n.Inner && cls.IsSubclassOf(n.Outer) {
		return n, a
	}
	return nil, nil
}

// enclosingSubclass returns the innermost class whose code is being
// checked that is a subclass of outer, through inner classes, or nil.
func (c *Checker) enclosingSubclass(outer *types.ClassSym) *types.ClassSym {
	for _, k := range []*types.ClassSym{c.lookupCls, c.cls} {
		for ; k != nil; k = k.Outer {
			if k.IsSubclassOf(outer) {
				return k
			}
			if !k.Inner {
				break
			}
		}
	}
	return nil
}

// typeParamInScope reports whether type parameter p is one the code
// being checked sees, even where a parameter of the same name shadows it:
// an inner class's own D in its supertype list, inside an outer class
// with a D of its own.
func (c *Checker) typeParamInScope(p *types.TypeParamSym) bool {
	if slices.Contains(c.tparams, p) {
		return true
	}
	for k := c.lookupCls; k != nil && (k.Anonymous || k.Inner || k.Local); k = k.Outer {
		if slices.Contains(c.anon[k].tparams, p) {
			return true
		}
	}
	return false
}

// outerAliasType resolves type ref to inner typealias a of a class, of
// that class's type arguments written before it: C<Int>.DA for a
// typealias DA = D in a C<T>, which K2 resolves with the class's
// arguments, though it reports the inner typealias.
func (c *Checker) outerAliasType(a *types.AliasSym, ref *syntax.TypeRef) types.Type {
	outer := c.resolveType(ref.Outer)
	if outer.K == types.Invalid {
		return outer
	}
	r := *ref
	r.Outer = nil
	t := c.expandAlias(a, &r)
	if t.K == types.Invalid {
		return t
	}
	return c.memberSubst(outer, a.Outer).Apply(t)
}

// localOuterArgsRequired reports OUTER_CLASS_ARGUMENTS_REQUIRED at p, of
// name, for typealias a nested in a class of a local class whose type
// parameters aren't all in scope there: Local.A.TA::f of an inner class
// A of a local class Local<T>. Its type arguments can't be written, as
// K2's local typealiases take those of the classes around them.
func (c *Checker) localOuterArgsRequired(a *types.AliasSym, p syntax.Pos, name string) bool {
	if !a.Local || a.Outer == nil || !slices.ContainsFunc(a.Outer.TypeParams, func(tp *types.TypeParamSym) bool { return !c.typeParamInScope(tp) }) {
		return false
	}
	c.errorf(p, "OUTER_CLASS_ARGUMENTS_REQUIRED", "type arguments of the outer class of %s are needed here: write %s<...>.%s", a.Name, a.Outer.DisplayName(), a.Name)
	return true
}

// innerAlias reports whether a is a typealias of the program declared
// inner, which is an error.
func innerAlias(a *types.AliasSym) bool {
	d, ok := a.Decl.(*syntax.TypeAliasDecl)
	return ok && d.Inner
}

// recvAliasCall is an inner typealias called on an instance of its class,
// with the substitution of the instance's type arguments.
type recvAliasCall struct {
	a   *types.AliasSym
	sub types.Subst
}

// recvInnerAlias returns the typealias name declared inner in class cls
// or one of its superclasses, or nil: c.P(1, 1) of a C<T> with inner
// typealias P = Pair<T, T>. The modifier is an error, but K2 still takes
// the typealias as inner, its constructor called on an instance of the
// class, of the instance's type arguments, but for one that expands to
// an inner class (see aliasOfInner).
func recvInnerAlias(cls *types.ClassSym, name string) *types.AliasSym {
	var found *types.AliasSym
	cls.Supertypes(func(s *types.ClassSym) bool {
		if a := s.Aliases[name]; a != nil && !s.External && innerAlias(a) {
			found = a
		}
		return found == nil
	})
	return found
}

// aliasOfInner reports whether typealias a expands to an inner class.
// Of an inner typealias, K2 then doesn't take it as one: Outer().TA() of
// inner typealias TA = Inner is unresolved.
func (c *Checker) aliasOfInner(a *types.AliasSym) bool {
	k := c.aliasClass(a)
	return k != nil && k.Inner
}

// recvAliasConstruct checks recv.P(x) of an inner typealias a of the
// class of rt, recv's type, as K2 does: the typealias's expansion of
// rt's type arguments. K2 counts the class's type parameters that the
// expansion captures among the typealias's own, so explicit type
// arguments are too few (KT-73273).
func (c *Checker) recvAliasConstruct(x *syntax.Call, a *types.AliasSym, rt types.Type, p syntax.Pos, want types.Type, sink *system) types.Type {
	cls := c.aliasClass(a)
	if cls == nil || cls.Object {
		c.errorf(p, "UNRESOLVED_REFERENCE", "unresolved reference: %s", a.Name)
		c.args(x, nil)
		return types.InvalidType
	}
	if len(x.TypeArgs) > 0 {
		captured := 0
		seen := map[*types.TypeParamSym]bool{}
		a.Type.Has(func(u types.Type) bool {
			if u.IsParam() && !seen[u.Param()] && !slices.Contains(a.TypeParams, u.Param()) {
				seen[u.Param()] = true
				captured++
			}
			return false
		})
		if captured > 0 {
			c.errorf(x.TypeArgs[0].P, "WRONG_NUMBER_OF_TYPE_ARGUMENTS", "%s expected for the constructor of %s", countArgs(len(a.TypeParams)+captured), cls.DisplayName())
			c.args(x, nil)
			return types.InvalidType
		}
	}
	saved := c.recvAlias
	c.recvAlias = &recvAliasCall{a: a, sub: c.memberSubst(rt, a.Outer)}
	defer func() { c.recvAlias = saved }()
	c.recordAlias(x, a)
	return c.aliasConstruct(x, a, cls, p, want, sink)
}

// innerType resolves a type of an inner class of a generic class: its own
// type arguments, then the outer class's, of the type written before it,
// Outer<A>.Inner<B>, or in the outer class's code, its own type
// parameters.
func (c *Checker) innerType(ref *syntax.TypeRef) types.Type {
	if pkg := c.argsOnPackage(ref); pkg != nil {
		// part1<Int>.part2.C: arguments of a package, which K2 leaves
		// out once it has reported them.
		return c.resolveType(cutOuter(ref, pkg))
	}
	if a := c.lookupAlias(ref.Name); a != nil && a.Outer != nil && ref.Outer != nil && innerAlias(a) {
		return c.outerAliasType(a, ref)
	} else if a != nil && c.refLHS {
		// A<String>.TA::f, of a typealias TA nested in A: as kotlinc,
		// the arguments of A are misplaced, and left out.
		c.errorf(ref.P, "TYPE_ARGUMENTS_FOR_OUTER_CLASS_WHEN_NESTED_REFERENCED", "type arguments are only allowed on an outer class of an inner class: %s", ref.Name)
		if len(ref.Args) != len(a.TypeParams) {
			p := ref.P
			if len(ref.Parts) > 0 {
				p = ref.Parts[len(ref.Parts)-1]
			}
			c.errorf(p, "WRONG_NUMBER_OF_TYPE_ARGUMENTS", "%s", aliasArgsMsg(a))
		} else {
			c.localOuterArgsRequired(a, ref.P, ref.Name)
		}
		return types.InvalidType
	}
	cls := c.lookupClass(ref.Name)
	if cls == nil {
		if !c.enumEntryType(ref) {
			c.errorf(ref.P, "UNRESOLVED_REFERENCE", "unresolved or unsupported type: %s", ref.Name)
		}
		return types.InvalidType
	}
	if cls.Ensure(); cls.External && cls.Private && !cls.PackagePrivate && !c.file.SuppressInvisible {
		// JGeneric<T>.PrivateInner, a Java class's private inner class:
		// as K2, reported, and the type kept, which a typealias exposes.
		p := ref.P
		if len(ref.Parts) > 0 {
			p = ref.Parts[len(ref.Parts)-1]
		}
		c.errorf(p, "INVISIBLE_REFERENCE", "class %s is not public", cls.DisplayName())
	}
	if !cls.Inner {
		if !c.refLHS && !c.classLitLHS {
			// Generic<_>.Nested: K2 reports the placeholder all the same.
			for o := ref.Outer; o != nil; o = o.Outer {
				for _, a := range o.Args {
					if a.Type != nil && a.Type.Placeholder {
						c.errorf(a.Type.P, "PLACEHOLDER_PROJECTION_IN_TYPEREF", "type arguments are inferred only in calls, not in type references")
					}
				}
			}
		}
		// Last: the count of the nested class's own arguments replaces it
		// (below).
		c.errorf(ref.P, "TYPE_ARGUMENTS_FOR_OUTER_CLASS_WHEN_NESTED_REFERENCED", "type arguments are only allowed on an outer class of an inner class: %s", ref.Name)
		if ref.Outer == nil {
			return types.InvalidType
		}
		// The nested class with its own arguments, as kotlinc goes on
		// with it: a function returning it must still return.
		r := *ref
		r.Outer = nil
		n := len(c.errs)
		if t := c.resolveType(&r); len(c.errs) == n {
			return t
		}
		// Of its errors, kotlinc reports the nested class's wrong
		// number of type arguments too, Foo<String>.Bar of a Bar<X>: in
		// a type, instead of the outer class's arguments; left of :: or
		// in a class literal, besides.
		var counts []*syntax.Error
		for _, e := range c.errs[n:] {
			if e.Name == "WRONG_NUMBER_OF_TYPE_ARGUMENTS" {
				counts = append(counts, e)
			}
		}
		c.errs = c.errs[:n]
		if len(counts) > 0 && !c.classLitLHS {
			c.errs = c.errs[:n-1] // the outer class's arguments' error, above
		}
		c.errs = append(c.errs, counts...)
		return types.InvalidType
	}
	own := len(cls.TypeParams) - cls.OuterParams
	if ref == c.bareRef && bareRef(ref) && (own > 0 || ref.Outer != nil || strings.Contains(ref.Name, ".")) && !inLocal(cls) {
		// x is Inner, x as Outer.Inner.Inner2: a bare type, whose
		// arguments, the outer classes' too, follow from x's type. Not
		// in a local class, which K2 doesn't infer
		// (NO_TYPE_ARGUMENTS_ON_RHS).
		return c.bareType(cls, ref, c.bareSubject)
	}
	lhsOuter := c.refLHSOuter
	c.refLHSOuter = false
	defer func() { c.refLHSOuter = lhsOuter }()
	// Inner<B>::f in Outer's code, or Inner<B> of Inner<B>.Deeper<C>::f:
	// kotlinc takes the outer classes' type arguments as in scope
	// (ProperSupportOfInnerClassesInCallableReferenceLHS).
	if c.refLHS && ref.Outer != nil {
		nested := c.nestedOuterArgs(cls, ref)
		if nested != nil {
			// Outer<A>.Nested.Inner<B>: kotlinc 2.5 reports the arguments
			// of the class Nested is in, and goes on without them.
			top := cls
			for ; top.Inner && top.Outer != nil; top = top.Outer {
			}
			c.errorf(nested.P, "TYPE_ARGUMENTS_FOR_OUTER_CLASS_WHEN_NESTED_REFERENCED", "type arguments are only allowed on an outer class of an inner class: %s", top.DisplayName())
			return c.innerType(dropArgsFrom(ref, nested))
		}
		if !c.segmentsFit(ref) {
			if t, ok := c.flatInnerType(cls, ref); ok {
				if t.K != types.Invalid {
					c.lhsArgsWarning(cls, ref, t)
				}
				return t
			} else if countSegmentArgs(ref) > 0 {
				// As many as don't fit cls's type parameters and its outer
				// classes', Outer<A>.Middle<B, C>.Inner<D> of an
				// Inner<D, Middle(B), Middle(C)>: kotlinc 2.5 reports the
				// leftmost class whose own don't fit.
				if parts := lhsParts(ref); parts == nil || !c.lhsSegmentError(cls, parts) {
					c.errorf(ref.P, "WRONG_NUMBER_OF_TYPE_ARGUMENTS", "%s expected for class %s", countArgs(len(cls.TypeParams)), cls.DisplayName())
				} else if parts[len(parts)-1].args == own && own > 0 && len(parts) == innerChainLen(cls) {
					// Outer<Int, Int>.Inner<String>::id, of the outer
					// class's arguments alone, of no nested class written
					// (as misplacedArgumentsInChainWithNested.kt has): K2
					// goes on with them as errors, of an Inner<String> whose members resolve
					// (innerClasses/inCallableReferenceLHS/genericFunction.kt).
					return c.ownArgsType(cls, ref, own)
				}
				return types.InvalidType
			}
		}
	}
	args := make([]types.Arg, 0, len(cls.TypeParams))
	// On a callable reference's left side, kotlinc takes more arguments
	// than the class's own for its outer classes', with a warning.
	extra := 0
	if c.refLHS && len(ref.Args) > own && len(ref.Args) <= len(cls.TypeParams) {
		extra = len(ref.Args) - own
	} else if len(ref.Args) != own {
		c.errorf(ref.P, "WRONG_NUMBER_OF_TYPE_ARGUMENTS", "%s expected for class %s", countArgs(own), cls.DisplayName())
		return types.InvalidType
	}
	inner := c.refLHS
	c.refLHS = false
	defer func() { c.refLHS = inner }()
	for i, a := range ref.Args {
		arg := types.Arg{V: a.Variance}
		if a.Variance != types.Star {
			if arg.T = c.resolveType(a.Type); arg.T.K == types.Invalid {
				return arg.T
			}
			c.projection(a, cls.TypeParams[i], cls)
		}
		args = append(args, arg)
	}
	var outer types.Type
	if ref.Outer != nil {
		c.refLHSOuter = inner
		outer = c.resolveType(ref.Outer)
		c.refLHSOuter = false
		if outer.K == types.Invalid {
			return outer
		}
	} else if k := c.enclosingSubclass(cls.Outer); k != nil && k != cls.Outer && !(c.classLitLHS && strings.Contains(ref.Name, ".")) {
		// In a subclass's code, with the arguments of its supertype:
		// ClauseData in an UnbiasedSelectImplementation<R> :
		// SelectImplementation<R> is a SelectImplementation<R>.ClauseData.
		// Left of ::, A.Inner needs A's arguments there too.
		outer = k.This()
	} else {
		// In the outer class's code, where its type parameters are.
		// G.I written qualified needs G's own arguments even in G's code;
		// those of G's outer classes are taken as in scope (A.B in G<T>
		// for G<T>.A.B).
		qualified := strings.Contains(ref.Name, ".")
		outerOwn := len(cls.Outer.TypeParams) - cls.Outer.OuterParams
		for i, p := range cls.TypeParams[own+extra:] {
			if c.typeParamInScope(p) && !(qualified && i < outerOwn) {
				continue
			}
			if ref == c.bareRef && bareRef(ref) && inLocal(cls) {
				// x is G.I of a local G<T>, a bare type K2 doesn't infer.
				star := types.GenericType(cls, slices.Repeat([]types.Arg{{V: types.Star}}, len(cls.TypeParams)))
				c.errorf(ref.P, "NO_TYPE_ARGUMENTS_ON_RHS", "%s expected for %s; use %s if you don't want to pass type arguments", countArgs(len(cls.TypeParams)), types.ClassType(cls), star)
			} else if strings.Contains(ref.Name, ".") { // G.I for G<T>.I
				c.errorf(ref.P, "WRONG_NUMBER_OF_TYPE_ARGUMENTS", "%s expected for class %s", countArgs(cls.OuterParams), cls.Outer.DisplayName())
			} else if c.aliasCaptures(capturedParams(cls.TypeParams[own+extra:], c.typeParamInScope)) {
			} else {
				c.errorf(ref.P, "OUTER_CLASS_ARGUMENTS_REQUIRED", "type arguments of the outer class of %s are needed here: write %s<...>.%s", cls.DisplayName(), cls.Outer.DisplayName(), ref.Name)
			}
			return types.InvalidType
		}
		outer = cls.Outer.This()
	}
	sup, ok := c.outerAs(outer, cls.Outer)
	if !ok {
		c.errorf(ref.P, "UNRESOLVED_REFERENCE", "%s is not an inner class of %s", ref.Name, outer)
		return types.InvalidType
	}
	for i := range cls.TypeParams[own+extra:] {
		args = append(args, sup.A.Get(extra+i))
	}
	t := types.GenericType(cls, args)
	if !c.noBoundChecks {
		c.checkBoundsOf(t, ref, own+extra)
	}
	if inner {
		c.lhsArgsWarning(cls, ref, t)
	}
	return c.nullable(t, ref)
}

// innerChainLen is the number of classes of inner class cls and its outer
// classes through inner classes, cls's own included.
func innerChainLen(cls *types.ClassSym) int {
	n := 1
	for k := cls; k.Inner && k.Outer != nil; k = k.Outer {
		n++
	}
	return n
}

// ownArgsType is the type of inner class cls of ref, a callable
// reference's left side, with ref's own type arguments, own of them, and
// error types for its outer classes'.
func (c *Checker) ownArgsType(cls *types.ClassSym, ref *syntax.TypeRef, own int) types.Type {
	inner := c.refLHS
	c.refLHS = false
	defer func() { c.refLHS = inner }()
	args := make([]types.Arg, 0, len(cls.TypeParams))
	for i, a := range ref.Args[:own] {
		arg := types.Arg{V: a.Variance}
		if a.Variance != types.Star {
			if arg.T = c.resolveType(a.Type); arg.T.K == types.Invalid {
				return arg.T
			}
			c.projection(a, cls.TypeParams[i], cls)
		}
		args = append(args, arg)
	}
	for range cls.TypeParams[own:] {
		args = append(args, types.Arg{T: types.InvalidType})
	}
	return c.nullable(types.GenericType(cls, args), ref)
}

// funCaptured returns the type parameters that local class k, not an
// inner class, captures of the functions around it, if it captures only
// those: those a type of it on a callable reference's left side takes as
// in scope (see applyTypeArgs).
func funCaptured(k *types.ClassSym) []*types.TypeParamSym {
	if k == nil || k.Inner {
		return nil
	}
	_, hidden := localOwnParams(k)
	if len(hidden) == 0 {
		return nil
	}
	out := make([]*types.TypeParamSym, 0, len(hidden))
	for _, a := range hidden {
		p := a.T.Param()
		if p == nil {
			return nil
		}
		if _, ok := p.Owner.(*types.ClassSym); ok {
			return nil
		}
		out = append(out, p)
	}
	return out
}

// nestedOuterArgs returns the outermost segment of ref, the type of inner
// class cls on a callable reference's left side, that has type arguments
// but names a class outside cls's chain of inner classes, as Outer<A> of
// Outer<A>.Nested.Inner for a class Nested nested in Outer, or nil.
func (c *Checker) nestedOuterArgs(cls *types.ClassSym, ref *syntax.TypeRef) *syntax.TypeRef {
	chain := map[*types.ClassSym]bool{cls: true}
	for k := cls; k.Inner && k.Outer != nil; k = k.Outer {
		chain[k.Outer] = true
	}
	var out *syntax.TypeRef
	for seg := ref; seg != nil; seg = seg.Outer {
		k := c.lookupClass(seg.Name)
		if k == nil {
			return nil
		}
		if !chain[k] && seg.Args != nil {
			out = seg
		}
	}
	return out
}

// dropArgsFrom returns a copy of ref without the type arguments of
// segment seg and those of the segments before it.
func dropArgsFrom(ref, seg *syntax.TypeRef) *syntax.TypeRef {
	r := *ref
	if ref == seg {
		r.Args, r.ArgsP = nil, syntax.Pos{}
		seg = nil
	}
	if ref.Outer != nil {
		if seg == nil {
			seg = ref.Outer
		}
		r.Outer = dropArgsFrom(ref.Outer, seg)
	}
	return &r
}

// segmentsFit reports whether each class of the type of an inner class
// of a generic class, Outer<A>.Inner<B>, has as many type arguments as
// type parameters of its own.
func (c *Checker) segmentsFit(ref *syntax.TypeRef) bool {
	cls := c.lookupClass(ref.Name)
	if cls == nil {
		return true
	}
	// The classes whose type parameters cls has: those of the type
	// arguments that may be misplaced.
	chain := map[*types.ClassSym]bool{cls: true}
	for k := cls; k.Inner && k.Outer != nil; k = k.Outer {
		chain[k.Outer] = true
	}
	for k := range chain {
		if _, hidden := localOwnParams(k); hidden != nil && funCaptured(k) == nil {
			// A local class that captures type parameters of a class,
			// whose type arguments kotlinc wants all of.
			return true
		}
	}
	for seg := ref; seg != nil; seg = seg.Outer {
		k := c.lookupClass(seg.Name)
		if k == nil {
			return true // reported as unresolved
		}
		if !chain[k] && seg.Args != nil {
			// Outer<A>.Nested.Inner, for a class nested in Outer: the
			// arguments are an error.
			return true
		}
		if seg.Outer == nil {
			// The outermost class with type parameters must be written:
			// Inner<A, B> in Outer's code is an error.
			levels := 0
			for o := k; o.Inner && o.Outer != nil; o = o.Outer {
				levels++
			}
			if strings.Count(seg.Name, ".") < levels {
				return true
			}
		}
	}
	for seg := ref; seg != nil; seg = seg.Outer {
		k := c.lookupClass(seg.Name)
		if k == nil {
			return true // reported as unresolved
		}
		k.Ensure()
		own := len(k.TypeParams) - len(funCaptured(k))
		if k.Inner {
			if own -= k.OuterParams; seg.Outer == nil && k.OuterParams > 0 {
				return false
			}
		}
		if len(seg.Args) != own {
			return false
		}
	}
	return true
}

// flatInnerType resolves the type of inner class cls on a callable
// reference's left side, whose classes' type arguments don't fit them, as
// kotlinc does with a warning: all of them, the innermost class's first,
// for the type parameters of cls and its outer classes, so that
// Outer<C, B, A>.Middle.Inner and Outer<A>.Middle.Inner<C, B> are
// Outer<A>.Middle<B>.Inner<C>.
func (c *Checker) flatInnerType(cls *types.ClassSym, ref *syntax.TypeRef) (types.Type, bool) {
	var flat []*syntax.TypeArg
	for seg := ref; seg != nil; seg = seg.Outer {
		flat = append(flat, seg.Args...)
	}
	// The type parameters of the functions around a local class it
	// captures, last, are themselves.
	top := cls
	for ; top.Inner && top.Outer != nil; top = top.Outer {
	}
	var captured []*types.TypeParamSym
	for _, p := range funCaptured(top) {
		// An inner class of a local class doesn't have them.
		if slices.Contains(cls.TypeParams, p) {
			captured = append(captured, p)
		}
	}
	if len(flat)+len(captured) != len(cls.TypeParams) {
		return types.InvalidType, false
	}
	defer func(old bool) { c.refLHS = old }(c.refLHS)
	c.refLHS = false
	args := make([]types.Arg, len(flat), len(cls.TypeParams))
	for i, a := range flat {
		args[i] = types.Arg{V: a.Variance}
		if a.Variance != types.Star {
			if args[i].T = c.resolveType(a.Type); args[i].T.K == types.Invalid {
				return args[i].T, true
			}
		}
	}
	for _, p := range captured {
		args = append(args, types.Arg{T: types.ParamType(p)})
	}
	t := types.GenericType(cls, args)
	if !c.noBoundChecks {
		c.checkBounds(t, ref)
	}
	return c.nullable(t, ref), true
}

// outerAs returns outer, the type written before an inner class's name, as
// a type of k, the inner class's outer class. k is outer's class or one of
// its supertypes, or an inner class of one without type parameters of its
// own: Foo<String>.Inner for Foo<String>.Inner.Deeper<A>.
func (c *Checker) outerAs(outer types.Type, k *types.ClassSym) (types.Type, bool) {
	if sup, ok := c.asSuper(outer, k); ok {
		return sup, true
	}
	if !k.Inner || k.Outer == nil || len(k.TypeParams) != k.OuterParams {
		return types.Type{}, false
	}
	sup, ok := c.outerAs(outer, k.Outer)
	if !ok {
		return types.Type{}, false
	}
	args := make([]types.Arg, len(k.TypeParams))
	for i := range args {
		args[i] = sup.A.Get(i)
	}
	return types.GenericType(k, args), true
}

// aliasOuter returns the outer class type that typealias a, which
// expands to inner class n, fixes: Generic<Int> for typealias GIntI =
// Generic<Int>.Inner. It returns InvalidType where the alias has type
// parameters, whose arguments the receiver gives, or the expansion
// doesn't have the outer's arguments.
func (c *Checker) aliasOuter(a *types.AliasSym, n *types.ClassSym) types.Type {
	if len(a.TypeParams) > 0 || !a.Resolved {
		return types.InvalidType
	}
	return innerOuter(a.Type, n)
}

// innerOuter returns the outer class type that type t of inner class n
// has, Generic<Int> of Generic<Int>.Inner, or InvalidType where t isn't
// one with the outer's arguments or they aren't known.
func innerOuter(t types.Type, n *types.ClassSym) types.Type {
	if t.K != types.Class || t.C != n || !n.Inner || n.OuterParams == 0 || t.A == nil || t.A.Len() != len(n.TypeParams) || t.HasVars() {
		return types.InvalidType
	}
	own := len(n.TypeParams) - n.OuterParams
	return types.GenericType(n.Outer, t.A.List[own:])
}

// wrongAliasOuter reports outer type rt that can't construct inner class
// n through the typealias whose expansion fixes outer type ot, with
// kotlinc's error, and whether it did.
func (c *Checker) wrongAliasOuter(name string, p syntax.Pos, ot, rt types.Type) bool {
	if ot.K == types.Invalid || rt.K == types.Invalid || c.subtype(rt.NonNull(), ot) {
		return false
	}
	c.errorf(p, "UNRESOLVED_REFERENCE_WRONG_RECEIVER", "unresolved reference: %s, which needs a receiver of type %s", name, ot)
	return true
}

// aliasOuterFits reports whether outer type rt can construct the inner
// class n through typealias a: x.GIntI() needs an x that is a
// Generic<Int>.
func (c *Checker) aliasOuterFits(a *types.AliasSym, n *types.ClassSym, rt types.Type) bool {
	ot := c.aliasOuter(a, n)
	return ot.K == types.Invalid || c.subtype(rt.NonNull(), ot)
}

// bareRef reports whether type ref is written without type arguments,
// its outer classes too: Outer.Inner.
func bareRef(ref *syntax.TypeRef) bool {
	for r := ref; r != nil; r = r.Outer {
		if r.Args != nil {
			return false
		}
	}
	return true
}

// inLocal reports whether cls is a local class or in one.
func inLocal(cls *types.ClassSym) bool {
	for k := cls; k != nil; k = k.Outer {
		if k.Local {
			return true
		}
	}
	return false
}

// enumEntryType reports kotlinc's error for type ref if it names an entry
// of an enum class, E.A: an is check's IS_ENUM_ENTRY, or else
// ENUM_ENTRY_AS_TYPE.
func (c *Checker) enumEntryType(ref *syntax.TypeRef) bool {
	i := strings.LastIndexByte(ref.Name, '.')
	if i < 0 {
		return false
	}
	cls := c.lookupClass(ref.Name[:i])
	if cls == nil {
		return false
	}
	if cls.Ensure(); !slices.Contains(cls.Entries, ref.Name[i+1:]) {
		return false
	}
	if ref == c.isRef {
		c.errorf(ref.P, "IS_ENUM_ENTRY", "'is' over enum entry is prohibited, use comparison instead")
	} else {
		c.errorf(ref.P, "ENUM_ENTRY_AS_TYPE", "use of enum entry names as types is prohibited, use enum type instead")
	}
	return true
}

// capturedParams renders the type parameters ps that aren't in scope, of
// an inner class's outer classes, as kotlinc lists them: "'T' defined in
// 'C'".
func capturedParams(ps []*types.TypeParamSym, inScope func(*types.TypeParamSym) bool) string {
	var out []string
	for _, p := range ps {
		if inScope(p) {
			continue
		}
		s := fmt.Sprintf("'%s'", p.Name)
		if k, ok := p.Owner.(*types.ClassSym); ok {
			s += fmt.Sprintf(" defined in '%s'", k.DisplayName())
		}
		out = append(out, s)
	}
	return strings.Join(out, ", ")
}

// countSegmentArgs returns the number of type arguments that the classes
// of ref, A<B>.C<D>, have in all.
func countSegmentArgs(ref *syntax.TypeRef) int {
	n := 0
	for seg := ref; seg != nil; seg = seg.Outer {
		n += len(seg.Args)
	}
	return n
}

// argsOnPackage reports the type arguments on the package segments of
// ref's outer types, and returns the innermost such segment, or nil. As
// K2 2.5 has it, those of the package right before the first class are
// an error, p.q<Int>.C, and those of an enclosing package only a warning,
// p<Int>.q.C (ForbidUselessTypeArgumentsIn26 is off).
func (c *Checker) argsOnPackage(ref *syntax.TypeRef) *syntax.TypeRef {
	segs := []*syntax.TypeRef{ref}
	for o := ref.Outer; o != nil; o = o.Outer {
		segs = append(segs, o)
	}
	var pkg *syntax.TypeRef
	for i := len(segs) - 1; i >= 1; i-- {
		o := segs[i]
		if !c.u.isPackage(o.Name) || c.lookupClass(o.Name) != nil || c.lookupAlias(o.Name) != nil {
			break
		}
		if len(o.Args) == 0 {
			continue
		}
		p := o.ArgsP
		if p == (syntax.Pos{}) {
			p = o.P
		}
		// The next name, of the segment within: a package, or a class.
		next, _, _ := strings.Cut(strings.TrimPrefix(segs[i-1].Name, o.Name+"."), ".")
		if c.u.isPackage(o.Name + "." + next) {
			c.warnf(p, "TYPE_ARGUMENTS_NOT_ALLOWED_WARNING", "type arguments are not allowed for packages"+ktlc390)
		} else {
			c.errorf(p, "TYPE_ARGUMENTS_NOT_ALLOWED", "type arguments are not allowed for packages")
		}
		c.resolveSegmentArgs(o.Args)
		pkg = o
	}
	return pkg
}

// resolveSegmentArgs resolves the type arguments written on a package
// segment, which are then left out, for their errors: K2 resolves them,
// and reports p<Unresolved>.q.C unresolved.
func (c *Checker) resolveSegmentArgs(args []*syntax.TypeArg) {
	for _, a := range args {
		if a.Type != nil {
			c.resolveType(a.Type)
		}
	}
}

// cutOuter returns a copy of ref without the outer type seg and those
// it is in: the packages of a qualified name, whose type arguments are
// left out.
func cutOuter(ref, seg *syntax.TypeRef) *syntax.TypeRef {
	r := *ref
	if ref.Outer == seg {
		r.Outer = nil
	} else if ref.Outer != nil {
		r.Outer = cutOuter(ref.Outer, seg)
	}
	return &r
}

// wrongOuterAlias reports x.TA() of a typealias TA, in scope, of an inner
// class whose outer class rt isn't one of, as for typealias TA =
// Inner.InnerInner and an Outer x: K2 resolves the alias's constructor,
// inapplicable to the receiver.
func (c *Checker) wrongOuterAlias(p syntax.Pos, name string, rt types.Type) bool {
	a := c.lookupAlias(name)
	if a == nil {
		return false
	}
	n := c.aliasClass(a)
	if n == nil || n.External || !n.Inner || n.Outer == nil || rt.K == types.Invalid {
		return false
	}
	if cls := c.classOf(rt.NonNull()); cls == nil || cls.IsSubclassOf(n.Outer) {
		return false
	}
	c.errorf(p, "UNRESOLVED_REFERENCE_WRONG_RECEIVER", "candidate 'constructor(): %s' is inapplicable because of a receiver type mismatch. Actual receiver type is '%s'.", n.DisplayName(), rt)
	return true
}

// innermostRecv returns the type of the innermost implicit receiver, or
// InvalidType if there is none.
func (c *Checker) innermostRecv() types.Type {
	if n := len(c.recvs); n > 0 {
		return c.recvs[n-1].sym.Type
	}
	if c.this != nil {
		return c.this.Type
	}
	return types.InvalidType
}
