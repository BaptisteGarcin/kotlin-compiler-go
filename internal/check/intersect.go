package check

import (
	"slices"
	"strings"

	"github.com/barteo/kotlin-compiler-go/internal/syntax"
	"github.com/barteo/kotlin-compiler-go/internal/types"
)

// interKey identifies an intersection type by its first component and
// the intersection of the others (or the other), as Args are interned.
type interKey struct{ head, tail, bound types.Type }

// intersect returns the intersection type of ts, A & B: a value that is
// each of them. It is a synthetic type parameter bounded by them, which
// subtyping, member lookup and erasure see as they see any parameter
// with several bounds. Components that are supertypes of others are
// dropped, as nested intersections are flattened: one left is no
// intersection. It is nullable only if every component is.
func (c *Checker) intersect(ts []types.Type) types.Type {
	nullable := true
	var flat []types.Type
	for _, t := range ts {
		if !types.MayBeNull(t) {
			nullable = false
		}
		t = t.NonNull()
		if t.IsIntersection() {
			flat = append(flat, t.Param().Bounds...)
		} else {
			flat = append(flat, t)
		}
	}
	var comps []types.Type
	for i, t := range flat {
		keep := true
		for j, u := range flat {
			if i == j {
				continue
			}
			// A supertype of another is implied by it; of equal ones
			// the first stays.
			if c.subtype(u, t) && (!c.subtype(t, u) || j < i) {
				keep = false
				break
			}
		}
		if keep {
			comps = append(comps, t)
		}
	}
	var r types.Type
	switch len(comps) {
	case 0:
		return types.InvalidType
	case 1:
		r = comps[0]
	default:
		r = c.internIntersection(comps)
	}
	if nullable {
		r = r.Nullable()
	}
	return r
}

// nothingInter reports whether t is the type of a value that a smart cast
// finds can't be, T & Nothing (see nothingOf).
func nothingInter(t types.Type) bool {
	return t.IsIntersection() && !t.N && slices.Contains(t.Param().Bounds, types.NothingType)
}

// internIntersection returns the one intersection type of comps, two
// or more non-null types none of which is a supertype of another.
func (c *Checker) internIntersection(comps []types.Type) types.Type {
	tail := comps[1]
	if len(comps) > 2 {
		tail = c.internIntersection(comps[1:])
	}
	k := interKey{head: comps[0], tail: tail}
	cache := c.u.cache(comps...)
	if v, ok := cache.inters.Load(k); ok {
		return v
	}
	names := make([]string, len(comps))
	for i, t := range comps {
		names[i] = t.String()
	}
	p := &types.TypeParamSym{Name: strings.Join(names, " & "), Bounds: comps, Intersection: true}
	v, _ := cache.inters.LoadOrStore(k, types.ParamType(p))
	return v
}

// intersectable reports whether t can be a component of an intersection
// type that kc infers: a class or builtin type that mentions no type
// parameter or variable.
func intersectable(t types.Type) bool {
	t = t.Flex().NonNull()
	switch {
	case t.K == types.Class:
		return !t.HasParams() && !t.HasVars()
	case t.IsIntersection():
		return true
	}
	return isBuiltin(t) && t.K != types.Unit && t.K != types.Range
}

// intersectableOrParam reports whether t is intersectable or a type
// parameter of the code, which an inferred intersection may have too.
func intersectableOrParam(t types.Type) bool {
	if t = t.Flex().NonNull(); t.K == types.TypeParam && !t.IsIntersection() {
		return true
	}
	return intersectable(t)
}

// boundedIntersection returns intersection type t with ApproxBound
// bound.
func (c *Checker) boundedIntersection(t, bound types.Type) types.Type {
	base := t.NonNull()
	k := interKey{head: base, bound: bound}
	cache := c.u.cache(append(slices.Clone(base.Param().Bounds), bound)...)
	v, ok := cache.inters.Load(k)
	if !ok {
		p := base.Param()
		q := &types.TypeParamSym{Name: p.Name, Bounds: p.Bounds, Intersection: true, ApproxBound: bound, Unbounded: base}
		v, _ = cache.inters.LoadOrStore(k, types.ParamType(q))
	}
	if t.N {
		v = v.Nullable()
	}
	return v
}

// approxIntersections replaces the intersection types in t, a type that
// a declaration infers, by their ApproxBound or else the common supertype
// of their components, as kotlinc approximates them: A & B of two
// interfaces is Any.
func (c *Checker) approxIntersections(t types.Type) types.Type {
	if t.IsIntersection() {
		bs := t.Param().Bounds
		r := t.Param().ApproxBound
		if r.K == types.Invalid {
			r = bs[0]
			for _, b := range bs[1:] {
				r = c.commonSuper(r, b, 0)
			}
		}
		if r.IsIntersection() {
			r = types.AnyType
		}
		if types.MayBeNull(t) {
			r = r.Nullable()
		}
		return r
	}
	if t.K != types.Class || t.A == nil || !t.HasParams() {
		return t
	}
	var args []types.Arg
	for i, a := range t.A.List {
		if a.V == types.Star {
			continue
		}
		if r := c.approxIntersections(a.T); r != a.T {
			if args == nil {
				args = slices.Clone(t.A.List)
			}
			args[i].T = r
		}
	}
	if args != nil {
		t.A = types.MakeArgs(args)
	}
	return t
}

// intersectionResult returns the type of call x of a member of its
// receiver, of type t, a value of an intersection type or of a type
// parameter with several bounds: the intersection of the results that
// the member's declarations in the components have, as K2's intersection
// scope has it, x.self() of an A & B for A's self(): A and B's self(): B
// being an A & B. The call is that of the component t is from, whose
// result is cast if the intersection's class is another's.
func (c *Checker) intersectionResult(x *syntax.Call, t types.Type) types.Type {
	fn, ok := x.Fun.(*syntax.Member)
	if f := x.Sym; !ok || f == nil || f.Owner == nil || f.Ext || x.Invoke || x.Ctor != nil || len(f.TypeParams) > 0 {
		return t
	}
	null := fn.Safe && types.MayBeNull(fn.X.Type())
	r := c.componentsResult(fn.X.Type(), x.Sym.Owner, t, func(b types.Type, cls *types.ClassSym) (types.Type, bool) {
		var found *types.FunSym
		for _, f := range c.javaMethods(cls, fn.Name) {
			if len(f.Params) != len(x.Sym.Params) || f.Ext != x.Sym.Ext || f.Static != x.Sym.Static {
				continue
			}
			if found != nil || len(f.TypeParams) > 0 {
				return types.InvalidType, false
			}
			for i, p := range f.Params {
				if p.Type.HasParams() || !c.sameType(p.Type, x.Sym.Params[i].Type) {
					return types.InvalidType, false
				}
			}
			found = f
		}
		if found == nil || found == x.Sym || found.InProgress {
			return types.InvalidType, false
		}
		ensureFun(found)
		u := c.memberSubst(b, found.Owner).Apply(found.Ret)
		if null {
			u = u.Nullable()
		}
		return u, true
	})
	if needsCast(t, r) {
		x.CastFrom = t
	}
	return r
}

// componentsResult intersects t, the type of a member that owner
// declares, of a receiver of type rt, with the types that result gives of
// the other components of rt, if they are of classes.
func (c *Checker) componentsResult(rt types.Type, owner *types.ClassSym, t types.Type, result func(b types.Type, cls *types.ClassSym) (types.Type, bool)) types.Type {
	rt = rt.Flex().NonNull()
	object := func(t types.Type) bool {
		return !t.P && !types.IsValue(t) && (t.K == types.Any || (t.K == types.Class || t.K == types.String) && intersectable(t))
	}
	if rt.K != types.TypeParam || len(rt.Param().Bounds) < 2 || !object(t) {
		return t
	}
	ts := []types.Type{t}
	for _, b := range rt.Param().Bounds {
		cls := c.classOf(b.NonNull())
		if cls == nil || cls.IsSubclassOf(owner) {
			continue
		}
		if u, ok := result(b.NonNull(), cls); ok && object(u) {
			ts = append(ts, u)
		}
	}
	if len(ts) == 1 {
		return t
	}
	if r := c.intersect(ts); r.K != types.Invalid {
		return r
	}
	return t
}
