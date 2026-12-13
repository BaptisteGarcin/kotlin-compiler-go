package check

import (
	"slices"

	"github.com/barteo/kotlin-compiler-go/internal/syntax"
	"github.com/barteo/kotlin-compiler-go/internal/types"
)

// narrowing returns the smart casts implied by cond being true or false.
func (c *Checker) narrowing(cond syntax.Expr) (whenTrue, whenFalse []narrow) {
	leaf := false
	switch x := cond.(type) {
	case *syntax.Binary:
		leaf = x.Op == syntax.EQ || x.Op == syntax.NE || x.Op == syntax.EQ_EQ_EQ || x.Op == syntax.NOT_EQ_EQ
	case *syntax.Call, *syntax.Is:
		leaf = true
	}
	if leaf {
		// What it says of a var it assigns, x of x?.let { x = null; 1 }
		// != null, was true of its old value.
		if vars := c.watchedVars(cond); len(vars) > 0 {
			defer func() { whenTrue, whenFalse = c.notOf(vars, whenTrue), c.notOf(vars, whenFalse) }()
		}
	}
	switch x := cond.(type) {
	case *syntax.Binary:
		switch x.Op {
		case syntax.EQ, syntax.NE, syntax.EQ_EQ_EQ, syntax.NOT_EQ_EQ:
			defer func() { whenTrue, whenFalse = c.equalExclusions(x, whenTrue, whenFalse) }()
			if t, f, ok := c.boolEquality(x); ok {
				return t, f
			}
			var k narrow
			ok := false
			ynull, xnull := isNull(x.Y), isNull(x.X)
			if ynull {
				k, ok = c.chainKeyOf(x.X)
			} else if xnull {
				k, ok = c.chainKeyOf(x.Y)
			}
			var n, null []narrow
			if ynull {
				null = c.callNull(x.X)
			} else if xnull {
				null = c.callNull(x.Y)
			}
			if ok && !types.MayBeNull(k.t) && k.t.K != types.Invalid && k.t.K != types.Nothing {
				// One known not to be null that is: as K2's
				// Nothing? & T, a T that can't be (see nothingOf).
				kn := k
				kn.t = c.nothingOf(k.t)
				null = append([]narrow{kn}, null...)
			}
			if ok && types.MayBeNull(k.t) {
				kn := k
				kn.t = types.NullType
				null = append([]narrow{kn}, null...)
				base := k.t
				if id, isID := unchecked(nullSide(x)).(*syntax.Ident); isID {
					if v := c.narrowSym(id); v != nil {
						base = v.Type
					}
				}
				if t, ok := c.nonNullOf(k.t, base); ok {
					k.t = t
				} else {
					k.t = k.t.NonNull()
				}
				n = append([]narrow{k}, c.impliedBy(k)...)
			} else if ok && k.t.K == types.Invalid && !k.t.D {
				k.t = errorNotNull // see reportedError
				n = []narrow{k}
			}
			// a?.b != null, and a?.b == c where c isn't null, mean that a
			// isn't null.
			eq := x.Op == syntax.EQ || x.Op == syntax.EQ_EQ_EQ
			switch {
			case ynull:
				n = append(append(append(n, c.safeReceivers(x.X)...), c.safeCastNonNull(x.X)...), c.callNonNull(x.X)...)
			case xnull:
				n = append(append(append(n, c.safeReceivers(x.Y)...), c.safeCastNonNull(x.Y)...), c.callNonNull(x.Y)...)
			case nonNull(x.Y.Type()):
				n, eq = c.equalNonNull(x.X, true), !eq
			case nonNull(x.X.Type()):
				n, eq = c.equalNonNull(x.Y, true), !eq
			}
			whenTrue, whenFalse = null, n
			if !eq {
				whenTrue, whenFalse = n, null
			}
			// a === b, where b is of a class type, means that a is one too:
			// ktor's prev === this.
			if same := c.identNarrows(x); len(same) > 0 {
				if x.Op == syntax.EQ_EQ_EQ || x.Op == syntax.EQ {
					whenTrue = append(whenTrue[:len(whenTrue):len(whenTrue)], same...)
				} else {
					whenFalse = append(whenFalse[:len(whenFalse):len(whenFalse)], same...)
				}
			}
			// With StrictEquals, a == b true makes b of the equality bound
			// of a's type.
			if bound := c.equalityBoundNarrows(x); len(bound) > 0 {
				if x.Op == syntax.EQ {
					whenTrue = append(whenTrue[:len(whenTrue):len(whenTrue)], bound...)
				} else {
					whenFalse = append(whenFalse[:len(whenFalse):len(whenFalse)], bound...)
				}
			}
			// f(x) == Unit: f returned, whichever way the comparison
			// goes, so its contract's returns() implies holds; as did
			// the operator get of a[i] == 0.
			for _, side := range []syntax.Expr{x.X, x.Y} {
				if call := contractCallOf(side); call != nil {
					if ran := c.contractNarrows(call, -1); len(ran) > 0 {
						whenTrue = append(whenTrue[:len(whenTrue):len(whenTrue)], ran...)
						whenFalse = append(whenFalse[:len(whenFalse):len(whenFalse)], ran...)
					}
				}
			}
			if len(whenTrue) == 0 && len(whenFalse) == 0 {
				return nil, nil
			}
			return whenTrue, whenFalse
		case syntax.AND:
			// The right side ran if a && b is true: its x!! smart-cast x.
			// The right side's smart casts build on the left's: x is Int?
			// && x != null makes x an Int. As in K2, the right side of
			// false && b, which never runs, smart-casts nothing.
			if lit, ok := x.X.(*syntax.BoolLit); ok && !lit.Val {
				return nil, nil
			}
			t1, f1 := c.narrowing(x.X)
			c.push()
			c.scope.narrows = t1
			t2, f2 := c.narrowing(x.Y)
			c.pop()
			if neverCompletes(x.Y) {
				// a != null && throw E() is never true: as in K2, code
				// that can't be reached learns nothing. It is false
				// where a is.
				return nil, f1
			}
			if endsFalse(x.Y) {
				// a && (b || throw E()) && false...: never true either.
				return nil, c.eitherNarrows(f1, t1, f2)
			}
			if isTrue(x.Y) {
				// a && true is false where a is.
				return t1, f1
			}
			// So did its casts: x of b && x as Boolean.
			return append(append(t1[:len(t1):len(t1)], t2...), c.ranNarrows(x.Y)...), c.eitherNarrows(f1, t1, f2)
		case syntax.ELVIS:
			return c.elvisNarrowing(x)
		case syntax.PLUS, syntax.MINUS, syntax.STAR, syntax.SLASH, syntax.PERCENT:
			// a + b of an operator function: what its contract says,
			// as kotlinc reads it even where it reports the contract
			// (CONTRACT_NOT_ALLOWED, KT-77175).
			if x.Call != nil {
				return c.narrowing(x.Call)
			}
		case syntax.LT, syntax.GT, syntax.LE, syntax.GE:
			// a < b of an operator compareTo, which returned whichever
			// way the comparison goes: its returns() implies holds.
			if x.Call != nil {
				if ran := c.contractNarrows(x.Call, -1); len(ran) > 0 {
					return ran, ran
				}
			}
		case syntax.IN, syntax.NOT_IN:
			// x in r of an operator contains whose contract says what
			// its result does.
			if x.Call == nil || x.Call.Sym == nil || len(x.Call.Sym.Implies) == 0 {
				break
			}
			t, f := c.narrowing(x.Call)
			if x.Op == syntax.NOT_IN {
				return f, t
			}
			return t, f
		case syntax.OR:
			if isTrue(x.X) {
				return nil, nil // as false && b
			}
			if lit, ok := x.X.(*syntax.BoolLit); ok && !lit.Val {
				return c.narrowing(x.Y) // false || b is b
			}
			t1, f1 := c.narrowing(x.X)
			c.push()
			c.scope.narrows = f1
			t2, f2 := c.narrowing(x.Y)
			c.pop()
			if neverCompletes(x.Y) {
				return t1, nil // never false; true where a is
			}
			if endsFalse(x.Y) {
				// a || (b && throw E()) is true only where a is.
				return t1, append(append(f1[:len(f1):len(f1)], f2...), c.ranNarrows(x.Y)...)
			}
			if lit, ok := x.Y.(*syntax.BoolLit); ok && !lit.Val {
				return t1, f1 // a || false is true where a is
			}
			return c.eitherNarrows(t1, f1, t2), append(append(f1[:len(f1):len(f1)], f2...), c.ranNarrows(x.Y)...)
		}
	case *syntax.Unary:
		if x.Call != nil {
			// -x, +x or !x of an operator function: what its contract
			// says (AllowContractsOnSomeOperators).
			return c.narrowing(x.Call)
		}
		if x.Op == syntax.NOT {
			t, f := c.narrowing(x.X)
			return f, t
		}
	case *syntax.Call:
		if m, ok := x.Fun.(*syntax.Member); ok && x.Builtin == types.Bitwise && m.Name == "not" && len(x.Args) == 0 && !m.Safe {
			// x.not() is !x.
			t, f := c.narrowing(m.X)
			return f, t
		}
		// A contract's returns(true) implies (p != null), and false.
		// A Boolean returned is not null either: returnsNotNull()'s, and
		// returns()'s holds where it returned anything.
		whenTrue, whenFalse = c.condContractNarrows(x)
		if n := c.equalsCallNarrows(x); len(n) > 0 {
			// a.equals(b) true: b is of the equality bound of a's equals.
			whenTrue = append(whenTrue[:len(whenTrue):len(whenTrue)], n...)
		}
		return whenTrue, whenFalse
	case *syntax.NotNull:
		if call, ok := x.X.(*syntax.Call); ok {
			// if (f(v)!!): what f's Boolean? result says, as f(v)'s.
			return c.narrowing(call)
		}
	case *syntax.Ident:
		if x.Member == nil && x.Sym != nil {
			if n, ok := c.conds[x.Sym]; ok {
				return c.stableConds(n[0]), c.stableConds(n[1])
			}
			// A local that holds the value of a Boolean val (see alias),
			// as b of val a = x != null; var b = a, says what it says.
			for _, p := range c.sameAs[flowKey{sym: x.Sym}] {
				if n, ok := c.conds[p.sym]; ok && p.recv == nil && (!isVar(x.Sym) || c.varStable(x.Sym, types.Type{})) {
					return c.stableConds(n[0]), c.stableConds(n[1])
				}
			}
		}
		if call := readCall(x); call != nil {
			return c.condContractNarrows(call)
		}
	case *syntax.Is:
		if x.Target.K == types.Invalid {
			return nil, nil
		}
		// a?.b is T, for a T that isn't nullable, tells a isn't null.
		var safe []narrow
		if !types.MayBeNull(x.Target) {
			safe = c.safeReceivers(x.X)
		}
		k, ok := c.narrowKeyOf(x.X)
		if m, isSafe := x.X.(*syntax.Member); isSafe && m.Safe && !ok && safe != nil {
			k, ok = c.memberKey(m, m.Type())
		}
		if !ok {
			if sk, sok := c.shadowKeyOf(x.X); sok {
				// A property that isn't stable: see shadowKeyOf.
				sk.t = x.Target
				if x.Not {
					return nil, append(safe, sk)
				}
				return append(safe, sk), nil
			}
			if x.Not {
				return nil, safe
			}
			return safe, nil
		}
		// Where it isn't a T, a when over it needn't cover T.
		// Where it is one, nor the subclasses of a sealed class that T
		// isn't.
		var not []narrow
		var others *coverage
		base := k.t
		if v := c.narrowSym(x.X); v != nil {
			base = v.Type
		}
		if t, ok := c.notIsNarrowed(k.t, base, x.Target); ok {
			kn := k
			kn.t = t
			not = []narrow{kn}
			if t.K != types.Null && t.K != types.Nothing {
				not = append(not, c.impliedBy(kn)...)
			}
		}
		if x.Target.K == types.Class && !types.MayBeNull(x.Target) {
			not = c.excluding(nil, k, &coverage{classes: []*types.ClassSym{x.Target.C}})
			// Not of a check that makes an intersection, A & B for
			// an A checked to be a B: as in K2, a when over it must
			// cover A's or B's sealed subclasses, whichever of the two
			// it covers, without the ones of A's that aren't B's.
			if st := k.t.NonNull(); st.K == types.Class && x.Target.C.IsSubclassOf(st.C) {
				others = &coverage{}
				otherSubclasses(st.C, x.Target.C, others)
			}
		}
		key := k
		k.t = c.isNarrowed(k.t, x.Target)
		n := append(append([]narrow{k}, safe...), c.impliedBy(k)...)
		if others != nil && !others.empty() {
			n = c.excluding(n, key, others)
		}
		if x.Not {
			return not, n
		}
		return n, not
	case *syntax.Member:
		// A getter's contract: returns(true) implies (this@p != null)
		// (AllowContractsOnPropertyAccessors).
		if call := readCall(x); call != nil {
			return c.condContractNarrows(call)
		}
	}
	return nil, nil
}

// notIsNarrowed returns the type of a value of type cur, declared as
// base, where it isn't a target, as K2's data flow has it: x is Any is
// x != null, so it is null; and a null is a T?, x is Any? among those,
// so what isn't one isn't null, as what isn't a Nothing?. ok is false
// where that tells nothing.
func (c *Checker) notIsNarrowed(cur, base, target types.Type) (t types.Type, ok bool) {
	if !types.MayBeNull(cur) || cur.K == types.Invalid || target.P || target.K == types.Invalid {
		return cur, false
	}
	switch {
	case target.K == types.Null:
		// x !is Nothing?, which only null is.
		if cur.K == types.Null {
			return cur, false
		}
		return c.nonNullOf(cur, base)
	case target.K == types.Any && !target.N:
		if cur.K == types.Null {
			return cur, false
		}
		return types.NullType, true
	case target.N:
		return c.nonNullOf(cur, base)
	}
	return cur, false
}

// neverCompletes reports whether x, a checked expression, is of type
// Nothing: it always jumps.
func neverCompletes(x syntax.Expr) bool {
	t := x.Type()
	return t.K == types.Nothing && !t.N
}

// endsFalse reports whether condition x, if it completes, is false
// because the rest of it jumps: b && throw E(), or a || b of two such.
// Not the literal false, which K2's data flow takes as any condition:
// x is A && false smart-casts x where it is true.
func endsFalse(x syntax.Expr) bool {
	switch e := unchecked(x).(type) {
	case *syntax.Unary:
		return e.Op == syntax.NOT && e.Call == nil && endsTrue(e.X)
	case *syntax.Binary:
		switch e.Op {
		case syntax.AND:
			return neverCompletes(e.X) || neverCompletes(e.Y) || endsFalse(e.X) || endsFalse(e.Y)
		case syntax.OR:
			return endsFalse(e.X) && endsFalse(e.Y)
		}
	}
	return false
}

// endsTrue is endsFalse for a condition that, if it completes, is true:
// b || return, or a && b of two such.
func endsTrue(x syntax.Expr) bool {
	switch e := unchecked(x).(type) {
	case *syntax.Unary:
		return e.Op == syntax.NOT && e.Call == nil && endsFalse(e.X)
	case *syntax.Binary:
		switch e.Op {
		case syntax.OR:
			return neverCompletes(e.X) || neverCompletes(e.Y) || endsTrue(e.X) || endsTrue(e.Y)
		case syntax.AND:
			return endsTrue(e.X) && endsTrue(e.Y)
		}
	}
	return false
}

// nullSide returns the side of x, a comparison with null, that isn't
// the null literal.
func nullSide(x *syntax.Binary) syntax.Expr {
	if isNull(x.Y) {
		return x.X
	}
	return x.Y
}

// nonNullOf returns the type of a value of type cur, declared as base,
// where it isn't null. Of one known to be null, which K2 types as an
// intersection with Nothing whose members are base's, kc, without such
// intersections, takes base's non-null type, so that its members stay
// resolved; ok is false if there is none.
func (c *Checker) nonNullOf(cur, base types.Type) (types.Type, bool) {
	if cur.K != types.Null {
		return cur.NonNull(), true
	}
	if base.K == types.Invalid || base.K == types.Null || base.K == types.Nothing || !types.MayBeNull(base) {
		return cur, false
	}
	return c.nothingOf(base), true
}

// assertedType returns the type of x, of the smart cast type cur, after
// x!!: where x is known to be null, as K2 the Nothing of x's declared
// type, whose members it resolves.
func (c *Checker) assertedType(x syntax.Expr, cur types.Type) types.Type {
	base := cur
	if id, ok := unchecked(x).(*syntax.Ident); ok {
		if v := c.narrowSym(id); v != nil {
			base = v.Type
		}
	}
	if t, ok := c.nonNullOf(cur, base); ok {
		return t
	}
	return cur.NonNull()
}

// nothingOf returns the type of a value of type t that a smart cast finds
// can't be: one known to be null and not null, or of a type and not of
// it. K2 types it as Nothing, but resolves t's members on it: kc's is the
// intersection t & Nothing, a subtype of every type with t's members.
func (c *Checker) nothingOf(t types.Type) types.Type {
	b := t.NonNull()
	switch {
	case b.K == types.Invalid || b.K == types.Nothing || b.K == types.Null || b.K == types.Unit || b.K == types.Range:
		return types.NothingType
	case b.IsIntersection():
		if slices.Contains(b.Param().Bounds, types.NothingType) {
			return b
		}
		return c.internIntersection(append(slices.Clone(b.Param().Bounds), types.NothingType))
	}
	return c.internIntersection([]types.Type{b, types.NothingType})
}

// identNarrows returns the smart casts that a === b or a !== b implies
// for either side, when the other is of a class type that it isn't known
// to be. A side of a generic type keeps it when the other's is generic
// too: kotlinc's smart cast to both would let inference pick either's
// arguments, as bar(s) for s: Slice<X> === SL0: Slice<A>, where kc's
// would replace them.
func (c *Checker) identNarrows(x *syntax.Binary) []narrow {
	switch x.Op {
	case syntax.EQ_EQ_EQ, syntax.NOT_EQ_EQ:
	case syntax.EQ, syntax.NE:
		// As K2, a == b does too where a's equals is safe for smart casts
		// (see safeEquals): ts[0] == a, for a String ts[0], makes a a
		// String.
		if !c.safeEquals(x.X.Type()) {
			return nil
		}
	default:
		return nil
	}
	var out []narrow
	for _, side := range [][2]syntax.Expr{{x.X, x.Y}, {x.Y, x.X}} {
		ot := side[1].Type()
		if ot.K != types.Class && ot.K != types.String && ot.K != types.TypeParam {
			continue
		}
		k, ok := c.narrowKeyOf(side[0])
		if !ok {
			continue
		}
		if ot.P {
			// A platform type, which isn't marked nullable: the value is
			// one too, String! for b: Any! of a == b with a: String!, or
			// not null if it is known not to be.
			if ot.IsParam() {
				continue
			}
			if !types.MayBeNull(k.t) {
				ot = ot.NonNull()
			}
		} else if types.MayBeNull(ot) {
			// As K2, unless both sides are nullable: a value that isn't
			// null equal to a T? is a T, y of x == y for an x: T?.
			if types.MayBeNull(side[0].Type()) || types.MayBeNull(k.t) || ot.IsParam() {
				continue
			}
			ot = ot.NonNull()
		}
		if ot.P && types.MayBeNull(k.t) && !k.t.P && !ot.IsParam() {
			// A nullable value equal to one of a platform type is of
			// the platform type, as K2's T? & T! is T!, not T: since
			// Kotlin 2.5 (ProhibitNotNullSmartCastsBasedOnFlexibleComponentsInEqualities)
			// the platform side doesn't smart cast it to non-null.
			// from42 of JavaType.DEFAULT === from42 for a JavaType?
			// can call a JavaType extension, but can still be null.
			switch kn, on := k.t.NonNull(), ot.NonNull(); {
			case c.subtype(kn, on):
				if !k.t.IsPrimitive() {
					k.t = k.t.Platform()
					out = append(out, k)
				}
				continue
			case c.subtype(on, kn):
				k.t = ot
				out = append(out, k)
				continue
			}
		}
		if c.subtype(k.t, ot) {
			continue
		}
		if c.funcSubNarrow(k.t, ot) {
			k.t = ot
			out = append(out, k)
			continue
		}
		if ot.A != nil && k.t.K == types.Class && k.t.A != nil {
			// Both generic: the value is both, Box<T> & Box<A>, as K2's
			// smart cast is an intersection with the declared type. The
			// declared type first, which inference, without K2's forks
			// over the components, takes: bar(s) for an expected X?.
			if ot.K != types.Class || ot.C.Func || k.t.C.Func || types.MayBeNull(k.t) {
				continue
			}
			k.t = c.intersect([]types.Type{k.t, ot})
			out = append(out, k)
			continue
		}
		k.t = c.narrowedTo(k.t, ot, false)
		out = append(out, k)
	}
	return out
}

// safeEquals reports whether a value of type t is equal only to values of
// its type, as K2's EqualsOverrideContract.SAFE_FOR_SMART_CAST has it: a
// String, or a final class that, with its superclasses, doesn't declare
// equals, an enum among them, but not a data class, whose equals kotlinc
// only trusts for exhaustiveness, nor a Float or a Double, nor a subclass
// of an expect class. A type
// parameter or an intersection is if one of its types is.
func (c *Checker) safeEquals(t types.Type) bool {
	t = t.Flex().NonNull()
	switch {
	case t.K == types.String:
		return true
	case t.IsIntersection():
		return slices.ContainsFunc(t.Param().Bounds, c.safeEquals)
	case t.IsParam():
		return slices.ContainsFunc(t.Param().Bounds, c.safeEquals)
	case t.K != types.Class || t.C == nil:
		return false
	}
	cls := t.C
	cls.Ensure()
	if !cls.Final || cls.Abstract || cls.Interface || cls.Sealed || cls.Data || cls.Array {
		return false
	}
	for k := cls; k != nil; k = k.Super {
		k.Ensure()
		if d, ok := k.Decl.(*syntax.ClassDecl); ok && d.Expect {
			// An expect class, whose actual class may declare equals: K2's
			// contract is unknown, as in common code.
			return false
		}
		switch k.Name {
		case "java/lang/Object", "java/lang/Enum", "kotlin/Any", "kotlin/Enum":
			continue
		}
		for _, f := range k.Methods["equals"] {
			// An override of Any's equals, not an overload, as
			// equals(x: Int).
			if len(f.Params) == 1 && !f.Static && f.Params[0].Type.K == types.Any {
				return false
			}
		}
	}
	return true
}

// contractCallOf returns the call that evaluating x makes whose contract
// may tell what holds once it returns: x itself, or the operator call of
// a[i], a + b, a < b, a in b or -a, or nil.
func contractCallOf(x syntax.Expr) *syntax.Call {
	switch x := x.(type) {
	case *syntax.Call:
		return x
	case *syntax.Index:
		if !hasSafeCall(x.X) {
			return x.Call
		}
	case *syntax.Binary:
		switch x.Op {
		case syntax.PLUS, syntax.MINUS, syntax.STAR, syntax.SLASH, syntax.PERCENT,
			syntax.LT, syntax.GT, syntax.LE, syntax.GE, syntax.IN, syntax.NOT_IN:
			return x.Call
		}
	case *syntax.Unary:
		return x.Call
	}
	return nil
}

// contractNarrows returns the smart casts that the contract of a call's
// function implies when it returns a value (1: true, 0: false, -1: at
// all, 2: not null, 3: null): the arguments it says aren't null, or are
// of a type, then.
func (c *Checker) contractNarrows(x *syntax.Call, returns int) []narrow {
	f := x.Sym
	if f == nil || len(f.Implies) == 0 {
		return nil
	}
	out := c.effectNarrows(x, f, f.Implies, returns)
	// As in K2, what the arguments said of a local that a lambda
	// argument assigns no longer holds when the call returns:
	// myRequire(x is Int) { x = 41 } doesn't make x an Int.
	var assigned map[string]bool
	for _, a := range x.Args {
		if l, ok := a.(*syntax.Lambda); ok && l.Body != nil {
			if assigned == nil {
				assigned = map[string]bool{}
			}
			for name := range assignedNames(l.Body) {
				assigned[name] = true
			}
		}
	}
	if len(assigned) > 0 {
		out = slices.DeleteFunc(slices.Clone(out), func(n narrow) bool {
			base := n.sym
			if n.recv != nil {
				base = n.recv
			}
			return base != nil && isVar(base) && assigned[base.Name]
		})
	}
	return out
}

// effectNarrows returns the smart casts that effects es of f's contract,
// those of them with returns, give at call x of f.
func (c *Checker) effectNarrows(x *syntax.Call, f *types.FunSym, es []types.Effect, returns int) []narrow {
	var out []narrow
	// Each effect builds on those before it: myRequireAnd(x is B, x is
	// C) makes x a B & C.
	c.push()
	defer c.pop()
	for _, e := range es {
		if e.Returns != returns {
			continue
		}
		c.scope.narrows = out
		if len(e.Or) > 0 {
			out = append(out, c.disjunctionNarrows(x, f, e.Or)...)
			continue
		}
		whenTrue, _ := c.effectNarrow(x, f, e, false)
		out = append(out, whenTrue...)
	}
	return out
}

// disjunctionNarrows returns the smart casts that a disjunction of
// effects alts of f's contract, returns() implies (a || b), gives at call
// x of f, as a || b being true does: a value that each alternative
// narrows has their join, myRequireOr(x is B, x is C) making x their
// common supertype.
func (c *Checker) disjunctionNarrows(x *syntax.Call, f *types.FunSym, alts []types.Effect) []narrow {
	whenTrue, _ := c.logicNarrows(x, f, types.Effect{Or: alts})
	return whenTrue
}

// logicNarrows returns the smart casts that effect e of f's contract
// gives at call x of f when it holds, and those that kc tells of it not
// holding: of a condition, as effectNarrow's; of a disjunction, a || b,
// the join of its alternatives', each taken where those before it don't
// hold, as || evaluates them; of a conjunction, (a && b) || c, its
// parts' together, each taken where those before it hold, and, not
// holding, the join of its parts' not holding, as !(a && b) is !a || !b.
func (c *Checker) logicNarrows(x *syntax.Call, f *types.FunSym, e types.Effect) (whenTrue, whenFalse []narrow) {
	switch {
	case len(e.Or) > 0:
		whenTrue, whenFalse = c.logicNarrows(x, f, e.Or[0])
		for _, alt := range e.Or[1:] {
			c.push()
			c.scope.narrows = whenFalse
			t, fl := c.logicNarrows(x, f, alt)
			c.pop()
			whenTrue = c.eitherNarrows(whenTrue, whenFalse, t)
			whenFalse = append(whenFalse[:len(whenFalse):len(whenFalse)], fl...)
		}
		return whenTrue, whenFalse
	case len(e.And) > 0:
		whenTrue, whenFalse = c.logicNarrows(x, f, e.And[0])
		for _, part := range e.And[1:] {
			c.push()
			c.scope.narrows = whenTrue
			t, fl := c.logicNarrows(x, f, part)
			c.pop()
			whenFalse = c.eitherNarrows(whenFalse, whenTrue, fl)
			whenTrue = append(whenTrue[:len(whenTrue):len(whenTrue)], t...)
		}
		return whenTrue, whenFalse
	}
	return c.effectNarrow(x, f, e, true)
}

// effectNarrow returns the smart casts that effect e of f's contract, one
// without Or or And, gives at call x of f, and, if disjunct, those of its
// condition being false that kc tells, for an alternative of a
// disjunction.
func (c *Checker) effectNarrow(x *syntax.Call, f *types.FunSym, e types.Effect, disjunct bool) (whenTrue, whenFalse []narrow) {
	var arg syntax.Expr
	if e.Param < 0 {
		m, ok := x.Fun.(*syntax.Member)
		switch {
		case ok && !m.Safe:
			arg = m.X
		default:
			return nil, nil
		}
		if ch, ok := arg.(*syntax.Checked); ok {
			arg = ch.X // (x is String) { … }, of operator Boolean.invoke
		}
	} else if i := e.Param - len(f.Params); i >= 0 {
		if i < len(x.Ctx) {
			arg = x.Ctx[i]
		}
	} else {
		for k, a := range x.Args {
			i := k
			if k < len(x.ArgMap) {
				i = x.ArgMap[k]
			}
			if i == e.Param {
				arg = a
			}
		}
	}
	if arg == nil {
		return nil, nil
	}
	if e.Holds {
		// check(x is T), or true + (x is String) of an operator
		// plus, whose argument is checked already.
		whenTrue, whenFalse := c.narrowing(unchecked(arg))
		if e.Negated {
			return whenFalse, whenTrue // implies (!p)
		}
		return whenTrue, whenFalse
	}
	if e.Null {
		// The argument is null: of type Nothing?, as after x == null.
		if k, ok := c.chainKeyOf(arg); ok && types.MayBeNull(k.t) {
			k.t = types.NullType
			return []narrow{k}, nil
		}
		return nil, nil
	}
	if e.Is == nil {
		// The argument isn't null, nor are the receivers of its safe
		// calls: !x?.y.isNullOrEmpty() means x isn't null either.
		return c.equalNonNull(arg, true), nil
	}
	k, ok := c.narrowKeyOf(arg)
	if !ok {
		return nil, nil
	}
	is := *e.Is
	is = callTypeArgs(x, f, is)
	is = c.contractArgs(f, e.Param, k.t, is)
	own := func(t types.Type) bool {
		return t.Has(func(u types.Type) bool { return u.K == types.TypeParam && slices.Contains(f.TypeParams, u.Param()) })
	}
	if own(is) && is.K == types.Class && len(is.C.TypeParams) > 0 {
		// this is Error, of a NetRequestStatus<T>: the arguments
		// are the argument's, as for x is Error.
		if t, known, _ := c.bareArgs(is.C, &syntax.TypeRef{Nullable: is.N}, k.t); known {
			is = t
		} else if len(x.TypeArgs) == 0 && x.Reified == nil && x.ContractTypes == nil {
			// A getter's, whose type arguments the read doesn't
			// record: this is List<T> tells it is a List<*>.
			stars := types.Subst{}
			for _, p := range f.TypeParams {
				stars[p] = types.Arg{V: types.Star}
			}
			is = stars.Apply(is)
		}
	}
	if e.Not {
		// implies (x !is T): as after the check itself.
		if !own(is) {
			return c.narrowing(&syntax.Is{X: arg, Target: is, Not: true})
		}
		return nil, nil
	}
	if own(is) {
		return nil, nil
	}
	if disjunct {
		_, whenFalse = c.narrowing(&syntax.Is{X: arg, Target: is})
	}
	if !c.subtype(k.t, is) {
		k.t = c.isNarrowed(k.t, is)
		return []narrow{k}, whenFalse
	}
	return nil, whenFalse
}

// asserted returns the smart casts of the x!! that evaluating x runs
// whatever it gives: those of its operands, receivers and arguments, but
// not those after && or || or ?:, or in lambdas.
func (c *Checker) asserted(x syntax.Expr) []narrow {
	var out []narrow
	var walk func(x syntax.Expr)
	walk = func(x syntax.Expr) {
		switch x := x.(type) {
		case *syntax.NotNull:
			walk(x.X)
			if k, ok := c.narrowKeyOf(x.X); ok && types.MayBeNull(k.t) {
				k.t = c.assertedType(x.X, k.t)
				out = append(out, k)
			}
			// a?.b!!: a isn't null either.
			out = append(out, c.safeReceivers(x.X)...)
		case *syntax.Member:
			if !x.Safe {
				walk(x.X)
			}
		case *syntax.Call:
			if m, ok := x.Fun.(*syntax.Member); ok && !m.Safe {
				walk(m.X)
			}
			for _, a := range x.Args {
				if _, ok := a.(*syntax.Lambda); !ok {
					walk(a)
				}
			}
		case *syntax.Binary:
			walk(x.X)
			if x.Op != syntax.AND && x.Op != syntax.OR && x.Op != syntax.ELVIS {
				walk(x.Y)
			}
		case *syntax.Unary:
			walk(x.X)
		case *syntax.Is:
			walk(x.X)
		}
	}
	walk(x)
	return out
}

// safeCallOf reports whether x is a safe call, x?.f() or x?.p.
func safeCallOf(x syntax.Expr) bool {
	switch x := x.(type) {
	case *syntax.Member:
		return x.Safe
	case *syntax.Call:
		m, ok := x.Fun.(*syntax.Member)
		return ok && m.Safe
	}
	return false
}

// safeReceivers returns the smart casts implied by a chain of safe
// calls, a?.b?.c(), being non-null: none of its receivers is null.
func (c *Checker) safeReceivers(x syntax.Expr) []narrow {
	var recv syntax.Expr
	switch x := x.(type) {
	case *syntax.Member:
		if x.Safe {
			recv = x.X
		}
	case *syntax.Call:
		if m, ok := x.Fun.(*syntax.Member); ok && m.Safe {
			recv = m.X
		}
	}
	if recv == nil {
		return nil
	}
	return append(c.equalNonNull(recv, true), c.safeArgCasts(x)...)
}

// equalNonNull returns the smart casts implied by x being equal to a
// value that isn't null: neither x nor the receivers of its safe calls
// are null.
// elvisNonNull returns the smart casts of x not being null, the left side
// of an elvis whose right side jumps: those of a as well for an a ?: n or
// n ?: a whose n is always null, as in a ?: b?.let { return it } ?: return.
func (c *Checker) elvisNonNull(x syntax.Expr) []narrow {
	out := append(c.equalNonNull(x, true), c.notNullCast(x)...)
	if e, ok := x.(*syntax.Binary); ok && e.Op == syntax.ELVIS {
		switch {
		case isNull(e.Y):
			out = append(out, c.elvisNonNull(e.X)...)
		case isNull(e.X):
			out = append(out, c.elvisNonNull(e.Y)...)
		}
	}
	return out
}

func (c *Checker) equalNonNull(x syntax.Expr, receivers bool) []narrow {
	if as, ok := x.(*syntax.As); ok && as.Safe {
		// (a as? T) isn't null: a is a T, as after (a as? T)?.f() != null.
		if k, ok := c.castNarrow(as); ok {
			k.t = k.t.NonNull()
			return append([]narrow{k}, c.impliedBy(k)...)
		}
		// Nor is a, nor the receivers of its safe calls: x of
		// x?.bar as? String ?: return, as in K2.
		return c.equalNonNull(as.X, receivers)
	}
	var n []narrow
	if receivers {
		n = c.safeReceivers(x)
	}
	k, ok := c.chainKeyOf(x)
	if ok && types.MayBeNull(k.t) {
		k.t = k.t.NonNull()
		n = append(append(n, k), c.impliedBy(k)...)
	} else if ok && k.t.K == types.Invalid && !k.t.D {
		k.t = errorNotNull // see reportedError
		n = append(n, k)
	}
	// f(x) isn't null: what f's returnsNotNull() implies, as in
	// notEqualsNull(nullWhenNotString(x)).
	return append(n, c.callNonNull(x)...)
}

// callNonNull returns what call x not being null tells: what its
// function's returnsNotNull() implies, as of a?.f(s) != null.
func (c *Checker) callNonNull(x syntax.Expr) []narrow {
	if call, ok := x.(*syntax.Call); ok {
		return c.contractNarrows(call, 2)
	}
	return nil
}

// callNull returns what call x being null tells: what its function's
// returns(null) implies. Not of a safe call, a?.f(s), which is null
// where a is too.
func (c *Checker) callNull(x syntax.Expr) []narrow {
	call, ok := x.(*syntax.Call)
	if !ok || safeCallOf(call) {
		return nil
	}
	return c.contractNarrows(call, 3)
}

// safeCastNonNull returns what a as? T not being null tells: a is a T.
func (c *Checker) safeCastNonNull(x syntax.Expr) []narrow {
	if as, ok := x.(*syntax.As); ok && as.Safe {
		return c.equalNonNull(as, true)
	}
	return nil
}

// notOf returns the smart casts of ns but those of vars and their
// properties.
func (c *Checker) notOf(vars []*types.VarSym, ns []narrow) []narrow {
	return slices.DeleteFunc(slices.Clone(ns), func(n narrow) bool {
		return slices.Contains(vars, n.recv) || n.recv == nil && slices.Contains(vars, n.sym)
	})
}

// localKey returns the local the smart cast k is of, or nil if k is of a
// property.
func (c *Checker) localKey(k narrow) *types.VarSym {
	if k.recv != nil || k.sym.Kind != types.Local {
		return nil
	}
	return k.sym
}

// nonNull reports whether a checked expression's type has no null.
func nonNull(t types.Type) bool {
	return t.K != types.Invalid && !types.MayBeNull(t)
}
