package check

import (
	"slices"
	"strings"

	"github.com/barteo/kotlin-compiler-go/internal/syntax"
	"github.com/barteo/kotlin-compiler-go/internal/types"
)

// This file checks type checks and casts, x is T and x as T, and the smart
// casts that follow from them.

func (c *Checker) isExpr(x *syntax.Is) types.Type {
	st := c.value(c.standalone(x.X), noWant)
	declared := types.InvalidType
	var known []types.Type
	if v := c.narrowSym(x.X); v != nil {
		declared = v.Type
		known = append(c.earlierCasts(x.X, v), declared)
	}
	x.Target = c.checkTarget(x.Ref, st, known, true)
	orig := st
	if declared.K != types.Invalid {
		orig = declared // kotlinc checks the type before smart casts
	}
	c.impossibleIsNow(x.P, orig, st, x.Target, x.Not)
	if orig.HasVars() || st.HasVars() {
		// Of a builder's variable: checked again once it is inferred.
		c.pclaDefer(func(sub types.Subst) { c.impossibleIs(x.P, sub.Apply(orig), sub.Apply(st), x.Target, x.Not) })
	}
	c.noteTypeFacts(x, x.X, st)
	return types.BoolType
}

// impossibleIsNow is impossibleIs, for a value of type st, orig before
// smart casts, before builder inference is done: the subtype probes of a
// builder's variable, x of val x = get(), don't record that X is a B, as
// x is B says nothing of X (see narrowedTo). It is checked again once X
// is inferred.
func (c *Checker) impossibleIsNow(p syntax.Pos, orig, st, t types.Type, not bool) {
	if c.hasStub(orig) || c.hasStub(st) {
		saved := c.stubs
		c.stubs = nil
		defer func() { c.stubs = saved }()
	}
	c.impossibleIs(p, orig, st, t, not)
}

// whenIsCheck checks the is or !is condition cond of when x, whose
// subject has type st, as isExpr checks x is T.
func (c *Checker) whenIsCheck(x *syntax.When, cond *syntax.WhenCond, st types.Type) {
	orig := st
	if x.SubjVar == "" {
		if v := c.narrowSym(x.Subject); v != nil {
			orig = v.Type
		}
	}
	c.impossibleIsNow(cond.P, orig, st, cond.Target, cond.NotIs)
	if orig.HasVars() || st.HasVars() {
		c.pclaDefer(func(sub types.Subst) { c.impossibleIs(cond.P, sub.Apply(orig), sub.Apply(st), cond.Target, cond.NotIs) })
	}
	if x.SubjVar == "" {
		c.noteTypeFacts(cond, x.Subject, st)
	} else {
		c.noteTypeFacts(cond, nil, st)
		if nt := c.scope.narrowedMember(nil, x.SubjSym, st); x.SubjSym != nil && nt != st && nt.K != types.Invalid {
			// What the branches before made of the subject's variable.
			f := c.typeFacts[cond]
			f.casts = append(f.casts, nt)
			c.typeFacts[cond] = f
		}
	}
}

// typeFacts are what the check of x is T or x as T knew of x, for the
// warnings about it (see isWarnings and castNeverSucceeds): its type before
// smart casts, orig, and the types its smart casts gave it, all of
// which hold, though kc's type of x keeps only the last.
type typeFacts struct {
	orig  types.Type
	casts []types.Type
}

// noteTypeFacts records the typeFacts of the type check or cast n of x,
// whose type, smart casts included, is st. x is nil for a when's subject
// variable, which isn't smart cast.
func (c *Checker) noteTypeFacts(n any, x syntax.Expr, st types.Type) {
	f := typeFacts{orig: st}
	if x != nil {
		if v := c.narrowSym(x); v != nil && v.Type.K != types.Invalid {
			f.orig = v.Type
			for _, t := range append(c.earlierCasts(x, v), st) {
				if t != f.orig && !slices.Contains(f.casts, t) {
					f.casts = append(f.casts, t)
				}
			}
		}
	}
	if c.typeFacts == nil {
		c.typeFacts = map[any]typeFacts{}
	}
	c.typeFacts[n] = f
}

// impossibleIs reports x is T, or x !is T, that can never be true, or
// never false, as kotlinc's IMPOSSIBLE_IS_CHECK does (its RULES1): the
// type orig of x before smart casts, and T, with their type arguments
// erased, are unrelated, and one of them is a final class, or both are
// classes rather than interfaces. smart is the smart-cast type of x: if
// both it and T may be null, the check holds for null alone.
func (c *Checker) impossibleIs(p syntax.Pos, orig, smart, t types.Type, not bool) {
	if orig.K == types.Invalid || t.K == types.Invalid || c.subtype(orig, t) {
		return // a useless check, if anything
	}
	l, ok1 := c.castInfo(orig, 0)
	r, ok2 := c.castInfo(t, 0)
	if !ok1 || !ok2 || !c.rules1(l, r) {
		return
	}
	null := types.MayBeNull(smart) && types.MayBeNull(t)
	diag := "IMPOSSIBLE_IS_CHECK_ERROR"
	if null {
		diag = "IMPOSSIBLE_IS_CHECK_RELYING_ON_NULL_ERROR"
	}
	if c.file != nil && suppresses(c.file.Annotations, diag) {
		return
	}
	if null {
		c.errorf(p, "IMPOSSIBLE_IS_CHECK_RELYING_ON_NULL_ERROR", "check for instance is always '%v': %s and %s have no common instances but null", !not, orig, t)
		return
	}
	c.errorf(p, "IMPOSSIBLE_IS_CHECK_ERROR", "check for instance is always '%v': %s and %s are incompatible", not, orig, t)
}

// rules1 reports whether values of the types l and r can't be the same
// object, by kotlinc's RULES1: they are unrelated, with their type
// arguments erased, and one of them is a final class, or both are
// classes rather than interfaces.
func (c *Checker) rules1(l, r castTypeInfo) bool {
	switch {
	case l.final || r.final:
	case l.concrete && r.concrete && l.class && r.class:
	default:
		return false
	}
	return !c.erasedSub(l.parts, r.parts) && !c.erasedSub(r.parts, l.parts)
}

// intersectionInfo returns the castTypeInfo of the intersection of ts,
// as kotlinc's of a smart-cast value: a part that is a supertype of
// another adds nothing to it. It reports false if a part that does is a
// type castInfo doesn't judge.
func (c *Checker) intersectionInfo(ts []types.Type) (castTypeInfo, bool) {
	var all []types.Type
	for _, t := range ts {
		if ti, ok := c.castInfo(t, 0); ok {
			all = append(all, ti.parts...)
		} else {
			// Judged only if another part makes it redundant: Number
			// in Number & Int.
			t = t.NonNull()
			t.P = false
			all = append(all, t)
		}
	}
	var info castTypeInfo
	for i, p := range all {
		redundant := slices.ContainsFunc(all[:i], func(q types.Type) bool { return c.subtype(q, p) }) ||
			slices.ContainsFunc(all[i+1:], func(q types.Type) bool { return c.subtype(q, p) && !c.subtype(p, q) })
		if redundant {
			continue
		}
		pi, ok := c.castInfo(p, 0)
		if !ok {
			return castTypeInfo{}, false
		}
		info.parts = append(info.parts, p)
		info.final = info.final || pi.final
		info.class = info.class || pi.class
	}
	info.concrete = len(info.parts) == 1
	return info, len(info.parts) > 0
}

// castTypeInfo describes a type, as impossibleIs compares it: the
// intersection of parts, non-null types with their type arguments
// star-projected, and whether one of them is a final class, one is a
// class rather than an interface, and there is only one.
type castTypeInfo struct {
	parts                  []types.Type
	final, class, concrete bool
}

// mappedClasses are Java classes that kotlinc maps to Kotlin ones, whose
// relation to them kc's types may not show.
var mappedClasses = map[string]bool{
	"java/lang/Object": true, "java/lang/String": true, "java/lang/Integer": true, "java/lang/Long": true,
	"java/lang/Short": true, "java/lang/Byte": true, "java/lang/Character": true, "java/lang/Boolean": true,
	"java/lang/Float": true, "java/lang/Double": true, "java/lang/Void": true,
	"kotlin/Unit": true, "kotlin/Nothing": true,
}

// javaMappedKind returns the kind of the Kotlin type that kotlinc maps
// Java class name to, if kc's types tell them apart, and else Invalid.
func javaMappedKind(name string) types.Kind {
	switch name {
	case "java/lang/Object":
		return types.Any
	case "java/lang/String":
		return types.String
	}
	if boxedPlatform[name] {
		for _, k := range types.PrimKinds {
			if types.PrimOf(k).Box == name {
				return k
			}
		}
	}
	return types.Invalid
}

// castInfo returns t's castTypeInfo. It reports false for a type that
// impossibleIs doesn't judge.
func (c *Checker) castInfo(t types.Type, depth int) (castTypeInfo, bool) {
	t = t.NonNull()
	t.P = false
	switch t.K {
	case types.Bool, types.Int, types.Long, types.Double, types.Char, types.Float, types.Byte, types.Short, types.String, types.Unit:
		return castTypeInfo{parts: []types.Type{t}, final: true, class: true, concrete: true}, true
	case types.Any:
		return castTypeInfo{parts: []types.Type{t}, class: true, concrete: true}, true
	case types.Class:
		cls := t.C
		cls.Ensure()
		// kotlinc judges a Java class it maps to a Kotlin one as that:
		// java.lang.Integer as Int.
		if k := javaMappedKind(cls.Name); k != types.Invalid {
			return c.castInfo(types.Type{K: k}, depth+1)
		}
		if cls.Name == "kotlin/Unit" {
			return c.castInfo(types.UnitType, depth+1) // the object's class, of is Unit
		}
		if k := c.kotlinView(cls); k != cls {
			// As the Kotlin class: java.lang.CharSequence as CharSequence.
			if t.A != nil {
				args := make([]types.Arg, len(k.TypeParams))
				for i := range args {
					args[i] = types.Arg{V: types.Star}
				}
				return c.castInfo(types.GenericType(k, args), depth+1)
			}
			return c.castInfo(types.ClassType(k), depth+1)
		}
		if cls.Missing || mappedClasses[cls.Name] {
			return castTypeInfo{}, false
		}
		if t.A != nil {
			args := make([]types.Arg, t.A.Len())
			for i := range args {
				args[i] = types.Arg{V: types.Star}
			}
			t = types.GenericType(cls, args)
		}
		return castTypeInfo{parts: []types.Type{t}, final: cls.Final && !cls.Interface, class: !cls.Interface, concrete: true}, true
	case types.TypeParam:
		p := t.Param()
		if depth > 10 {
			return castTypeInfo{}, false
		}
		if len(p.Bounds) == 0 {
			return c.castInfo(types.AnyType, depth+1)
		}
		var info castTypeInfo
		for _, b := range p.Bounds {
			bi, ok := c.castInfo(b, depth+1)
			if !ok {
				return castTypeInfo{}, false
			}
			info.parts = append(info.parts, bi.parts...)
			info.final = info.final || bi.final
			info.class = info.class || bi.class
		}
		info.concrete = len(info.parts) == 1
		return info, true
	}
	return castTypeInfo{}, false
}

// keptJavaSub reports whether class type t has a supertype written as
// the Java class itself of a built-in type whose Kotlin class is u's or
// a subclass of it: kotlinc's casts judge class JSub : java.lang.CharSequence
// as a CharSequence.
func (c *Checker) keptJavaSub(t, u types.Type) bool {
	if t.K != types.Class || u.K != types.Class || t.C == nil || u.C == nil {
		return false
	}
	found := false
	t.C.Supertypes(func(s *types.ClassSym) bool {
		if s.JavaItself {
			k := c.kotlinView(s)
			found = k != s && (k == u.C || c.isSubclassOfJava(k, u.C.Name))
		}
		return !found
	})
	return found
}

// erasedSub reports whether the intersection of types ts is a subtype of
// the intersection of us.
func (c *Checker) erasedSub(ts, us []types.Type) bool {
	for _, u := range us {
		if !slices.ContainsFunc(ts, func(t types.Type) bool { return c.subtype(t, u) || c.keptJavaSub(t, u) }) {
			return false
		}
	}
	return true
}

func (c *Checker) asExpr(x *syntax.As) types.Type {
	st := c.castOperand(x) // see expected.go
	if x.Selectorless {
		// LIST. with its selector missing: as FIR, LIST's value
		// (coroutines/inference/expectedSomeTypesOnIllegalSelector.kt).
		x.Target = types.InvalidType
		return st
	}
	if _, ok := c.castFirst[x]; !ok {
		if c.castFirst == nil {
			c.castFirst = map[*syntax.As]types.Type{}
		}
		c.castFirst[x] = st
	}
	var known []types.Type
	if v := c.narrowSym(x.X); v != nil && c.csrOn() {
		// For context-sensitive resolution only (see csrSubjectClass).
		known = append(c.earlierCasts(x.X, v), v.Type)
	}
	t := c.checkTarget(x.Ref, st, known, false)
	x.Target = t
	c.noteTypeFacts(x, x.X, st)
	if reportedError(t) && !isDynamic(t) && !isPlaceholder(t) && st.K != types.Invalid {
		// A type that doesn't resolve (see resolveType): as in K2, the
		// members of the value are reported unresolved, v.p of val v = x
		// as Unresolved.
		return errorNotNull
	}
	if t.K == types.Invalid || st.K == types.Invalid {
		return types.InvalidType
	}
	if x.Safe {
		return t.Nullable()
	}
	if k, ok := c.castNarrow(x); ok {
		// x is a T from here on: in (x as T).f(x), (x as T) + x, and so
		// are the values that hold x's.
		c.scope.narrows = append(append(c.scope.narrows, k), c.impliedBy(k)...)
	}
	if !types.MayBeNull(t) {
		// a?.b as T, for a T that isn't nullable: a isn't null.
		c.scope.narrows = append(c.scope.narrows, c.safeReceivers(x.X)...)
	}
	if t.K == types.Class && t.C.Name == "kotlin/Unit" && !t.N {
		return types.UnitType // x as Unit, a cast to kotlin.Unit
	}
	return t
}

// earlierCasts returns the smart casts of a val x, named v, that a later
// one replaced: all of them still hold, but kc, without intersection
// types, keeps only the last in x's type. After x as Function2<A, B, C>
// and assertTrue(x is SuspendFunction1<A, C>), x is Function2<A, B, C>
// is still known.
func (c *Checker) earlierCasts(x syntax.Expr, v *types.VarSym) []types.Type {
	if _, ok := x.(*syntax.Ident); !ok || v.Mutable {
		return nil
	}
	var ts []types.Type
	for s := c.scope; s != nil; s = s.parent {
		for _, n := range s.narrows {
			if n.sym == v && n.recv == nil && !n.onlyNot {
				ts = append(ts, n.t)
			}
		}
	}
	return ts
}

// checkTarget resolves the type T of x is T or x as T, where x has type
// subject. On the JVM, type arguments are erased: is can only check them
// when the subject's type determines them, or one of the types known
// that x has, if a smart cast has changed it, which kc, without
// intersection types, no longer sees in subject: the type x is declared
// with and its earlier smart casts. as doesn't check them.
func (c *Checker) checkTarget(ref *syntax.TypeRef, subject types.Type, known []types.Type, is bool) types.Type {
	c.bareRef, c.bareSubject = ref, subject
	if is {
		c.isRef = ref
	}
	savedKnown := c.csrKnown
	c.csrKnown = known
	t := c.resolveType(ref)
	c.bareRef, c.isRef = nil, nil
	if c.bareErrs[ref] {
		// NO_TYPE_ARGUMENTS_ON_RHS: K2's type is an error type, which
		// neither smart casts the subject nor is ambiguous with a sealed
		// class's nested class of its name: is Left of an interface
		// Left<T> leaves its z unresolved
		// (regularlyResolvedNoGenericArgument.kt).
		c.csrKnown = savedKnown
		return types.InvalidType
	}
	c.csrTypeAmbiguity(ref, t, subject)
	c.csrKnown = savedKnown
	subject = c.bareSubject // with a builder's variable fixed (see bareType)
	switch {
	case t.K == types.Invalid:
		return t
	case t.K == types.Unit:
		// The kotlin.Unit object's class.
		if u := c.u.ext.class("kotlin/Unit"); u != nil {
			return types.ClassType(u)
		}
		c.errorf(ref.P, "", "cannot check for an instance of %s", t)
		return types.InvalidType
	case t.K == types.Range:
		c.errorf(ref.P, "", "cannot check for an instance of %s", t)
		return types.InvalidType
	case t.IsParam():
		if is && !t.Param().Reified && !c.paramKnown(t, subject) && !slices.ContainsFunc(known, func(k types.Type) bool { return c.paramKnown(t, k) }) {
			c.errorf(ref.P, "CANNOT_CHECK_FOR_ERASED", "cannot check for instance of erased type: %s", t)
			return types.InvalidType
		}
		if is && t.D && t.Param().Reified && !c.subtype(subject, t) && !slices.ContainsFunc(known, func(k types.Type) bool { return c.subtype(k, t) }) {
			// A reified T's T & Any is erased too, as in K2; still a
			// smart cast to it.
			c.errorf(ref.P, "CANNOT_CHECK_FOR_ERASED", "cannot check for instance of erased type: %s", t)
		}
		return t
	case t.K != types.Class:
		return t
	}
	if is && t.A != nil && !allStar(t) && !c.argsKnown(t, subject, ref) && !slices.ContainsFunc(known, func(k types.Type) bool { return c.argsKnown(t, k, ref) }) {
		if t.C.Inner && ref.Args == nil && ref.Outer == nil && !strings.Contains(ref.Name, ".") {
			// A bare inner class, in its outer class's code: K2 takes its
			// arguments, its outer class's, from the subject, as for a
			// bare type, x is B of an x: A<String>.B, and wants them
			// written where they don't follow from it.
			if u, known, _ := c.bareArgs(t.C, ref, subject); known {
				return c.nullable(u, ref)
			}
			star := types.GenericType(t.C, slices.Repeat([]types.Arg{{V: types.Star}}, len(t.A.List)))
			c.errorf(ref.P, "NO_TYPE_ARGUMENTS_ON_RHS", "%s expected for %s; use %s if you don't want to pass type arguments", countArgs(len(t.A.List)), types.ClassType(t.C), star)
			return t
		}
		// Reported, but, as in K2, still a smart cast to t.
		c.errorf(ref.P, "CANNOT_CHECK_FOR_ERASED", "cannot check for instance of erased type: %s", t)
		return t
	}
	if is && innerOfErasedLocal(t.C) && !(subject.K == types.Class && subject.C.IsSubclassOf(t.C)) {
		// An inner class of a local class that captures a function's
		// type parameter, Outer<*>.Inner in fun <E> f, has it too, as in
		// K2, though kc's type doesn't carry it.
		c.errorf(ref.P, "CANNOT_CHECK_FOR_ERASED", "cannot check for instance of erased type: %s", t)
		return types.InvalidType
	}
	if is && t.A != nil && allStar(t) {
		// x is C<*> narrows x to C<*> and its own type, whose arguments
		// it has where they follow from it: a Flow<T> that is a
		// CancellableFlow<*> is a CancellableFlow<T>. Not if they are
		// outside C's bounds, as a DeserializationStrategy<T> that is an
		// AbstractPolymorphicSerializer<*>, whose T : Any.
		if d, _, _ := c.bareArgs(t.C, ref, subject); c.argsInBounds(d) {
			return d
		}
	}
	return t
}

// paramKnown reports whether x is T, for a type parameter T that isn't
// reified, can be checked where x has type subject: as in kotlinc, if it
// is an upcast, or checks that a T? is a T that can't be null.
func (c *Checker) paramKnown(t, subject types.Type) bool {
	if subject.K == types.Invalid {
		return false
	}
	return c.subtype(subject, t) || !types.MayBeNull(t) && subject.NonNull() == t.NonNull()
}

// argsInBounds reports whether the type arguments of class type t are
// within the bounds of its class's type parameters.
func (c *Checker) argsInBounds(t types.Type) bool {
	if t.K != types.Class || t.A == nil {
		return true
	}
	ps := t.C.TypeParams
	s := classSubst(t)
	for i, a := range t.A.List {
		if a.V == types.Star || i >= len(ps) {
			continue
		}
		for _, b := range ps[i].Bounds {
			if !c.subtype(a.T, s.Apply(b)) {
				return false
			}
		}
	}
	return true
}

// bareType returns the type of class cls, written without its type
// arguments in x is C or x as C, where x has type subject: as in Kotlin,
// with the arguments that follow from the subject's type, x is List for
// an x: Collection<String> giving List<String>, and * for the others.
func (c *Checker) bareType(cls *types.ClassSym, ref *syntax.TypeRef, subject types.Type) types.Type {
	if ref == c.bareRef && ref != nil {
		// A builder's variable is fixed for the arguments, as K2 fixes
		// it on demand: OTv of provide() is GenericScopeOwnerSubtype.
		subject = c.fixedStub(subject)
		c.bareSubject = subject
	}
	t, known, _ := c.bareArgs(cls, ref, subject)
	own, hidden := localOwnParams(cls)
	n := len(c.errs)
	defer func() {
		if ref != nil && len(c.errs) > n {
			if c.bareErrs == nil {
				c.bareErrs = map[*syntax.TypeRef]bool{}
			}
			c.bareErrs[ref] = true
		}
	}()
	switch {
	case known && hidden != nil && len(own) > 0 && ref == c.bareRef && ref != nil:
		// A local class that captures its function's type parameters,
		// whose bare type K2 doesn't infer (NO_TYPE_ARGUMENTS_ON_RHS).
		star := types.GenericType(cls, append(slices.Repeat([]types.Arg{{V: types.Star}}, len(own)), hidden...))
		c.errorf(ref.P, "NO_TYPE_ARGUMENTS_ON_RHS", "%s expected for %s; use %s if you don't want to pass type arguments",
			countArgs(len(own)), types.ClassType(cls), star)
	case known || ref != c.bareRef || ref == nil || subject.IsParam():
	case subject.K == types.Invalid:
		// As kotlinc, whose subject of an error type gives no arguments.
		c.errorf(ref.P, "NO_TYPE_ARGUMENTS_ON_RHS", "%s expected for %s; use %s if you don't want to pass type arguments",
			countArgs(len(cls.TypeParams)), types.ClassType(cls), t.NonNull())
	default:
		c.errorf(ref.P, "NO_TYPE_ARGUMENTS_ON_RHS", "%s expected for %s: its type arguments don't follow from %s; use %s",
			countArgs(len(cls.TypeParams)), types.ClassType(cls), subject, t.NonNull())
	}
	return t
}

// bareArgs returns bareType's type, and whether the subject's type gives
// each of its arguments, and whether it gives one two different ones, as
// in Derived<S> : Base<S, S> for a Base<A, B>.
func (c *Checker) bareArgs(cls *types.ClassSym, ref *syntax.TypeRef, subject types.Type) (t types.Type, known, conflict bool) {
	args := make([]types.Arg, len(cls.TypeParams))
	set := make([]bool, len(args))
	for i := range args {
		args[i] = types.Arg{V: types.Star}
	}
	if s := subject.NonNull(); s.K == types.Class {
		if sup, ok := c.asSuper(s, cls); ok {
			return c.nullable(sup, ref), true, false // a supertype of the subject's
		}
		if sup, ok := c.asSuper(cls.This(), s.C); ok {
			conflict = c.unify(cls, sup, s, args, set, 0)
		}
	}
	known = !slices.Contains(set, false)
	return c.nullable(types.GenericType(cls, args), ref), known, conflict
}

// unify matches type sup, written with the type parameters of cls, with
// type s, as kotlinc does to find what x is C tells of C's arguments:
// Base<D, String> and Base<T, U> give D = T. It sets args and set, and
// reports whether a parameter matches two different arguments. Other
// mismatches are not conflicts.
func (c *Checker) unify(cls *types.ClassSym, sup, s types.Type, args []types.Arg, set []bool, depth int) bool {
	if depth > 10 || sup.K != types.Class || s.K != types.Class || sup.C != s.C || sup.A == nil || s.A == nil {
		return false
	}
	conflict := false
	for i, a := range sup.A.List {
		if i >= s.A.Len() || a.V == types.Star {
			continue
		}
		v := s.A.Get(i)
		if a.T.IsParam() && a.V == types.Inv {
			j := slices.Index(cls.TypeParams, a.T.Param())
			if j < 0 {
				continue
			}
			if a.T.N && !a.T.P && v.V != types.Star {
				// T? and String? give T = String; a Java supertype's
				// E! and String? give E = String?.
				v.T = v.T.NonNull()
			}
			if set[j] && (args[j].V != v.V || v.V != types.Star && !c.sameType(args[j].T, v.T)) {
				conflict = true
			}
			args[j], set[j] = v, true
			continue
		}
		if v.V != types.Star && c.unify(cls, a.T.NonNull(), v.T.NonNull(), args, set, depth+1) {
			conflict = true
		}
	}
	return conflict
}

func allStar(t types.Type) bool {
	for _, a := range t.A.List {
		if a.V != types.Star {
			return false
		}
	}
	return true
}

// starImplied reports whether t's type arguments are all ones its star
// projection implies, which need no check, as kotlinc's: *, out Any? or
// Any? for a parameter declared out, in Nothing or Nothing for one
// declared in, as in Map<out Any?, Any?>, whose V is out.
func starImplied(t types.Type) bool {
	if t.A == nil || t.C == nil {
		return false
	}
	ps := t.C.TypeParams
	if len(ps) != len(t.A.List) {
		return false
	}
	for i, a := range t.A.List {
		p := ps[i]
		switch {
		case a.V == types.Star:
		case (a.V == types.Out || a.V == types.Inv && p.Var == types.Out) && len(p.Bounds) == 0 && a.T.K == types.Any && a.T.N:
		case (a.V == types.In || a.V == types.Inv && p.Var == types.In) && a.T.K == types.Nothing && !a.T.N:
		default:
			return false
		}
	}
	return true
}

// argsKnown reports whether the type arguments of t, written as ref,
// follow from the subject's type: a Collection<String> that is a List is
// a List<String>. As with kotlinc, they do if the type with the arguments
// that follow from it is a subtype of t, and of the subject's type: a
// KFunction1<Int, Int> is a KFunction1<Int, Any?>, as a suspend (Int) ->
// Int that is a KSuspendFunction1 is a KSuspendFunction1<Int, Any?>.
func (c *Checker) argsKnown(t, subject types.Type, ref *syntax.TypeRef) bool {
	s := subject.NonNull()
	if c.subtype(s, t) {
		return true
	}
	if starImplied(t) {
		return true
	}
	if s.K != types.Class {
		return false
	}
	if sup, ok := c.asSuper(t, s.C); ok && c.sameType(sup, s) {
		return true
	}
	// Not if the subject's arguments conflict, as Base<D, B> for a
	// Derived<S> : Base<S, S>.
	d, _, conflict := c.bareArgs(t.C, ref, subject)
	if conflict || hasStar(d) {
		return false
	}
	if t.C != s.C {
		// Of a subclass, K2's statically known subtype has the subject's
		// projected arguments as invariant ones: a Sub<T> : Base<T> of a
		// Base<out CharSequence> is a Sub<CharSequence>, which is
		// Sub<CharSequence> and Sub<in CharSequence>. Not of the class
		// itself: a MutableList<out Any?> isn't a MutableList<Any?>.
		d = unprojected(d)
	}
	return c.subtype(d, t)
}

// unprojected returns class type t with the types of its projected
// arguments as invariant ones.
func unprojected(t types.Type) types.Type {
	if t.K != types.Class || t.A == nil || !slices.ContainsFunc(t.A.List, func(a types.Arg) bool { return a.V == types.Out || a.V == types.In }) {
		return t
	}
	args := slices.Clone(t.A.List)
	for i, a := range args {
		if a.V == types.Out || a.V == types.In {
			args[i].V = types.Inv
		}
	}
	u := types.GenericType(t.C, args)
	if t.N {
		u = u.Nullable()
	}
	return u
}

func hasStar(t types.Type) bool {
	return t.A != nil && slices.ContainsFunc(t.A.List, func(a types.Arg) bool { return a.V == types.Star })
}

// stable reports whether a variable's value can't change between a check
// and a use, so smart casts apply: a val local or parameter, or a val
// property of the program without a getter, read through this, or a
// top-level val without a getter.
func (c *Checker) stable(v *types.VarSym) bool {
	if v.Mutable {
		return isVar(v) && c.varStable(v, types.Type{})
	}
	switch v.Kind {
	case types.Param:
		if cp, ok := v.Decl.(*syntax.CtorParam); ok && cp.IsProp && cp.PropSym != nil {
			// As kotlinc has it, x of class C(var x: Int?) is the
			// property in the initializers, which may change.
			return c.stableOn(cp.PropSym, c.thisType())
		}
		return true
	case types.Local:
		// A local delegated val's getValue may return anything each
		// time: K2 never smart casts it.
		return v.Delegate == nil
	case types.BackingField:
		return true
	case types.Prop:
		return c.stableOn(v, c.thisType()) || c.stableOnNarrowedThis(v)
	case types.Global:
		return v.Getter == nil
	case types.Static:
		// A final static field of the program's Java sources, as K2 has
		// it; not of the class path's, which another version of the
		// class may make a var.
		return v.Owner != nil && v.Owner.External && c.u.ext.javaSource(v.Owner)
	}
	return false
}

// narrowSym returns the variable that a smart cast of x narrows: a stable
// variable, or this. It returns nil if x can't be smart cast.
func (c *Checker) narrowSym(x syntax.Expr) *types.VarSym {
	if obj := objectNamed(x); obj != nil {
		return c.objectSym(obj) // an object is stable: Obj.y is Int
	}
	if e := c.entrySym(x); e != nil {
		return e // so is an enum entry: E.A.text
	}
	switch x := x.(type) {
	case *syntax.Ident:
		if x.Sym != nil && x.Member == nil && c.stable(x.Sym) {
			return x.Sym
		}
		if x.Member != nil {
			return c.narrowSym(x.Member) // p of an implicit receiver, this.p
		}
	case *syntax.This:
		if x.Recv != nil {
			return x.Recv // a lambda's receiver, a parameter
		}
		return c.this
	case *syntax.NotNull:
		return c.narrowSym(x.X) // a!!.b is a.b
	case *syntax.Checked:
		return c.narrowSym(x.X) // a temporary's value: val t = a in a?.b = v
	case *syntax.Member:
		// a.b.c is stable if a.b is: a stable property of a val. So is
		// a?.b.c, which is a.b.c where a isn't null.
		prop := c.memberSym(x)
		if prop == nil {
			return nil
		}
		if this, ok := x.X.(*syntax.This); ok && this.Recv == nil {
			return prop // this.p is p, as in memberKey
		}
		// Or of a local var that no code nested in the function assigns,
		// whose assignments undo the path's smart casts (see dropMembers).
		if r := c.narrowSym(x.X); r != nil && (!r.Mutable || isVar(r) && c.varUntouched(r)) {
			k := [2]*types.VarSym{r, prop}
			if c.paths == nil {
				c.paths = map[[2]*types.VarSym]*types.VarSym{}
			}
			if p := c.paths[k]; p != nil {
				return p
			}
			p := &types.VarSym{Name: r.Name + "." + prop.Name, Type: prop.Type, Kind: types.Prop}
			c.paths[k] = p
			return p
		}
	}
	return nil
}

// isNarrowed returns the type that a value of type cur has once it is
// known to be a T. If cur isn't a subtype of T, the value is seen as a T,
// non-null if cur is: ktor's first !is T for a first: Node and a reified
// T leaves a T & Any (see declaredIfNull). An interface unrelated to a
// class type gives their intersection, as in Kotlin: an a: A? that is a B
// is an A & B, whatever expression it is passed through.
// otherInstance reports whether b is, or is a subclass of, another
// instance of generic class type a's class than a.
func (c *Checker) otherInstance(b, a types.Type) bool {
	if b.C == a.C {
		return b.A != nil && !c.subtype(b, a)
	}
	sup, ok := c.asSuper(b, a.C)
	return ok && sup.A != nil && !c.subtype(sup, a)
}

func (c *Checker) isNarrowed(cur, t types.Type) types.Type {
	return c.narrowedTo(cur, t, true)
}

// narrowedTo is isNarrowed; subclass is whether a subclass of another
// instance of cur's generic class is intersected with cur, as after an
// is or a cast, not an identity, which kc's overload resolution by a
// lambda's result would then see differently from K2's.
func (c *Checker) narrowedTo(cur, t types.Type, subclass bool) types.Type {
	if c.stub(cur.Flex().NonNull()) != nil && t.K != types.Invalid {
		// A value of a builder's variable X, x of val x = get(), is an
		// X & B after x is B or x as B, which says nothing of X: K2
		// infers X from put(A.of()) alone. So no subtype probe here
		// records X <: B.
		saved := c.stubs
		c.stubs = nil
		defer func() { c.stubs = saved }()
		r := c.narrowedTo(cur, t, subclass)
		if r.K != types.Invalid && r != cur && !r.IsParam() {
			r = c.intersect([]types.Type{r, cur})
		}
		return r
	}
	if t.K == types.Nothing && !t.N && cur.K != types.Nothing && cur.K != types.Invalid {
		// x is Nothing: K2's Nothing with x's members (see nothingOf).
		return c.nothingOf(cur)
	}
	if c.subtype(cur.NonNull(), t) {
		if types.MayBeNull(t) {
			if t.IsParam() && !c.subtype(cur, t) && (c.subtype(t, cur) || cur.K == types.Null || cur.K == types.Nothing) {
				// t: T? is T & T?, a T, after t is T, as a t known
				// to be null is a Nothing? & T.
				return t
			}
			return cur
		}
		return cur.NonNull()
	}
	if i, ok := c.castToParam(cur, t); ok {
		return i
	}
	if t.IsParam() && !types.MayBeNull(cur) {
		return t.NonNull()
	}
	if i, ok := c.narrowedIntersection(cur, t); ok {
		return i
	}
	if i, ok := c.paramIntersection(cur, t); ok {
		return i
	}
	if a, b := cur.Flex().NonNull(), t.NonNull(); a.K == types.Class && b.K == types.Class && a.A != nil && (subclass || a.C == b.C) && c.otherInstance(b, a) {
		// Two instances of a generic class, Inv<T> & Inv<A> for an f of
		// Inv<T> after f as Inv<A>, the cast's type first: K2's fork of
		// them takes the first that leaves no errors; so is a subclass
		// of another instance, B & A<T> for an a of A<T> after a is B, for
		// a B : A<Int>.
		i := c.intersect([]types.Type{b, a})
		if types.MayBeNull(t) && types.MayBeNull(cur) {
			i = i.Nullable()
		}
		return i
	}
	if a, b := cur.Flex().NonNull(), t.NonNull(); a.IsIntersection() && b.K == types.Class && b.A != nil && slices.ContainsFunc(a.Param().Bounds, func(x types.Type) bool {
		return x.K == types.Class && x.A != nil && (subclass || x.C == b.C) && c.otherInstance(b, x)
	}) {
		// And a third: l as L<A, B>, then l as L<A?, B?>, keeps both of
		// an l of L<A, B?>, the last cast's first.
		i := c.intersect(append([]types.Type{b}, a.Param().Bounds...))
		if types.MayBeNull(t) && types.MayBeNull(cur) {
			i = i.Nullable()
		}
		return i
	}
	if !types.MayBeNull(cur) && cur.K != types.Invalid && types.MayBeNull(t) && !t.P {
		// A value that isn't null is a T, not a T?, after it is T?: n
		// of n is String? for n: Any.
		return t.NonNull()
	}
	return t
}

// paramIntersection returns t & cur for a smart cast of a value of a type
// parameter's type cur to a class type t, as K2 has it: o of type T is
// a String & T after o is String, which is still a T, as listOf(o) for
// an expected Collection<T> needs. Not to a primitive type or a value
// class, whose values are represented otherwise.
func (c *Checker) paramIntersection(cur, t types.Type) (types.Type, bool) {
	a, b := cur.Flex(), t.NonNull()
	if a.K != types.TypeParam || a.IsIntersection() || types.IsValue(b) {
		return types.InvalidType, false
	}
	switch {
	case b.K == types.String, types.IsPrimitiveKind(b.K):
	case b.K == types.Class:
		b.C.Ensure()
		if b.C.Func || b.HasVars() {
			return types.InvalidType, false
		}
	default:
		return types.InvalidType, false
	}
	i := c.intersect([]types.Type{b, a.NonNull()})
	if types.MayBeNull(t) && types.MayBeNull(cur) {
		i = i.Nullable()
	}
	return i, true
}

// castToParam returns t & cur for a smart cast of a value of type cur,
// a type parameter's or a class type, to a type parameter's type t: x of
// type T is an R & T after x is R, for a reified R, which both listOf(x)
// for a List<T> and a call that takes an R need. Not of a primitive type
// or a value class, whose values are represented otherwise.
func (c *Checker) castToParam(cur, t types.Type) (types.Type, bool) {
	a, b := cur.Flex().NonNull(), t.NonNull()
	if b.K != types.TypeParam || b.IsIntersection() || types.IsValue(a) {
		return types.InvalidType, false
	}
	if !intersectableCast(a) && (a.K != types.TypeParam || a.IsIntersection()) {
		return types.InvalidType, false
	}
	if types.MayBeNull(t) && types.MayBeNull(cur) {
		if t.N {
			return c.intersect([]types.Type{b.Nullable(), a.Nullable()}), true
		}
		// Null only if both type arguments are nullable: an R, which
		// isn't an (R & T)?.
		if c.subtype(t, cur) {
			return t, true
		}
		return c.internIntersection([]types.Type{t, cur}), true
	}
	return c.intersect([]types.Type{b, a}), true
}

// intersectableCast reports whether a smart cast can intersect class or
// builtin type t with another: also Box<T> of a type parameter T of the
// code, but no type with a variable of a call that is being inferred.
func intersectableCast(t types.Type) bool {
	if t = t.Flex().NonNull(); t.K == types.Class {
		return !t.HasVars()
	}
	return intersectable(t)
}

// narrowedIntersection returns cur & t for a smart cast of a value of
// type cur to an unrelated t, where one of them is an interface, both are
// Kotlin or Java class types, or final builtin
// types (String, Int), and t is no subclass of cur's class: t & cur. An
// intersection of a final class with an unrelated one has no values, but
// K2 types it so: after x !is A, x !is B and x is Int, x is an Int & A &
// B, and after a as UByte, a String a is a UByte & String.
func (c *Checker) narrowedIntersection(cur, t types.Type) (types.Type, bool) {
	a, b := cur.Flex().NonNull(), t.NonNull()
	if a.IsIntersection() && (b.K == types.Class && intersectableCast(b) && !b.C.Func || finalBuiltin(b)) && !c.subtype(b, a) {
		// A further smart cast of an intersection adds to it: b of a
		// class B that is an A and a C is a C & A & B. Each component
		// must be intersectable with the target.
		ensureClass(b)
		for _, u := range a.Param().Bounds {
			if !(u.K == types.Class && intersectableCast(u) || finalBuiltin(u)) {
				return types.InvalidType, false
			}
			if c.subtype(u, b) {
				continue
			}
			ensureClass(u)
			if !isInterface(u) && !isInterface(b) && !c.subtype(b, u) {
				return types.InvalidType, false
			}
		}
		i := c.intersect(append([]types.Type{b}, a.Param().Bounds...))
		if types.MayBeNull(t) && types.MayBeNull(cur) {
			i = i.Nullable()
		}
		return i, true
	}
	classLike := func(t types.Type) bool {
		return t.K == types.Class && intersectableCast(t) && !t.C.Func || finalBuiltin(t)
	}
	if !classLike(a) || !classLike(b) || c.subtype(b, a) {
		return types.InvalidType, false
	}
	ensureClass(a)
	ensureClass(b)
	if !isInterface(a) && !isInterface(b) && !c.disjointClasses(a, b) {
		return types.InvalidType, false
	}
	// The target first, whose members win, as they did when the value
	// was seen as a T alone; the class erases it either way.
	i := c.intersect([]types.Type{b, a})
	if types.MayBeNull(t) && types.MayBeNull(cur) {
		i = i.Nullable()
	}
	return i, true
}

// finalBuiltin reports whether t is String or a primitive type, final
// classes that kc represents as builtin types.
func finalBuiltin(t types.Type) bool {
	return t.K == types.String || types.IsPrimitiveKind(t.K)
}

func ensureClass(t types.Type) {
	if t.K == types.Class {
		t.C.Ensure()
	}
}

func isInterface(t types.Type) bool {
	return t.K == types.Class && t.C.Interface
}

// needsCast reports whether a value read as type from needs a cast to be
// used as type to: whether a smart cast changes its class, beyond making
// it non-null.
func needsCast(from, to types.Type) bool {
	from, to = from.Nullable(), to.Nullable()
	if from == to {
		return false // the same descriptor
	}
	d1, ok1 := types.Desc(from)
	d2, ok2 := types.Desc(to)
	return ok1 && ok2 && d1 != d2 && to.K != types.Nothing && to.K != types.Null
}

// newThis returns the symbol that smart casts of this in a class's code
// narrow, or nil outside classes.
func newThis(cls *types.ClassSym) *types.VarSym {
	if cls == nil {
		return nil
	}
	return &types.VarSym{Name: "this", Type: cls.This(), Kind: types.Param}
}

// stableOnNarrowedThis reports whether val p of this is stable on the
// type a smart cast has given this (see stableOn).
func (c *Checker) stableOnNarrowedThis(p *types.VarSym) bool {
	t, ok := c.narrowedThis()
	if this := c.thisType(); !ok || p.Owner == nil || this.K != types.Class || this.C == nil || !this.C.IsSubclassOf(p.Owner) {
		return false // not this's own property, but an outer this's
	}
	return c.stableOn(p, t)
}

// narrowedThis returns the type of this if a smart cast has changed it.
func (c *Checker) narrowedThis() (types.Type, bool) {
	if c.this == nil {
		return types.InvalidType, false
	}
	t := c.scope.narrowed(c.this)
	return t, t != c.this.Type
}

// thisMember checks a name as a member of this once a smart cast has
// changed this's type: in when (this) { is Leaf -> value }, value is
// this.value. It reports false if the smart-cast type has no such member.
func (c *Checker) thisMember(x *syntax.Ident) (types.Type, bool) {
	if _, ok := c.narrowedThis(); !ok {
		return types.InvalidType, false
	}
	this := &syntax.This{Class: true} // not a lambda's receiver
	this.P = x.P
	m := &syntax.Member{X: this, Name: x.Name}
	m.P = x.P
	n := len(c.errs)
	t := c.expr(m, noWant)
	if len(c.errs) > n {
		c.errs = c.errs[:n]
		return types.InvalidType, false
	}
	x.Member = m
	return t, true
}

// thisMethods returns the methods named name of this's smart-cast type.
func (c *Checker) thisMethods(name string) bool {
	t, ok := c.narrowedThis()
	if !ok {
		return false
	}
	ts := []types.Type{t}
	if nn := t.NonNull(); nn.IsIntersection() {
		// Any of an intersection's components, A & B after this is A
		// and this is B.
		ts = nn.Param().Bounds
	}
	for _, t := range ts {
		if cls := c.classOf(t); cls != nil && len(c.javaMethods(cls, name)) > 0 {
			return true
		}
	}
	return false
}

// coverage is what the branches of a when with a subject cover, for its
// exhaustiveness.
type coverage struct {
	null, isTrue, isFalse bool
	entries               map[string]bool   // enum entries
	classes               []*types.ClassSym // is checks, and objects compared with
	// owned are the enum entries by their enum, for an enum below a
	// sealed type: C.A and C.B of an enum C : Base, for a Base subject.
	owned map[*types.ClassSym]map[string]bool
	// types are the types of is checks, which cover a subject of a
	// subtype: is Int, with null, an Int?, and is List<*> a List<T>.
	types []types.Type
	// not are the classes of !is checks, which cover the subclasses of
	// a sealed type that aren't theirs, as K2 has it: is First and
	// !is First cover a Sealed.
	not []*types.ClassSym
}

// add records a condition that compares the subject with x.
func (cv *coverage) add(x syntax.Expr) {
	if t := x.Type(); t.K == types.Null || t.K == types.Nothing && t.N {
		// Any value of type Nothing?, as nullableNothing(), is null.
		cv.null = true
		return
	}
	switch x := x.(type) {
	case *syntax.NullLit:
		cv.null = true
	case *syntax.BoolLit:
		cv.isTrue = cv.isTrue || x.Val
		cv.isFalse = cv.isFalse || !x.Val
	case *syntax.Ident:
		if x.Member != nil {
			cv.add(x.Member) // an imported entry
			return
		}
		if x.Object != nil {
			cv.classes = append(cv.classes, x.Object)
		}
		if x.Sym != nil && x.Sym.Kind == types.Static {
			cv.entry(x.Sym.Name)
			cv.ownedEntry(x.Sym.Owner, x.Sym.Name)
		}
	case *syntax.Member:
		if x.Object != nil {
			cv.classes = append(cv.classes, x.Object)
		}
		if x.Field != nil {
			cv.entry(x.Field.Name)
			cv.ownedEntry(x.Field.Owner, x.Field.Name)
		}
	}
}

func (cv *coverage) ownedEntry(cls *types.ClassSym, name string) {
	if cls == nil {
		return
	}
	if cv.owned == nil {
		cv.owned = map[*types.ClassSym]map[string]bool{}
	}
	if cv.owned[cls] == nil {
		cv.owned[cls] = map[string]bool{}
	}
	cv.owned[cls][name] = true
}

func (cv *coverage) entry(name string) {
	if cv.entries == nil {
		cv.entries = map[string]bool{}
	}
	cv.entries[name] = true
}

// merge adds what o covers.
func (cv *coverage) merge(o *coverage) {
	cv.null = cv.null || o.null
	cv.isTrue = cv.isTrue || o.isTrue
	cv.isFalse = cv.isFalse || o.isFalse
	for e := range o.entries {
		cv.entry(e)
	}
	for cls, es := range o.owned {
		for e := range es {
			cv.ownedEntry(cls, e)
		}
	}
	cv.classes = append(cv.classes[:len(cv.classes):len(cv.classes)], o.classes...)
	cv.types = append(cv.types[:len(cv.types):len(cv.types)], o.types...)
	cv.not = append(cv.not[:len(cv.not):len(cv.not)], o.not...)
}

// empty reports whether cv covers nothing.
func (cv *coverage) empty() bool {
	return !cv.null && !cv.isTrue && !cv.isFalse && len(cv.entries) == 0 && len(cv.classes) == 0 && len(cv.types) == 0 && len(cv.not) == 0
}

// covers reports whether the branches cover every value of a subject of
// type t: true and false, every enum entry, or every subclass of a sealed
// class, and null if t is nullable.
func (c *Checker) covers(t types.Type, cv *coverage) bool {
	if t.K == types.Nothing {
		return true // no value: when (n) {} for an n: Nothing
	}
	if isDynamic(t) {
		// K2's dynamic, Nothing..Any?, which is Any? to exhaustiveness:
		// is Any doesn't cover null.
		t = types.AnyType.Nullable()
	}
	if types.MayBeNull(t) && !t.P && !cv.null && !slices.ContainsFunc(cv.types, types.AcceptsNull) {
		return false // is String? covers null
	}
	if t.K == types.Null {
		return true // a subject known to be null, which null covers
	}
	t = t.NonNull()
	for _, it := range cv.types {
		// An is check of a supertype: is Int of an Int?, with null.
		if c.subtype(t, it) {
			return true
		}
	}
	switch {
	case t.K == types.Bool:
		return cv.isTrue && cv.isFalse
	case t.IsIntersection():
		// A subject smart cast to A & B is covered as an A or a B: as a
		// sealed I1 after require(x is I2).
		for _, b := range t.Param().Bounds {
			if c.covers(b, cv) {
				return true
			}
		}
		return false
	case t.K == types.TypeParam:
		// A value of a type parameter's type is a value of each of its
		// bounds, as in K2: when (e) over a T : MyEnum covers its
		// entries. A T & Any of a T : Sealed? is a Sealed.
		for _, b := range t.Param().Bounds {
			if t.D {
				b = b.NonNull()
			}
			if c.covers(b, cv) {
				return true
			}
		}
		return false
	case t.K != types.Class:
		return false
	}
	cls := t.C
	cls.Ensure()
	if cls.Entries != nil && !slices.ContainsFunc(cv.classes, cls.IsSubclassOf) {
		for _, e := range cls.Entries {
			if !cv.entries[e] {
				return false
			}
		}
		return true
	}
	return c.sealedCovered(cls, cv, nil)
}

// sealedCovered reports whether the branches cover every instance of cls:
// cls or one of its supertypes is among the classes of is checks, cls is
// an enum whose entries are all compared with, or cls is sealed and each
// of its subclasses is covered. A subclass of a sealed type, among those
// of root, is covered by a !is check of a class it isn't related to.
func (c *Checker) sealedCovered(cls *types.ClassSym, cv *coverage, root *types.ClassSym) bool {
	for _, k := range cv.classes {
		if cls.IsSubclassOf(k) {
			return true
		}
	}
	if root != nil {
		for _, n := range cv.not {
			if !cls.IsSubclassOf(n) && !n.IsSubclassOf(cls) {
				return true
			}
		}
	}
	cls.Ensure()
	if root != nil && cls.Entries != nil {
		for _, e := range cls.Entries {
			if !cv.owned[cls][e] {
				return false
			}
		}
		return true
	}
	if !cls.Sealed || javaOpenSealed(cls) {
		return false
	}
	if root == nil {
		if len(cls.Subclasses) == 0 {
			return false // kotlinc wants else in a when over a sealed class with no subclasses
		}
		root = cls
	}
	for _, s := range cls.Subclasses {
		if !c.sealedCovered(s, cv, root) {
			return false
		}
	}
	return true
}

// enumerable reports whether a when over a subject of type t must be
// exhaustive even as a statement: t is Boolean, an enum or a sealed class.
func enumerable(t types.Type) bool {
	return enumerableDepth(t, 0)
}

// enumerableDepth is enumerable, true too of a type parameter with an
// enumerable bound.
func enumerableDepth(t types.Type, depth int) bool {
	t = t.NonNull()
	switch {
	case t.IsParam() && depth < 20:
		for _, b := range t.Param().Bounds {
			if enumerableDepth(b, depth+1) {
				return true
			}
		}
		return false
	case t.K == types.Bool:
		return true
	case t.K == types.Class:
		t.C.Ensure()
		return t.C.Entries != nil || t.C.Sealed
	}
	return false
}

// innerOfErasedLocal reports whether cls is an inner class of a local
// class that captures a type parameter of a function around it that
// isn't reified.
func innerOfErasedLocal(cls *types.ClassSym) bool {
	if !cls.Inner {
		return false
	}
	for o := cls.Outer; o != nil; o = o.Outer {
		_, hidden := localOwnParams(o)
		for _, a := range hidden {
			if p := a.T.Param(); p != nil && !p.Reified {
				if _, ok := p.Owner.(*types.FunSym); ok {
					return true
				}
			}
		}
		if !o.Inner {
			break
		}
	}
	return false
}
