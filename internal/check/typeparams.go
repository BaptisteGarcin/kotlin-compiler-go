package check

import (
	"strings"

	"github.com/barteo/kotlin-compiler-go/internal/syntax"
	"github.com/barteo/kotlin-compiler-go/internal/types"
)

// lookupTypeParam finds a type parameter in scope by name.
func (c *Checker) lookupTypeParam(name string) *types.TypeParamSym {
	for _, p := range c.tparams {
		if p.Name == name {
			return p
		}
	}
	// An object expression's or a local class's signatures see the
	// enclosing code's, class Local(val x: T) in fun <T> f(), and so do
	// their inner classes'.
	for k := c.lookupCls; k != nil && (k.Anonymous || k.Inner || k.Local); k = k.Outer {
		for _, p := range c.anon[k].tparams {
			if p.Name == name {
				return p
			}
		}
	}
	return nil
}

// redeclaredTypeParam reports whether type parameter tp, in scope, has a
// name that another type parameter of its declaration has too.
func (c *Checker) redeclaredTypeParam(tp *types.TypeParamSym) bool {
	for _, p := range c.tparams {
		if p != tp && p.Name == tp.Name && p.Owner == tp.Owner {
			return true
		}
	}
	return false
}

// declareTypeParams creates the symbols for declared type parameters.
func (c *Checker) declareTypeParams(decls []*syntax.TypeParam, owner any, allowVariance bool) []*types.TypeParamSym {
	var out []*types.TypeParamSym
	for i, d := range decls {
		// Each of them, as K2 reports them.
		for j, e := range decls {
			if j != i && e.Name == d.Name {
				c.errorf(d.P, "REDECLARATION", "conflicting declarations: %s", d.Name)
				break
			}
		}
		if d.Variance != types.Inv && !allowVariance {
			c.errorf(d.P, "VARIANCE_ON_TYPE_PARAMETER_NOT_ALLOWED", "variance annotations are only allowed for type parameters of classes")
		}
		d.Sym = &types.TypeParamSym{Name: d.Name, Var: d.Variance, Index: i, Owner: owner, Reified: d.Reified, OnlyInput: d.OnlyInput}
		for _, a := range d.Annotations {
			// As imported: @OnlyInputTypes for kotlin.internal's.
			if !d.Sym.OnlyInput && strings.HasSuffix(a.Name, "OnlyInputTypes") {
				if cls := c.lookupClass(a.Name); cls != nil && cls.Name == "kotlin/internal/OnlyInputTypes" {
					d.Sym.OnlyInput = true
				}
			}
		}
		if d.Reified {
			_, fn := owner.(*types.FunSym)
			if _, alias := owner.(*types.AliasSym); !fn && !alias { // an alias's: see declareAlias
				c.errorf(d.P, "REIFIED_TYPE_PARAMETER_NO_INLINE", "only type parameters of inline functions can be reified")
			}
		}
		out = append(out, d.Sym)
	}
	return out
}

// resolveBounds resolves the bounds of type parameters, with the
// parameters themselves in scope: T : Comparable<T>.
func (c *Checker) resolveBounds(decls []*syntax.TypeParam) {
	// A bound is checked against its own parameters' bounds once they
	// are all set: T : Enum<T> needs T's bound to check Enum<T>.
	saved := c.noBoundChecks
	c.noBoundChecks = true
	var dnn []boundDNN
	savedDNN := c.boundDefNotNull
	c.boundDefNotNull = &dnn
	refs := map[*syntax.TypeParam][]*syntax.TypeRef{} // the TypeRef of each bound in Bounds
	if savedUnresolved := c.unresolvedBounds; c.richErrors() {
		c.unresolvedBounds = map[*types.TypeParamSym]bool{}
		for _, d := range decls {
			c.unresolvedBounds[d.Sym] = true
		}
		defer func() { c.unresolvedBounds = savedUnresolved }()
	}
	for _, d := range decls {
		d.Sym.Bounds = nil
		for _, ref := range d.Bounds {
			if ref.Ret != nil && (ref.Recv != nil || ref.Contexts != nil) && !c.hasErrorAt(ref.P, "an extension function type") {
				c.errorf(ref.P, "UPPER_BOUND_IS_EXTENSION_OR_CONTEXT_FUNCTION_TYPE", "an extension function type or a function type with context parameters can't be an upper bound")
			}
			if b := c.resolveType(ref); b.K != types.Invalid {
				d.Sym.Bounds = append(d.Sym.Bounds, b)
				refs[d] = append(refs[d], ref)
			}
		}
		if len(refs[d]) != len(d.Bounds) {
			if c.boundRefs == nil {
				c.boundRefs = map[*syntax.TypeParam][]*syntax.TypeRef{}
			}
			c.boundRefs[d] = refs[d]
		}
		delete(c.unresolvedBounds, d.Sym)
	}
	// A parameter can't be bounded by itself, T : T or E : E & Any, or
	// through others, T : U, U : T, through any of their bounds. kotlinc
	// reports each bound in the cycle, and nothing else of it. Such a
	// bound is dropped, so that T has a bound to erase to.
	reaches := func(from, to *types.TypeParamSym) bool {
		seen := map[*types.TypeParamSym]bool{}
		var walk func(p *types.TypeParamSym) bool
		walk = func(p *types.TypeParamSym) bool {
			if p == to {
				return true
			}
			if seen[p] {
				return false
			}
			seen[p] = true
			for _, b := range p.Bounds {
				if b.IsParam() && walk(b.Param()) {
					return true
				}
			}
			return false
		}
		return walk(from)
	}
	cyclic := map[*syntax.TypeParam][]bool{}
	for _, d := range decls {
		for i, b := range d.Sym.Bounds {
			if b.IsParam() && reaches(b.Param(), d.Sym) {
				if cyclic[d] == nil {
					cyclic[d] = make([]bool, len(d.Sym.Bounds))
				}
				cyclic[d][i] = true
			}
		}
	}
	for _, d := range decls {
		cyc := cyclic[d]
		if cyc == nil {
			c.checkBoundKinds(d, refs[d], nil)
			continue
		}
		for i, ref := range refs[d] {
			if cyc[i] {
				c.errorf(ref.P, "CYCLIC_GENERIC_UPPER_BOUND", "type parameter %s has cyclic upper bounds", d.Name)
			}
		}
		c.checkBoundKinds(d, refs[d], cyc)
	}
	for d, cyc := range cyclic {
		var kept []types.Type
		for i, b := range d.Sym.Bounds {
			if !cyc[i] {
				kept = append(kept, b)
			}
		}
		d.Sym.Bounds = kept
	}
	for _, d := range decls {
		// Whether it is held as its bound isn't known yet: a value class's
		// underlying property may not be resolved.
		if b := d.Sym.ErasureBound(); b.IsParam() || types.IsPrimitiveKind(b.K) || b.K == types.Class && ensured(b.C).Value {
			c.u.heldParams.Store(d.Sym, c.file)
		}
	}
	c.boundDefNotNull = savedDNN
	for _, x := range dnn {
		if !x.p.NullableBound() {
			c.errorf(x.ref.P, "INCORRECT_LEFT_COMPONENT_OF_INTERSECTION", "intersection types are supported only for definitely non-nullable types: left part must be a type parameter with nullable bounds")
		}
	}
	c.noBoundChecks = saved
	if saved {
		return
	}
	c.checkBoundSets(decls)
	for _, d := range decls {
		if len(refs[d]) != len(d.Sym.Bounds) {
			continue // a cyclic bound was dropped
		}
		for i, b := range d.Sym.Bounds {
			if ref := refs[d][i]; b.K == types.Class && b.A != nil {
				if len(ref.Args) != len(b.A.List) {
					if c.lookupAlias(ref.Name) != nil {
						c.refBounds(b.NonNull(), ref, nil, nil) // T : One<Any>
					}
					continue
				}
				switch d.Sym.Owner.(type) {
				case *types.FunSym, *types.VarSym:
					c.boundsRef = ref // not a class's or an object expression's
				}
				c.checkBounds(b.NonNull(), ref)
				c.boundsRef = nil
			}
		}
	}
}

// checkBoundKinds reports what kotlinc reports of a type parameter's
// several bounds: only one of them can be a class, and a type parameter
// can't be one of them.
//
// cyclic, if not nil, marks the bounds in a cycle, which are reported as
// such instead.
func (c *Checker) checkBoundKinds(d *syntax.TypeParam, refs []*syntax.TypeRef, cyclic []bool) {
	if len(d.Sym.Bounds) < 2 {
		return
	}
	classes := 0
	for i, b := range d.Sym.Bounds {
		switch {
		case cyclic != nil && cyclic[i]:
		case b.IsParam() && inlineOnlyOwner(d.Sym):
			// As K2, an @InlineOnly function may: the standard library's
			// C.ifEmpty(f: () -> R) where C : Collection<*>, C : R.
		case b.IsParam():
			c.errorf(refs[i].P, "BOUNDS_NOT_ALLOWED_IF_BOUNDED_BY_TYPE_PARAMETER", "type parameter cannot have any other bounds if it's bounded by another type parameter")
		case classUpperBound(b):
			if classes++; classes == 2 {
				c.errorf(refs[i].P, "ONLY_ONE_CLASS_BOUND_ALLOWED", "only one of the upper bounds can be a class")
			}
		}
	}
}

// inlineOnlyOwner reports whether type parameter p is of a function
// annotated @kotlin.internal.InlineOnly.
func inlineOnlyOwner(p *types.TypeParamSym) bool {
	f, ok := p.Owner.(*types.FunSym)
	if !ok {
		return false
	}
	d, ok := f.Decl.(*syntax.FunDecl)
	return ok && (d.Find("", "InlineOnly") != nil || d.Find("", "kotlin.internal.InlineOnly") != nil)
}

// resolveClassBounds resolves the bounds of class type parameters, which
// other files' signatures may need. Bounds are checked against each
// other only where they are used. Like the supertypes, the bounds don't
// see the class's own nested and inner classes: class A<T : Nested>.
func (c *Checker) resolveClassBounds() {
	c.noBoundChecks = true
	for _, d := range c.classes {
		c.tparams, c.lookupCls, c.headerBounds = d.Sym.TypeParams, d.Sym, d.Sym
		c.resolveBounds(d.TypeParams)
	}
	c.tparams, c.lookupCls, c.headerBounds = nil, nil, nil
	c.noBoundChecks = false
}
