package check

import (
	"slices"

	"github.com/barteo/kotlin-compiler-go/internal/syntax"
	"github.com/barteo/kotlin-compiler-go/internal/types"
)

// subtype reports whether a value of type t can be used where u is
// expected, without a conversion other than boxing. Platform types are
// flexible: String! is both String and String?, and a Java List is both a
// MutableList and a List.
func (c *Checker) subtype(t, u types.Type) bool {
	if c.pclaSub != nil {
		t, u = c.pclaSub.Apply(t), c.pclaSub.Apply(u)
	}
	if c.subtype1(t, u) {
		return true
	}
	if ro, ok := readOnlyView(u); ok {
		return c.subtype1(t, ro)
	}
	if out, ok := outArrayView(u); ok {
		return c.subtype1(t, out)
	}
	return false
}

// outArrayView returns a Java array type, Object[] as Array<Any!>!, as its
// upper bound: Kotlin sees it as Array<(out) Any!>!, which also takes the
// arrays of subtypes, as in a List<Array<Long>> for a Java List<Object[]>.
// An element type that isn't a platform one is Kotlin's: the Array<Any>!
// that a Java T! is for a T of Array<Any> takes no Array<Long>.
func outArrayView(u types.Type) (types.Type, bool) {
	if !u.P && !u.F || u.K != types.Class || u.C != types.ArrayClass || u.A.Len() != 1 {
		return u, false
	}
	a := u.A.Get(0)
	if a.V != types.Inv || !a.T.P && !u.F {
		return u, false
	}
	u.A, u.F = types.MakeArgs([]types.Arg{{V: types.Out, T: a.T}}), false
	return u, true
}

// readOnlyView returns a platform mutable collection type as the read-only
// type: Kotlin sees java.util.List as (Mutable)List, which also takes
// read-only lists. Not one with a contravariant argument, List<? super T>,
// which only a mutable collection can be: MutableList<in T>. So is one
// that an annotation made nullable or non-null (see types.Type.F), but
// not one that a mutability annotation made mutable (types.Type.Q).
func readOnlyView(u types.Type) (types.Type, bool) {
	if !u.P && !u.F || u.Q || u.K != types.Class || u.C.ReadOnly == nil {
		return u, false
	}
	if u.A != nil && slices.ContainsFunc(u.A.List, func(a types.Arg) bool { return a.V == types.In }) {
		return u, false
	}
	u.C = u.C.ReadOnly
	return u, true
}

func (c *Checker) subtype1(t, u types.Type) bool {
	if r := c.stubConstraint(t, u); r != nil {
		return r.add(t, u)
	}
	switch {
	case t == u, t.K == types.Invalid, u.K == types.Invalid, t.K == types.Nothing:
		return true
	case t.IsUnion() || u.IsUnion():
		return c.unionSubtype(t, u)
	case c.numericSub && numericSubtype(t, u):
		return true
	case nothingInter(t):
		return true // a smart cast that can't be (see nothingOf)
	case t.K == types.Null && t.P:
		return true // Nothing!, as its lower bound Nothing (see withFlags)
	case t.K == types.Null:
		return types.AcceptsNull(u)
	case t.K == types.Unit && u.K == types.Any:
		return true // kotlin.Unit, an object
	case t.K == types.Unit && u.K == types.Class && u.C.Name == "kotlin/Unit":
		return true // Unit as a Unit?
	case u.K == types.Unit && t.K == types.Class && t.C.Name == "kotlin/Unit" && (!t.N || t.P):
		return true // a Unit! from Java, as Function1<Integer, Unit>'s
	case t.K == types.Unit, u.K == types.Unit && !t.IsParam(), t.K == types.Range, u.K == types.Range, u.K == types.Nothing, u.K == types.Null:
		return false
	}
	if t.P {
		t = t.Flex()
	}
	if u.IsIntersection() {
		// A & B takes what each of A and B takes; (A & B)? takes null too.
		for _, b := range u.Param().Bounds {
			if u.N {
				b = b.Nullable()
			}
			if !c.subtype(t, b) {
				return false
			}
		}
		return true
	}
	// Nullability first; then t and u are compared as non-null types.
	switch {
	case !u.IsParam():
		if types.MayBeNull(t) && !types.AcceptsNull(u) {
			return false
		}
	case u.N: // T? takes anything that T takes, and null
	case u.D: // T & Any
		if types.MayBeNull(t) {
			return false
		}
	default: // T, which may or may not be nullable
		if t.N {
			return false
		}
	}
	if u.IsParam() {
		return c.reachesParam(t, u.Param(), u.N || t.D) // E & Any isn't null, whatever bounds E
	}
	t, u = t.NonNull(), u.NonNull()
	if t.IsParam() {
		if len(t.Param().Bounds) == 0 {
			return u.K == types.Any
		}
		if t.IsIntersection() && u.K == types.Class && c.hasStub(u) && c.forkOverStubs(t, u) {
			// Instances of a builder's variables' class that differ: its
			// run's fork chooses one (see system.stubFork), none here.
			return true
		}
		for _, b := range t.Param().Bounds {
			if c.subtype(b.NonNull(), u) {
				return true
			}
		}
		return false
	}
	switch u.K {
	case types.Any:
		return true
	case types.Class:
		if u.C == c.u.nonError && u.C != nil {
			return c.isNonError(t)
		}
		if t.K == types.Class && t.C == u.C.ArityOf && len(t.C.TypeParams) == 0 {
			// A class without type parameters, as one of another
			// module's of its name with some: K2 compares the arguments
			// of the class it finds, none, and not those of the
			// supertypes of a subclass.
			return true
		}
		if u.A == nil {
			// A non-generic class: no arguments to compare.
			var tc *types.ClassSym
			switch t.K {
			case types.Class:
				if t.C.Array && (u.C.Name == "java/lang/Cloneable" || u.C.Name == "java/io/Serializable") {
					return true // as JVM arrays are
				}
				tc = t.C
			case types.Int, types.Long, types.Double, types.Bool, types.Char, types.Float, types.Byte, types.Short, types.String:
				tc = c.jvmClass(t)
			}
			return tc != nil && (tc == u.C || tc.IsSubclassOf(u.C))
		}
		sup, ok := c.asSuper(t, u.C)
		return ok && c.argsFit(sup, u)
	}
	return t.K == u.K && t.K != types.Class && t.K != types.Any
}

// reachesParam reports whether t is the type parameter p, or a parameter
// bounded (directly or not) by p, as U is in <T, U : T>. Unless nullOK, a
// nullable bound doesn't reach p: W of <Z : F, W : Z?> isn't an F.
func (c *Checker) reachesParam(t types.Type, p *types.TypeParamSym, nullOK bool) bool {
	if !t.IsParam() || t.N && !nullOK {
		return false
	}
	if t.Param() == p {
		return true
	}
	for _, b := range t.Param().Bounds {
		if c.reachesParam(b, p, nullOK) {
			return true
		}
	}
	return false
}

// argsFit compares the type arguments of sup, which has u's class, with
// u's, by each argument's variance.
func (c *Checker) argsFit(sup, u types.Type) bool {
	if sup.A == nil && u.A != nil && isRaw(sup) && sup.C == u.C {
		// A raw Java type, as its lower bound: a raw List is a
		// MutableList<Any?>, not a List<Any>.
		sup = rawLower(sup)
	}
	if u.A == nil || sup.A == nil || sup.A.Len() != u.A.Len() {
		return true // non-generic, or a raw Java type
	}
	u.C.Ensure() // its type parameters' variance
	for i, ua := range u.A.List {
		declared := types.Inv
		if i < len(u.C.TypeParams) {
			declared = u.C.TypeParams[i].Var
		}
		if !c.argFits(sup.A.List[i], ua, declared, starArgBound(sup, i)) {
			return false
		}
	}
	return true
}

// starArgBound returns what the i-th type argument of sup, a class type,
// reads as when it is a star: its type parameter's bound, or Any? if it
// has none or more than one (Any! for a Java class's). Saver<T, *>, for Saver<Original, Saveable :
// Any>, is a Saver<T, out Any>.
func starArgBound(sup types.Type, i int) types.Type {
	sup.C.Ensure()
	if i >= len(sup.C.TypeParams) {
		return types.AnyType.Nullable()
	}
	tp := sup.C.TypeParams[i]
	switch {
	case len(tp.Bounds) == 0 && isJavaClass(sup.C):
		// A Java class's parameter without a bound, whose bound is
		// Object: Any!, as K2's capture of the star approximates it. T
		// of foo(Name<T>) for a Java Name<*> is an out Any!, whose Java
		// T! a call reads as Any!.
		return types.AnyType.Nullable().Platform()
	case len(tp.Bounds) != 1:
	case !tp.Bounds[0].HasParams():
		return tp.Bounds[0]
	case sup.A.List[i].V == types.Star && !tp.Bounds[0].Has(func(u types.Type) bool { return u.K == types.TypeParam && u.Param() == tp }):
		// A star's bound in sup's arguments: IS of
		// Interpreter<IS : Intermediary<SELF>, TS, SELF> in
		// Interpreter<*, T, I> is an Intermediary<I>.
		return classSubst(sup).Apply(tp.Bounds[0])
	case sup.A.List[i].V == types.Star && selfBound(sup.C, tp):
		// A recursive bound reads as itself with a star for the
		// parameter, as K2 approximates the captured star: T of Out3<*>,
		// for Out3<out T : Out3<T>>, is an Out3<*>.
		return types.Subst{tp: {V: types.Star}}.Apply(tp.Bounds[0])
	}
	return types.AnyType.Nullable()
}

// selfBound reports whether the only bound of tp, a type parameter of cls,
// is cls's class type of tp and no other parameter: T : Out3<T>, or a
// Java class's S extends SelfType<S>, SelfType<S!>!.
func selfBound(cls *types.ClassSym, tp *types.TypeParamSym) bool {
	b := tp.Bounds[0]
	if b.K != types.Class || b.C != cls || b.N && !b.P || b.A.Len() != len(cls.TypeParams) {
		return false
	}
	for j, a := range b.A.List {
		if a.V != types.Inv || a.T.K != types.TypeParam || a.T.Param() != tp || cls.TypeParams[j] != tp {
			return false
		}
	}
	return true
}

// argFits reports whether type argument ta fits ua, of a type parameter
// of variance declared: a star, as out, reads as the parameter's bound.
func (c *Checker) argFits(ta, ua types.Arg, declared types.Variance, bound types.Type) bool {
	if ua.V == types.Star {
		return true
	}
	c.argNest++
	defer func() { c.argNest-- }()
	v := ua.V
	if v == types.Inv {
		v = declared
	}
	switch v {
	case types.Out:
		switch ta.V {
		case types.Star:
			return c.subtype(bound, ua.T)
		case types.In:
			return c.subtype(types.AnyType.Nullable(), ua.T)
		}
		return c.subtype(ta.T, ua.T)
	case types.In:
		if ta.V == types.Star || ta.V == types.Out {
			return ua.T.K == types.Nothing
		}
		return c.subtype(ua.T, ta.T)
	}
	return ta.V == types.Inv && c.sameType(ta.T, ua.T)
}

// sameType reports whether t and u are equivalent: subtypes of each
// other, as String! and String are.
func (c *Checker) sameType(t, u types.Type) bool {
	return t == u || c.subtype(t, u) && c.subtype(u, t)
}

// asSuper returns t seen as an instance of class target, with target's
// type arguments: ArrayList<String> as List<String>, or Int as
// Comparable<Int!>. It reports false if t is not a subtype of target.
func (c *Checker) asSuper(t types.Type, target *types.ClassSym) (types.Type, bool) {
	t = t.NonNull()
	if t.HasVars() {
		return c.asSuper1(t, target, 0) // inference variables are not reused
	}
	k := superKey{t, target}
	cache := c.u.cache(t, types.ClassType(target))
	if r, ok := cache.supers.Load(k); ok {
		return r.t, r.ok
	}
	st, ok := c.asSuper1(t, target, 0)
	cache.supers.Store(k, superResult{st, ok})
	return st, ok
}

// platformArgs reports whether a type argument of t is of a platform type.
func platformArgs(t types.Type) bool {
	return t.A != nil && slices.ContainsFunc(t.A.List, func(a types.Arg) bool { return a.T.P })
}

func (c *Checker) asSuper1(t types.Type, target *types.ClassSym, depth int) (types.Type, bool) {
	if depth > 50 {
		return types.InvalidType, false
	}
	switch t.K {
	case types.Class:
		if t.C == target {
			return t, true
		}
		if t.C.Func && t.A != nil && target.Name == "kotlin/Function" && !t.C.Suspend && !t.C.Composable {
			// A function type is a kotlin.Function of its result:
			// callsInPlace(block) takes a Function<R>.
			return types.GenericType(target, []types.Arg{{T: t.A.List[t.A.Len()-1].T}}), true
		}
		// The supertypes breadth first, as K2 finds the closest
		// corresponding supertype: interface B : A, X<Int> is an X<Int>
		// for an A : X<String>. A Java supertype's arguments are of
		// platform types, which the program's own, through another
		// supertype, are more precise than: class E : B(), A<String?>,
		// for a Java B implementing A<String>, is an A<String?>.
		var first types.Type
		found := false
		match := func(r types.Type) bool {
			if !platformArgs(r) {
				return true
			}
			if !found {
				first, found = r, true
			}
			return false
		}
		level := []types.Type{t}
		seen := map[types.Type]bool{t: true}
		for d := depth + 1; len(level) > 0 && d <= 50; d++ {
			var next []types.Type
			for _, q := range level {
				for _, s := range c.directSupers(q) {
					switch {
					case s.K == types.Class && s.C == target:
						if match(s) {
							return s, true
						}
					case s.K == types.Class && !(s.C.Func && target.Name == "kotlin/Function"):
						if !seen[s] {
							seen[s] = true
							next = append(next, s)
						}
					default:
						if r, ok := c.asSuper1(s, target, d); ok && match(r) {
							return r, true
						}
					}
				}
			}
			level = next
		}
		if found {
			return first, true
		}
	case types.TypeParam, types.TypeVar:
		for _, b := range t.Param().Bounds {
			if r, ok := c.asSuper1(b.NonNull(), target, depth+1); ok {
				return r, true
			}
		}
	case types.Int, types.Long, types.Double, types.Bool, types.Char, types.Float, types.Byte, types.Short, types.String:
		if jc := c.jvmClass(t); jc != nil {
			r, ok := c.asSuper1(types.ClassType(jc), target, depth+1)
			if ok && r.K == types.Class && (r.C.Name == "kotlin/Comparable" || r.C.Name == "java/lang/Comparable") && r.A.Len() == 1 {
				// Kotlin declares Int : Comparable<Int>, whose argument,
				// unlike java.lang.Integer's Comparable<Integer>, isn't
				// a platform type: Int? isn't within the bound
				// Comparable<in U!>! of a Java method's U.
				if a := r.A.List[0]; a.T.P && a.T.NonNull() == t {
					r = types.GenericType(r.C, []types.Arg{{V: a.V, T: t}})
				}
			}
			return r, ok
		}
	}
	return types.InvalidType, false
}

// isSubclass reports whether t is a subtype of class target judging only
// by classes: whether asSuper(t, target) succeeds, without building the
// substituted supertype. recvFits asks it for each candidate extension
// of a call, which made asSuper's substitutions a fifth of checking.
func (c *Checker) isSubclass(t types.Type, target *types.ClassSym) bool {
	return c.isSubclass1(t.NonNull(), target, 0)
}

func (c *Checker) isSubclass1(t types.Type, target *types.ClassSym, depth int) bool {
	if depth > 50 {
		return false
	}
	switch t.K {
	case types.Class:
		if t.C == target {
			return true
		}
		if t.C.Func && t.A != nil && target.Name == "kotlin/Function" && !t.C.Suspend && !t.C.Composable {
			return true // as asSuper1
		}
		return c.classIsSubclass(t.C, target, depth)
	case types.TypeParam, types.TypeVar:
		for _, b := range t.Param().Bounds {
			if c.isSubclass1(b.NonNull(), target, depth+1) {
				return true
			}
		}
	case types.Int, types.Long, types.Double, types.Bool, types.Char, types.Float, types.Byte, types.Short, types.String:
		if jc := c.jvmClass(t); jc != nil {
			return c.isSubclass1(types.ClassType(jc), target, depth+1)
		}
	}
	return false
}

// classIsSubclass is isSubclass1 for class cls, whatever its type
// arguments, which asSuper1's walk up its supertypes doesn't depend on.
// The answer is cached per pair of classes, where asSuper caches its
// results.
func (c *Checker) classIsSubclass(cls, target *types.ClassSym, depth int) bool {
	k := classPair{cls, target}
	cache := c.u.cache(types.ClassType(cls), types.ClassType(target))
	if r, ok := cache.subclasses.Load(k); ok {
		return r
	}
	cls.Ensure()
	ok := false
	if cls.Supers != nil {
		for _, s := range cls.Supers {
			if ok = c.isSubclass1(s, target, depth+1); ok {
				break
			}
		}
	} else {
		// directSupers' raw supertypes, which have no type arguments.
		if cls.Super != nil {
			ok = c.isSubclass1(rawType(cls.Super), target, depth+1)
		}
		for _, i := range cls.Interfaces {
			if ok {
				break
			}
			ok = c.isSubclass1(rawType(i), target, depth+1)
		}
	}
	cache.subclasses.Store(k, ok)
	return ok
}

// directSupers returns the direct supertypes of a Java class type, with
// its type arguments substituted. A class read without a signature has
// raw supertypes, seen as star-projected.
func (c *Checker) directSupers(t types.Type) []types.Type {
	cls := t.C
	cls.Ensure()
	var supers []types.Type
	if cls.Supers != nil {
		supers = cls.Supers
	} else {
		if cls.Super != nil {
			supers = append(supers, rawType(cls.Super))
		}
		for _, i := range cls.Interfaces {
			supers = append(supers, rawType(i))
		}
	}
	s := c.classSubst(t)
	if s == nil {
		return supers
	}
	out := make([]types.Type, len(supers))
	for i, st := range supers {
		out[i] = s.Apply(st)
	}
	return out
}

// rawType returns a class used without type arguments, as Java code may
// do: a raw type, whose members are erased (see classSubst).
func rawType(cls *types.ClassSym) types.Type {
	cls.Ensure()
	return types.ClassType(cls)
}

// erasure returns what type parameter p of a raw type is, as Kotlin
// erases it: its first bound, itself erased, as a platform type. A raw
// List's E is Any!, and a T : Comparable<T> a raw Comparable!.
func erasure(p *types.TypeParamSym) types.Type {
	b := p.Bound()
	for seen := map[*types.TypeParamSym]bool{p: true}; b.IsParam() && !seen[b.Param()]; {
		seen[b.Param()] = true
		b = b.Param().Bound()
	}
	if b.IsParam() {
		b = types.AnyType
	}
	if b.K == types.Class && !b.C.Array {
		b.A = nil
	}
	return b.Platform()
}

// classSubst maps the type parameters of t's class to t's arguments. A raw
// type maps them to their erasures, and the types that mention them to
// raw types (see types.Arg.Raw): a raw A's foo(T, List<T>) takes an Any!
// and a raw List.
func classSubst(t types.Type) types.Subst {
	ps := t.C.TypeParams
	if len(ps) == 0 {
		return nil
	}
	s := make(types.Subst, len(ps))
	for i, p := range ps {
		if t.A != nil && i < t.A.Len() {
			s[p] = t.A.Get(i)
			if a := s[p]; a.V == types.Out && a.V == p.Var {
				// A projection the parameter's own variance makes
				// redundant, as out T of a Holder<out T>, is no capture.
				// Not in T of a Holder<in T>, whose @UnsafeVariance T a
				// value reads as Any?.
				s[p] = types.Arg{T: a.T}
			} else if a.V == types.Star && p.Var == types.Out && !p.Bound().HasParams() {
				// So is a star for an out T: Out<*> is Out<out Any?>.
				s[p] = types.Arg{T: p.Bound()}
			}
		} else if t.A == nil {
			s[p] = types.Arg{T: erasure(p), Raw: true}
		} else {
			s[p] = types.Arg{V: types.Star}
		}
	}
	return s
}

// memberSubst returns the substitution for members that class owner
// declares, seen through a receiver of type rt: for ArrayList<String>
// and List's get, E := String.
func (c *Checker) memberSubst(rt types.Type, owner *types.ClassSym) types.Subst {
	if owner == nil || len(owner.TypeParams) == 0 {
		return nil
	}
	sup, ok := c.asSuper(rt, owner)
	if !ok {
		return nil
	}
	return c.classSubst(sup)
}

// substKey is what classSubst reads of a class type: its class and its
// arguments.
type substKey struct {
	c *types.ClassSym
	a *types.Args
}

// maxSubsts is the number of substitutions a checker keeps.
const maxSubsts = 512

// classSubst is the function classSubst, whose results the checker keeps
// by type while it checks its file's bodies: a member access needs its
// receiver's, and a file's code has the same receivers' types again and
// again. It keeps only those that are the type's arguments and nothing
// else: the substitution of a raw type, or of one with a star for an out
// parameter, has the parameter's bound, which is resolved on demand. No
// caller changes a substitution it is given.
func (c *Checker) classSubst(t types.Type) types.Subst {
	if !c.keepSubsts || len(t.C.TypeParams) == 0 {
		return classSubst(t)
	}
	k := substKey{t.C, t.A}
	s, ok := c.substs[k]
	if ok {
		return s
	}
	s = classSubst(t)
	if t.A == nil || t.A.Len() < len(t.C.TypeParams) {
		return s
	}
	for i, p := range t.C.TypeParams {
		if t.A.Get(i).V == types.Star && p.Var == types.Out {
			return s
		}
	}
	if c.substs == nil {
		c.substs = map[substKey]types.Subst{}
	} else if len(c.substs) >= maxSubsts {
		clear(c.substs)
	}
	c.substs[k] = s
	return s
}

// stubJoin returns the join of a and b, if one has a variable that
// stubInference is inferring: as Kotlin's call that joins branches, a
// variable above both, in a system that joins the inference (see joinRun).
// if (c) replaceTypeVariable(x) else DifferentType() gives PTV no upper
// bound DifferentType.
func (c *Checker) stubJoin(a, b types.Type) (types.Type, bool) {
	isStub := func(u types.Type) bool { return u.K == types.TypeVar && c.stubs[u.Param()] != nil }
	if len(c.stubs) == 0 || !a.Has(isStub) && !b.Has(isStub) {
		return types.InvalidType, false
	}
	s := newSystem(c)
	p := &types.TypeParamSym{Name: "K"}
	k := s.fresh([]*types.TypeParamSym{p}, nil, syntax.Pos{})[p].T
	s.sub(a, k)
	s.sub(b, k)
	r := c.joinRun(s)
	if !s.ok || r == nil {
		return types.InvalidType, false
	}
	r.join(s)
	return k, true
}

// join returns the common supertype of two branches, or false if they
// have none in the subset. Different builtin types, such as Int and
// String, have none.
func (c *Checker) join(a, b types.Type) (types.Type, bool) {
	switch {
	case a.K == types.Invalid || b.K == types.Invalid:
		return types.InvalidType, true
	case a.K == types.Nothing:
		return b, true
	case b.K == types.Nothing:
		return a, true
	case a.K == types.Null:
		return c.nullableArg(b), b.K != types.Range
	case b.K == types.Null:
		return c.nullableArg(a), a.K != types.Range
	}
	if a.NonNull() == b.NonNull() {
		switch {
		case b.N && !b.P:
			return b, true
		case a.N && !a.P:
			return a, true // T? and T, for a T that may be null, give T?
		case types.MayBeNull(b) && !b.P:
			return b, true
		case b.P:
			return b, true // T and T! give T!, which isn't checked for null
		}
		return a, true
	}
	if a.K == types.Class && b.K == types.Class && a.C == b.C && a.A != nil && a.N == b.N && a.P == b.P && c.sameType(a, b) {
		// Of instances whose arguments differ only in their flexibility,
		// as K2's common supertype, the first: MutableList<J> of
		// MutableList<J> and MutableList<J!>, but MutableList<J!> of
		// MutableList<J!> and MutableList<J>.
		return a, true
	}
	if t, ok := c.stubJoin(a, b); ok {
		return t, true
	}
	if c.subtype(a, b) {
		return b, true
	}
	if c.subtype(b, a) {
		return a, true
	}
	if isBuiltin(a) && isBuiltin(b) {
		if a.K == types.Range || b.K == types.Range {
			return types.InvalidType, false
		}
		return joinNull(c.builtinJoin(a, b), a, b), true
	}
	return joinNull(c.commonSuper(a.NonNull(), b.NonNull(), 0), a, b), true
}

// builtinJoin returns the common supertype of two different built-in
// value types, as K2's: Number & Comparable<*> of two numbers,
// Comparable<*> & Serializable of others, as Int and String, and Any of
// Unit and another. Number comes first, so that two numbers' join erases
// to it.
func (c *Checker) builtinJoin(a, b types.Type) types.Type {
	if a.K == types.Unit || b.K == types.Unit {
		return types.AnyType
	}
	num, cmp, ser := c.u.ext.class("java/lang/Number"), c.u.ext.class("java/lang/Comparable"), c.u.ext.class("java/io/Serializable")
	if num == nil || cmp == nil || ser == nil {
		return types.AnyType
	}
	comparable := types.GenericType(cmp, []types.Arg{{V: types.Star}})
	if a.Flex().NonNull().IsNumeric() && b.Flex().NonNull().IsNumeric() {
		return c.intersect([]types.Type{types.ClassType(num), comparable})
	}
	return c.intersect([]types.Type{comparable, types.ClassType(ser)})
}

// joinNull returns t, the common supertype of a and b, nullable if one
// of them may be null and isn't a platform type, a platform type if one
// of them is, as kotlinc's of a String! and an Int! is a Comparable<*>!.
func joinNull(t, a, b types.Type) types.Type {
	switch {
	case types.MayBeNull(a) && !a.P, types.MayBeNull(b) && !b.P:
		return t.Nullable()
	case a.P || b.P:
		return t.Platform()
	}
	return t
}

// joinBranch joins the type of a branch of an if, when or try, bt, with
// the result of the branches before it. Where they are different value
// types, as Int and String, and one doesn't fit the expected type, the
// mismatch is reported at p, the start of the if, when or try, where
// kotlinc reports the whole expression's type not fitting it.
func (c *Checker) joinBranch(result, bt, want types.Type, p syntax.Pos) (types.Type, bool) {
	// K2's common supertype leaves out an error type, the type of a
	// branch with an unresolved name, where the other isn't one: if (b)
	// 1 else XYZ is an Int.
	switch {
	case result.K == types.Invalid && !isDynamic(result) && bt.K != types.Invalid:
		return bt, true
	case bt.K == types.Invalid && !isDynamic(bt) && result.K != types.Invalid:
		return result, true
	}
	if want.K != types.Invalid && !want.HasVars() && isBuiltin(result) && isBuiltin(bt) && result.NonNull() != bt.NonNull() &&
		!c.subtype(types.AnyType, want.NonNull()) && !(c.subtype(result, want) && c.subtype(bt, want)) {
		name := c.branchMismatch(p)
		if !c.subtype(bt, want) {
			c.errorf(p, name, "type mismatch: inferred type is %s but %s was expected", bt, want)
		} else {
			c.errorf(p, name, "type mismatch: inferred type is %s but %s was expected", result, want)
		}
		return want, true
	}
	t, ok := c.join(result, bt)
	if want.K != types.Invalid && !want.HasVars() && (!ok || !c.subtype(t, want)) && c.subtype(result, want) && c.subtype(bt, want) {
		// Both fit the expected type, which their first common supertype
		// doesn't: MutableList for an ArrayList and another RandomAccess
		// list.
		return want, true
	}
	return t, ok
}

// branchMismatch returns the name of the error of an if, when or try at
// p whose type doesn't fit the type expected of it: as K2,
// ARGUMENT_TYPE_MISMATCH where it is an argument, foo(if (b) 1 else ""),
// INITIALIZER_TYPE_MISMATCH where it is a declaration's initializer, and
// else RETURN_TYPE_MISMATCH.
func (c *Checker) branchMismatch(p syntax.Pos) string {
	switch {
	case c.argWant != nil && syntax.StartPos(c.argWant) == p:
		return "ARGUMENT_TYPE_MISMATCH"
	case c.initExpr != nil && syntax.StartPos(c.initExpr) == p:
		return "INITIALIZER_TYPE_MISMATCH"
	case c.valueExpr != nil && syntax.StartPos(c.valueExpr) == p:
		return c.valueName
	}
	return "RETURN_TYPE_MISMATCH"
}

func isBuiltin(t types.Type) bool {
	switch t.K {
	case types.Unit, types.Range, types.Int, types.Long, types.Double, types.Bool, types.Char, types.Float, types.Byte, types.Short, types.String:
		return true
	}
	return false
}

// commonSuper returns the first supertype of a, in breadth-first order,
// that b also has, or Any. Marker interfaces such as Serializable, and
// Java interfaces, are only used if nothing else is shared.
func (c *Checker) commonSuper(a, b types.Type, depth int) types.Type {
	if b.IsIntersection() && !a.IsIntersection() {
		a, b = b, a
	}
	if a.IsIntersection() {
		// An intersection's supertypes are its components': Base & Base2
		// and a Three, of Base and Base3, give Base & Base3 for Base2 :
		// Base3.
		var rs []types.Type
		for _, comp := range a.Param().Bounds {
			r := c.commonSuper(comp.NonNull(), b, depth)
			if r.K == types.Any || slices.ContainsFunc(rs, func(o types.Type) bool { return c.subtype(o, r) }) {
				continue
			}
			rs = slices.DeleteFunc(rs, func(o types.Type) bool { return c.subtype(r, o) })
			rs = append(rs, r)
		}
		// A component that b is a subtype of, common to both, first: A<T>
		// of B & A<T> and C & A<T>.
		slices.SortStableFunc(rs, func(x, y types.Type) int {
			ex := slices.Contains(a.Param().Bounds, x) && c.subtype(b, x)
			ey := slices.Contains(a.Param().Bounds, y) && c.subtype(b, y)
			switch {
			case ex && !ey:
				return -1
			case ey && !ex:
				return 1
			}
			return 0
		})
		switch {
		case len(rs) == 0:
			return types.AnyType
		case len(rs) == 1 || slices.ContainsFunc(rs, func(t types.Type) bool {
			// Generic class types may mention type parameters: Box<T> &
			// Box<out Super> join Box<T> & Box<SubA> and Box<T> &
			// Box<SubB>.
			return !intersectable(t) && (t.K != types.Class || t.HasVars())
		}):
			return rs[0]
		}
		return c.intersect(rs)
	}
	// A type parameter's supertypes are its bounds, which may be type
	// parameters too: APP_SERVICE : SERVICE and MODULE_SERVICE : SERVICE
	// give SERVICE.
	for p, seen := a, 0; p.IsParam() && seen < 8; seen++ {
		if b.IsParam() && c.subtype(b, p.NonNull()) {
			return p.NonNull()
		}
		p = p.Param().Bound()
	}
	if a.IsParam() {
		a = a.Param().Bound().NonNull()
	}
	// The common supertypes, in breadth-first order. Where the join can't
	// be their intersection, it is the first that is no marker interface
	// or Java interface, if there is one.
	var all []types.Type
	first := -1
	for _, s := range c.supertypes(a) {
		sb, ok := c.asSuper(b, s.C)
		if !ok {
			continue
		}
		if isBuiltin(a) {
			// A built-in's supertype as subtyping sees it, Comparable<String>
			// and not java.lang.String's Comparable<String!>: the join with
			// a Java class's Comparable<Date!> is Comparable<String & Date>,
			// which a String is, not Comparable<(String & Date)?>.
			if sa, ok := c.asSuper(a, s.C); ok {
				s = sa
			}
		}
		javaIface := s.C.External && s.C.Interface && s.C.KProps == nil && s.C.KotlinName == "" && len(s.C.TypeParams) == 0
		if first < 0 && !markerInterfaces[s.C.Name] && !javaIface {
			first = len(all)
		}
		all = append(all, c.joinArgs(s, sb, depth))
	}
	if len(all) == 0 {
		return types.AnyType
	}
	return c.minimalSupers(all, all[max(first, 0)])
}

// minimalSupers returns the intersection of the common supertypes of
// commonSuper that are no supertypes of others, as K2's: A & B for a C
// and a D that are both an A and a B, AbstractList<Int> & Cloneable &
// Serializable for an ArrayList<Int> and a LinkedList<Int>. Where one of
// them mentions a type parameter, which kc doesn't intersect, it is one.
func (c *Checker) minimalSupers(shared []types.Type, one types.Type) types.Type {
	var min []types.Type
	for _, s := range shared {
		below := false
		for _, o := range shared {
			if o.C != s.C && o.C.IsSubclassOf(s.C) {
				below = true
				break
			}
		}
		if below {
			continue
		}
		if !intersectable(s) && !joinedArgs(s) {
			return one
		}
		min = append(min, s)
	}
	switch len(min) {
	case 0:
		return one
	case 1:
		return min[0]
	}
	return c.intersect(min)
}

// joinedArgs reports whether t is a class type whose type arguments
// mention no type parameter but intersections, which joinArgs gives:
// Comparable<StringBuilder & StringBuffer>.
func joinedArgs(t types.Type) bool {
	return t.K == types.Class && !t.HasVars() && !t.Has(func(u types.Type) bool { return u.K == types.TypeParam && !u.IsIntersection() })
}

var markerInterfaces = map[string]bool{
	"java/io/Serializable":            true,
	"java/lang/Cloneable":             true,
	"java/lang/constant/Constable":    true,
	"java/lang/constant/ConstantDesc": true,
}

// joinArgs combines the arguments of two instances of the same class:
// equal arguments stay, others become out-projected common supertypes,
// or star projections when nested too deeply.
func (c *Checker) joinArgs(a, b types.Type, depth int) types.Type {
	if a.A == nil || b.A == nil || a.A.Len() != b.A.Len() {
		return a
	}
	args := make([]types.Arg, a.A.Len())
	for i, x := range a.A.List {
		y := b.A.List[i]
		// The argument of a covariant parameter needs no projection, and
		// is joined deeper: List<Pair<String, Nothing?>> and
		// List<Pair<String, String>> give List<Pair<String, String?>>.
		covariant := i < len(a.C.TypeParams) && a.C.TypeParams[i].Var == types.Out
		contravariant := i < len(a.C.TypeParams) && a.C.TypeParams[i].Var == types.In
		switch {
		case x.V == types.Inv && y.V == types.Inv && c.sameType(x.T, y.T):
			args[i] = x
		case contravariant:
			// That of a contravariant parameter is the smaller one:
			// Comparable<Int> and Comparable<UShort> give Comparable<*>.
			switch {
			case x.V == types.Inv && y.V == types.Inv && c.subtype(x.T, y.T):
				args[i] = x
			case x.V == types.Inv && y.V == types.Inv && c.subtype(y.T, x.T):
				args[i] = y
			case x.V == types.Inv && y.V == types.Inv && intersectable(x.T) && intersectable(y.T) && !(depth > 0 && c.emptyIntersection(x.T, y.T)):
				// Or their intersection: In<A> and In<B> give In<A & B>.
				// Nested, an empty one is a star, which keeps the type
				// intersectable: Comparable<*> of String and Int in X<out
				// Comparable<*>> & I<out Comparable<*>>.
				args[i] = types.Arg{T: c.intersect([]types.Type{x.T, y.T})}
			default:
				args[i] = types.Arg{V: types.Star}
			}
		case x.V != types.Star && y.V != types.Star && x.V != types.In && y.V != types.In && (depth < 1 || covariant && depth < 3):
			var t types.Type
			if xn, yn := x.T.NonNull(), y.T.NonNull(); covariant && isBuiltin(xn) && isBuiltin(yn) && xn.K != types.Range && yn.K != types.Range && xn != yn {
				// Two built-in value types, as a covariant parameter's
				// arguments, join as at the top: Set<Comparable<*> &
				// Serializable> of Set<Int> and Set<String>.
				t = c.builtinJoin(xn, yn)
			} else {
				t = c.commonSuper(xn, yn, depth+1)
			}
			switch {
			case x.T.NonNull().K == types.Nothing:
				// Pair<String, Nothing?> and Pair<String, String> give
				// Pair<String, String?>, () -> Nothing? and () -> Unit
				// a () -> Unit?.
				t = y.T
				if types.MayBeNull(x.T) {
					t = c.nullableArg(t)
				}
			case y.T.NonNull().K == types.Nothing:
				t = x.T
				if types.MayBeNull(y.T) {
					t = c.nullableArg(t)
				}
			case c.subtype(x.T, y.T):
				t = y.T
			case c.subtype(y.T, x.T):
				t = x.T
			case types.MayBeNull(x.T) || types.MayBeNull(y.T):
				t = c.nullableArg(t)
			}
			args[i] = types.Arg{V: types.Out, T: t}
			if covariant {
				args[i].V = types.Inv
			}
		default:
			args[i] = types.Arg{V: types.Star}
		}
	}
	return types.GenericType(a.C, args)
}

// nullableArg returns t nullable, as a type argument: Unit is then
// kotlin.Unit's class, Unit?, which Type.Nullable keeps as Unit.
func (c *Checker) nullableArg(t types.Type) types.Type {
	if t.K == types.Unit {
		if u := c.u.ext.class("kotlin/Unit"); u != nil {
			return types.ClassType(u).Nullable()
		}
	}
	return t.Nullable()
}

// supertypes lists t and its supertypes as class types, breadth first,
// without java.lang.Object.
func (c *Checker) supertypes(t types.Type) []types.Type {
	switch t.K {
	case types.Class:
	case types.Int, types.Long, types.Double, types.Bool, types.Char, types.Float, types.Byte, types.Short, types.String:
		jc := c.jvmClass(t)
		if jc == nil {
			return nil
		}
		t = types.ClassType(jc)
	default:
		return nil
	}
	var out []types.Type
	seen := map[*types.ClassSym]bool{}
	queue := []types.Type{t}
	for len(queue) > 0 {
		s := queue[0]
		queue = queue[1:]
		if seen[s.C] || s.C.Name == "java/lang/Object" {
			continue
		}
		seen[s.C] = true
		out = append(out, s)
		queue = append(queue, c.directSupers(s)...)
	}
	return out
}

// stubConstraint returns the run to record t <: u in, if t or u is a
// variable that stubInference is inferring.
func (c *Checker) stubConstraint(t, u types.Type) *stubRun {
	if len(c.stubs) == 0 {
		return nil
	}
	if r := c.stub(t.Flex()); r != nil {
		return r
	}
	return c.stub(u.Flex())
}

// emptyIntersection reports whether no value can be both a t and a u, as
// kotlinc's INFERRED_TYPE_VARIABLE_INTO_EMPTY_INTERSECTION finds it: when
// two classes, neither an interface, are not one a subclass of the
// other. A type parameter stands for the classes of its bounds. kotlinc
// makes a candidate with one inapplicable, as Long & Int? of S in
// greaterEq(n) with overloads, and warns, to be an error, for a single
// candidate. A final class and an interface it doesn't implement only
// make it warn that the intersection may be empty, and differing type
// arguments, Inv<Int> & Inv<Number>, don't count.
func (c *Checker) emptyIntersection(t, u types.Type) bool {
	ts, us := c.interClasses(t), c.interClasses(u)
	for _, a := range ts {
		for _, b := range us {
			if a.Interface || b.Interface {
				continue
			}
			if _, ok := c.asSuper(rawType(a), b); ok {
				continue
			}
			if _, ok := c.asSuper(rawType(b), a); ok {
				continue
			}
			return true
		}
	}
	return false
}

// mayBeEmptyIntersection reports whether t & u may be empty, as K2's
// FINAL_CLASS_AND_INTERFACE: a final class and an interface it doesn't
// implement.
func (c *Checker) mayBeEmptyIntersection(t, u types.Type) bool {
	ts, us := c.interClasses(t), c.interClasses(u)
	for _, a := range ts {
		a.Ensure()
		for _, b := range us {
			b.Ensure()
			if a.Interface == b.Interface || !a.Interface && !a.Final || !b.Interface && !b.Final {
				continue
			}
			if _, ok := c.asSuper(rawType(a), b); ok {
				continue
			}
			if _, ok := c.asSuper(rawType(b), a); ok {
				continue
			}
			return true
		}
	}
	return false
}

// interClasses returns the classes t is, as emptyIntersection takes
// them: boundClasses, and Unit's, a final class too.
func (c *Checker) interClasses(t types.Type) []*types.ClassSym {
	if t.K == types.Unit {
		if u := c.u.ext.class("kotlin/Unit"); u != nil {
			return []*types.ClassSym{u}
		}
	}
	return c.boundClasses(t, nil, 0)
}

// boundClasses appends the classes t is: its own, or those of a type
// parameter's bounds. Any is none.
func (c *Checker) boundClasses(t types.Type, out []*types.ClassSym, depth int) []*types.ClassSym {
	if depth > 20 {
		return out
	}
	switch {
	case t.IsParam():
		for _, b := range t.Param().Bounds {
			out = c.boundClasses(b, out, depth+1)
		}
	case t.K == types.Class:
		out = append(out, t.C)
	case isBuiltin(t) && t.K != types.Unit && t.K != types.Range:
		if jc := c.jvmClass(t.NonNull()); jc != nil {
			out = append(out, jc)
		}
	}
	return out
}

// forkOverStubs reports whether components of intersection t are
// different instances of class type u's class.
func (c *Checker) forkOverStubs(t, u types.Type) bool {
	var sups []types.Type
	for _, comp := range t.Param().Bounds {
		if sup, ok := c.asSuper(comp.NonNull(), u.C); ok && !slices.Contains(sups, sup) {
			sups = append(sups, sup)
		}
	}
	return len(sups) > 1
}

// numericSubtype reports whether t is below u as K2 compares overloads
// with EagerLambdaAnalysis (customSubtypingForNumerics): Int is below
// Long, and UInt below ULong, unless only t takes null.
func numericSubtype(t, u types.Type) bool {
	if (t.N || t.P) && !(u.N || u.P) {
		return false
	}
	switch {
	case t.K == types.Int && u.K == types.Long:
		return true
	case isUnsigned(t) && isUnsigned(u):
		return t.C.Name == "kotlin/UInt" && u.C.Name == "kotlin/ULong"
	}
	return false
}
