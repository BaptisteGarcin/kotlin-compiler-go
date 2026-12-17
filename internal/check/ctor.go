package check

import (
	"slices"

	"github.com/barteo/kotlin-compiler-go/internal/syntax"
	"github.com/barteo/kotlin-compiler-go/internal/types"
)

// userCtors returns the constructors of one of the program's classes: the
// primary constructor, if the class has one, then the secondary ones.
func userCtors(cls *types.ClassSym) []*types.FunSym {
	var out []*types.FunSym
	if cls.Ctor != nil {
		out = append(out, cls.Ctor)
	}
	return append(out, cls.Ctors...)
}

// ctorVisibility returns the visibility of a constructor of the program.
func ctorVisibility(f *types.FunSym) syntax.Visibility {
	switch d := f.Decl.(type) {
	case *syntax.ClassDecl:
		return d.CtorMods.Visibility
	case *syntax.SecondaryCtor:
		return d.Visibility
	}
	return syntax.Public
}

// visibleCtors returns the constructors of one of the program's classes
// that code here can call: a private or protected one only in the class,
// and the classes nested in it.
func (c *Checker) visibleCtors(cls *types.ClassSym) []*types.FunSym {
	all := userCtors(cls)
	for k := c.cls; k != nil; k = k.Outer {
		if k == cls {
			return all
		}
	}
	var out []*types.FunSym
	for _, f := range all {
		vis := ctorVisibility(f)
		// A protected constructor is only for the subclasses' super(...)
		// calls, which don't look here.
		if vis != syntax.Private && vis != syntax.Protected {
			out = append(out, f)
		}
	}
	return out
}

// resolveSecondaries declares a class's secondary constructors, with the
// errors that don't need their bodies.
func (c *Checker) resolveSecondaries(d *syntax.ClassDecl) {
	cls := d.Sym
	secs := d.Secondaries()
	if len(secs) == 0 {
		return
	}
	switch {
	case d.Interface:
		c.errorf(secs[0].P, "CONSTRUCTOR_IN_INTERFACE", "an interface may not have a constructor")
		return
	case d.Object || d.EnumEntry:
		// Each one, as K2, which still checks it (see objectSecondaries).
		// An enum entry's body is an object too.
		for _, sc := range secs {
			c.errorf(sc.P, "CONSTRUCTOR_IN_OBJECT", "constructors are not allowed for objects")
		}
		return
	}
	// The constructors by erased parameters, to report conflicts.
	seen := map[string]syntax.Pos{}
	reported := map[string]bool{}
	// The keys of the hidden ones: deprecated with level HIDDEN, which
	// don't conflict with the others, as with kotlinc, but clash on the JVM.
	hidden := map[string]bool{}
	// The Kotlin parameter types of each: constructors that erase alike
	// but differ in them, (() -> Unit) and (() -> String), aren't
	// conflicting overloads but clash on the JVM, as kotlinc's backend
	// reports.
	first := map[string]*types.FunSym{}
	if cls.Ctor != nil {
		seen[paramKey(cls.Ctor)] = d.P
		hidden[paramKey(cls.Ctor)] = cls.Ctor.Hidden
		first[paramKey(cls.Ctor)] = cls.Ctor
	}
	for _, sc := range secs {
		if sc.Serial != nil {
			continue // see serialFill
		}
		f := &types.FunSym{Name: "<init>", Owner: cls, Ret: cls.This(), Resolved: true, Decl: sc, Hidden: sc.Hidden(),
			Private: privateCtor(d, &sc.Modifiers)}
		sc.Sym = f
		if sc.External {
			c.errorf(sc.ExternalP, "WRONG_MODIFIER_TARGET", "modifier 'external' is not applicable to 'constructor'")
		}
		c.tparams = cls.TypeParams
		names := map[string]bool{}
		for _, p := range sc.Params {
			if names[p.Name] {
				c.errorf(p.P, "REDECLARATION", "conflicting declarations: %s", p.Name)
			}
			names[p.Name] = true
			p.Sym = c.paramSym(p, c.resolveType(p.Type), p)
			f.Params = append(f.Params, p.Sym)
		}
		c.tparams = nil
		c.checkVarargs(sc.Params)
		if d.Enum && sc.Explicit && sc.Visibility != syntax.Private {
			c.errorf(sc.P, "NON_PRIVATE_CONSTRUCTOR_IN_ENUM", "constructor must be private in enum class")
		}
		if k := paramKey(f); seen[k] != (syntax.Pos{}) {
			switch {
			case hidden[k] || f.Hidden:
				c.errorf(sc.P, "CONFLICTING_JVM_DECLARATIONS", "platform declaration clash: constructor%s", k)
			case first[k] != nil && !c.sameParamTypes(first[k], f):
				// Not conflicting overloads: ctorClashes reports the clash.
			default:
				if !reported[k] {
					reported[k] = true
					c.errorf(seen[k], "CONFLICTING_OVERLOADS", "conflicting overloads: constructor%s", k)
				}
				c.errorf(sc.P, "CONFLICTING_OVERLOADS", "conflicting overloads: constructor%s", k)
			}
		} else {
			seen[k], hidden[k], first[k] = sc.P, f.Hidden, f
		}
		cls.Ctors = append(cls.Ctors, f)
	}
}

// superCtorCands returns the constructors of cls's superclass that its
// secondary constructors can call, as superCands does, with the
// superclass's type arguments given, the supertype's: super(x, 1) for
// B<T1, T2> passes x to a Y of B<X, Y> as a T2, which isn't inferred.
// They are still the call's own type parameters, as written ones are:
// (X, String) is more specific than (X, Y).
func superCtorCands(cls *types.ClassSym) []callee {
	cands := superCands(cls)
	sc := cls.Super
	for _, t := range cls.Supers {
		if t.K != types.Class || t.C != sc || t.A.Len() != len(sc.TypeParams) || len(sc.TypeParams) == 0 {
			continue
		}
		recv := types.Subst{}
		for i, tp := range sc.TypeParams {
			recv[tp] = t.A.Get(i)
		}
		for i := range cands {
			cands[i].given = recv
		}
	}
	return cands
}

// superCands returns the constructors of cls's superclass that its
// constructors can call.
func superCands(cls *types.ClassSym) []callee {
	sc := cls.Super
	var cands []callee
	if sc == nil {
		return nil // java.lang.Object, without a JDK
	}
	tps, recv := sc.TypeParams, types.Subst(nil)
	if own := len(sc.TypeParams) - sc.OuterParams; sc.OuterParams > 0 {
		// An inner class's outer type parameters are those of the
		// supertype, which the subclass's outer class extends: T of
		// GI() in inner class HI : GI() of H : G<String>.
		for _, t := range cls.Supers {
			if t.K == types.Class && t.C == sc && t.A.Len() == len(sc.TypeParams) {
				tps, recv = sc.TypeParams[:own], types.Subst{}
				for i, tp := range sc.TypeParams[own:] {
					recv[tp] = t.A.Get(own + i)
				}
			}
		}
	}
	if !sc.External {
		for _, f := range userCtors(sc) {
			cands = append(cands, callee{f: f, tparams: tps, recv: recv})
		}
		return cands
	}
	for _, f := range sc.Ctors {
		cands = append(cands, callee{f: f, tparams: append(tps[:len(tps):len(tps)], f.TypeParams...), recv: recv})
	}
	return cands
}

// checkSecondaries checks a class's secondary constructors: the
// constructor each one calls, default values and the body.
func (c *Checker) checkSecondaries(d *syntax.ClassDecl) {
	if d.Object || d.EnumEntry {
		c.objectSecondaries(d)
		return
	}
	cls := d.Sym
	secs := d.Secondaries()
	resolved := map[*syntax.SecondaryCtor]bool{} // this(...) calls resolved without errors
	for _, sc := range secs {
		if sc.Sym == nil || sc.Serial != nil {
			continue // reported by resolveSecondaries, or the serialization plugin's
		}
		c.checkDefaults(sc.Params, cls, sc.Sym)
		params := func() *scope {
			s := &scope{}
			for _, p := range sc.Sym.Params {
				s.declare(p)
			}
			return s
		}
		x := sc.Delegation
		var argNarrows []narrow // the delegation call's smart casts, which the body has
		if d.Enum && x != nil && !sc.ToThis {
			c.errorf(x.P, "DELEGATION_SUPER_CALL_IN_ENUM_CONSTRUCTOR", "call to super is not allowed in enum constructor")
		}
		switch {
		case d.HasPrimary && (x == nil || !sc.ToThis) && !d.Expect:
			c.errorf(sc.P, "PRIMARY_CONSTRUCTOR_DELEGATION_CALL_EXPECTED", "primary constructor call expected")
			if x != nil {
				c.state = state{scope: params(), tparams: cls.TypeParams}
				if cands := superCtorCands(cls); cls.Super != nil && len(cands) > 0 {
					// K2 still resolves super(...) against the
					// superclass's constructors: super(x) of a @JvmRecord
					// class is Record()'s TOO_MANY_ARGUMENTS.
					c.state.staticCls = cls
					c.lookupCls = cls
					x.Ctor = cls.Super
					want := noWant
					if sup, ok := c.asSuper(cls.This(), cls.Super); ok {
						want = sup
					}
					c.resolve(x, cands, want, nil)
					c.lookupCls = nil
				} else {
					c.args(x, nil)
				}
			}
			sc.Delegation = nil
		case d.Enum && !sc.ToThis:
			// It calls Enum's constructor, with the entry's name and
			// ordinal.
			if x != nil {
				c.state = state{scope: params(), tparams: cls.TypeParams}
				c.args(x, nil)
			}
			sc.Delegation = nil
		case !sc.ToThis && cls.Super == nil:
			// Without a JDK, java.lang.Object has no class: the
			// constructor calls its constructor, which takes nothing.
			if x != nil && len(x.Args) > 0 {
				c.errorf(x.P, "TOO_MANY_ARGUMENTS", "too many arguments for public constructor Any()")
			}
			sc.Delegation = nil
		default:
			implicit := x == nil
			if implicit {
				id := &syntax.Ident{Name: "super"}
				id.P = sc.P
				x = &syntax.Call{Fun: id}
				x.P = sc.P
				sc.Delegation = x
			}
			c.state = state{scope: params(), tparams: cls.TypeParams, staticCls: cls}
			c.inAnon(cls)
			c.lookupCls = cls // its nested classes
			var cands []callee
			if sc.ToThis {
				x.Ctor = cls
				// The class's type parameters are its own in this(...),
				// not inferred. The constructor itself is a candidate too,
				// this() in constructor() being a cycle, but not for a call
				// with a lambda if its parameters' types mention them, as
				// kc would take the lambda for one: constructor(x: T2) and
				// this({ x }).
				lambda := slices.ContainsFunc(x.Args, func(a syntax.Expr) bool { _, ok := a.(*syntax.Lambda); return ok })
				var own types.Subst
				if len(cls.TypeParams) > 0 {
					own = types.Subst{}
					for _, tp := range cls.TypeParams {
						own[tp] = types.Arg{T: types.ParamType(tp)}
					}
				}
				for _, f := range userCtors(cls) {
					if f != sc.Sym || !lambda || !slices.ContainsFunc(f.Params, func(p *types.VarSym) bool { return p.Type.HasParams() }) {
						cands = append(cands, callee{f: f, given: own})
					}
				}
				if c.superCallNoPrimary[d] {
					// The primary constructor kotlinc's class still has:
					// this() is ambiguous with a constructor().
					f := &types.FunSym{Name: "<init>", Owner: cls, Ret: cls.This(), Resolved: true, Decl: d}
					cands = append(cands, callee{f: f, given: own})
				}
			} else {
				x.Ctor = cls.Super
				cands = superCtorCands(cls)
			}
			if implicit && !hasNoArgCtor(slices.DeleteFunc(slices.Clone(cands), func(cl callee) bool { return !c.superCtorVisible(cl.f) })) {
				// None that can be called without arguments, or none
				// visible here, as K2's private constructor().
				c.errorf(sc.P, "EXPLICIT_DELEGATION_CALL_REQUIRED", "explicit 'this' or 'super' call is required: there is no constructor in the superclass that can be called without arguments")
				sc.Delegation = nil
				break
			}
			if len(cands) == 0 {
				c.errorf(x.P, "INVISIBLE_REFERENCE", "%s has no constructor that can be called here", x.Ctor.DisplayName())
				c.args(x, nil)
				sc.Delegation = nil
				break
			}
			if !sc.ToThis && implicit && !c.hasSuperOuter(cls, x) {
				// An inner superclass without its outer instance.
				c.errorf(sc.P, "EXPLICIT_DELEGATION_CALL_REQUIRED", "explicit 'this' or 'super' call is required: there is no constructor in the superclass that can be called without arguments")
				sc.Delegation = nil
				break
			}
			if !sc.ToThis && !c.superOuter(cls, x) {
				sc.Delegation = nil
				break
			}
			// The superclass's type arguments are the supertype's:
			// super() for O<Comparable<*>> is O<Comparable<*>>'s.
			want := noWant
			if sup, ok := c.asSuper(cls.This(), cls.Super); ok && !sc.ToThis {
				want = sup
			}
			n := len(c.errs)
			c.delegCall = x
			c.resolve(x, cands, want, nil)
			if sc.ToThis && len(c.errs) == n {
				resolved[sc] = true
			}
			argNarrows = delegationNarrows(c.scope)
			if !sc.ToThis && cls.Super.Local {
				c.localConstructed(cls.Super) // the class passes its superclass's captures
			}
		}
		c.lookupCls = nil
		if sc.Body != nil {
			c.state = state{scope: params(), cls: cls, this: newThis(cls), fn: sc.Sym, retType: types.UnitType, retAllowed: true,
				tparams: cls.TypeParams, init: true}
			c.scope.narrows = argNarrows
			c.inAnon(cls)
			c.block(sc.Body, noWant, false)
		}
	}
	// A constructor can't call itself through this(...), directly or not,
	// nor call one that does: kotlinc reports every constructor whose
	// chain of this(...) calls ends in a cycle.
	for _, sc := range secs {
		seen := map[*syntax.SecondaryCtor]bool{}
		for t := sc; t != nil && t.ToThis && resolved[t] && t.Delegation != nil && t.Delegation.Sym != nil; {
			seen[t] = true
			next, _ := t.Delegation.Sym.Decl.(*syntax.SecondaryCtor)
			if seen[next] {
				c.errorf(sc.P, "CYCLIC_CONSTRUCTOR_DELEGATION_CALL", "there's a cycle in the delegation calls chain")
				break
			}
			t = next
		}
	}
}

// hasNoArgCtor reports whether one of the constructors can be called
// without arguments.
// superCtorVisible reports whether a subclass's constructor here may
// call superclass constructor f: not a private one of the program's
// whose class it isn't nested in.
func (c *Checker) superCtorVisible(f *types.FunSym) bool {
	if o := f.Owner; o != nil && !o.External && ctorVisibility(f) == syntax.Private && !c.canSee(syntax.Private, o, "") {
		return false
	}
	return c.funVisible(f)
}

func hasNoArgCtor(cands []callee) bool {
	for _, cl := range cands {
		ok := true
		for _, p := range cl.f.Params {
			ok = ok && (p.Default || p.Vararg)
		}
		if ok {
			return true
		}
	}
	return false
}

// objectSecondaries checks the secondary constructors of an object, which
// aren't its constructors (CONSTRUCTOR_IN_OBJECT), as K2 still does: their
// default values, a this(...) call, which nothing resolves (with
// arguments, none of the object's constructors applies either), and
// their bodies.
func (c *Checker) objectSecondaries(d *syntax.ClassDecl) {
	cls := d.Sym
	for _, sc := range d.Secondaries() {
		if sc.Serial != nil {
			continue
		}
		f := &types.FunSym{Name: "<init>", Owner: cls, Ret: cls.This(), Resolved: true, Decl: sc}
		c.state = state{scope: &scope{}}
		for _, p := range sc.Params {
			p.Sym = c.paramSym(p, c.resolveType(p.Type), p)
			f.Params = append(f.Params, p.Sym)
		}
		c.checkDefaults(sc.Params, cls, f)
		params := func() *scope {
			s := &scope{}
			for _, p := range f.Params {
				s.declare(p)
			}
			return s
		}
		if x := sc.Delegation; x != nil {
			c.state = state{scope: params(), staticCls: cls}
			if sc.ToThis {
				c.errorf(x.Fun.Pos(), "UNRESOLVED_REFERENCE", "unresolved reference: this")
				if len(x.Args) > 0 {
					c.errorf(x.Fun.Pos(), "NONE_APPLICABLE", "none of the constructors of %s is applicable: an object has none", cls.DisplayName())
				}
			}
			c.args(x, nil)
			sc.Delegation = nil
		}
		if sc.Body != nil {
			c.state = state{scope: params(), cls: cls, this: newThis(cls), fn: f, retType: types.UnitType, retAllowed: true, init: true}
			c.inAnon(cls)
			c.block(sc.Body, noWant, false)
		}
	}
	c.state = state{}
}

// sameParamTypes reports whether constructors f and g take parameters of
// the same Kotlin types.
func (c *Checker) sameParamTypes(f, g *types.FunSym) bool {
	if len(f.Params) != len(g.Params) {
		return false
	}
	for i, p := range f.Params {
		if q := g.Params[i]; p.Vararg != q.Vararg || !c.sameType(p.Type, q.Type) {
			return false
		}
	}
	return true
}
