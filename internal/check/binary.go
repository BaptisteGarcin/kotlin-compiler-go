package check

import (
	"slices"
	"strings"

	"github.com/barteo/kotlin-compiler-go/internal/syntax"
	"github.com/barteo/kotlin-compiler-go/internal/types"
)

// unaryExt reports whether prefix operator x on a built-in operand of
// type t, which has no such operator of its own, calls an operator
// extension: +"OK" for a String.unaryPlus().
func (c *Checker) unaryExt(x *syntax.Unary, t types.Type) bool {
	switch n := t.NonNull(); {
	case n.K == types.Invalid || n.K == types.Nothing || n.IsParam():
		return false
	case n.IsNumeric() || n == types.CharType:
		// Int.unaryMinus() and the like, members that win, and Char,
		// whose built-in calls take its extensions' names.
		return false
	case n == types.BoolType && x.Op == syntax.NOT:
		return false
	}
	name := map[syntax.Kind]string{syntax.MINUS: "unaryMinus", syntax.PLUS: "unaryPlus", syntax.NOT: "not"}[x.Op]
	for _, cl := range c.extCallees(name, t) {
		if cl.f.Operator && len(cl.f.Params) == 0 {
			return true
		}
	}
	return false
}

func (c *Checker) unary(x *syntax.Unary, want types.Type) types.Type {
	switch x.Op {
	case syntax.MINUS, syntax.PLUS:
		if lit, ok := x.X.(*syntax.IntLit); ok {
			// A negative literal, which may be a Byte or Short: -128. So
			// may +1.
			if w := want.NonNull(); w == types.ByteType || w == types.ShortType {
				v := lit.Val
				if x.Op == syntax.MINUS {
					v = -v
				}
				t := intLit(lit, v, want)
				lit.SetType(t)
				return t
			}
		}
		t := c.fixedStub(c.value(c.standalone(x.X), want)).Flex()
		x.X, t = builtinBound(x.X, t)
		if !builtinOperand(t) || c.unaryExt(x, t) {
			return c.unaryOp(x, t, want)
		}
		if t.K != types.Invalid && t.K != types.Nothing && !t.NonNull().IsNumeric() {
			// As K2, the operator function of a type without it, which
			// is unresolved: -"a", or -s for a String? s.
			return c.unaryOp(x, t, want)
		}
		if t.K != types.Invalid && !t.IsNumeric() {
			c.errorf(x.P, "UNSAFE_CALL", "operator '%s' cannot be applied to %s", x.Op, t)
			// As K2, which resolves it on the number: -x is an Int for
			// an Int? x.
			if nn := t.NonNull(); nn.K == types.Byte || nn.K == types.Short {
				return types.IntType
			}
			return t.NonNull()
		}
		if t.K == types.Byte || t.K == types.Short {
			return types.IntType // Byte.unaryMinus() is an Int
		}
		return t
	case syntax.NOT:
		t := c.fixedStub(c.value(x.X, types.BoolType))
		if !builtinOperand(t) || c.unaryExt(x, t.Flex()) {
			return c.unaryOp(x, t.Flex(), want)
		}
		switch f := t.Flex(); {
		case f.K == types.Invalid || f.K == types.Nothing || f == types.BoolType:
		case f.NonNull() == types.BoolType:
			c.errorf(x.P, "UNSAFE_CALL", "only safe (?.) or non-null asserted (!!.) calls are allowed on a nullable receiver of type %s", f)
			return types.BoolType
		default:
			// As K2, !x of a type other than Boolean is its unresolved
			// not(): !1, or !s for a String? s.
			return c.unaryOp(x, f, want)
		}
		c.wantBool(x.X)
		return types.BoolType
	}
	// x++ as a value.
	t := c.incDec(x, true)
	if t.K == types.Invalid {
		return t
	}
	x.T = t
	return t
}

// rangeValue checks a range used as a value, outside for loops and in
// checks, as the standard library's objects that kotlinc creates: a..b is
// IntRange(a, b) or CharRange(a, b), and a..<b, a until b, a downTo b and
// r step n are calls of the infix functions until, downTo and step. The
// call is x.Call; a's type, if checked, is in x.X.
func (c *Checker) rangeValue(x *syntax.Binary, want types.Type) types.Type {
	infix := func(name string, recv syntax.Expr) types.Type {
		m := &syntax.Member{X: recv, Name: name}
		m.P = x.P
		call := &syntax.Call{Fun: m, Args: []syntax.Expr{x.Y}, Infix: true}
		call.P = x.P
		x.Call = call
		return c.expr(call, want)
	}
	switch x.Op {
	case syntax.RANGE:
		// As the bounds' rangeTo: a Long or an Int and a Long give a
		// LongRange, Bytes and Shorts an IntRange.
		xt := x.X.Type().Flex()
		name := "IntRange"
		switch {
		case xt == types.CharType:
			name = "CharRange"
		case xt == types.LongType || isIntLike(xt):
			yt := c.value(x.Y, xt)
			if xt == types.LongType || yt.Flex() == types.LongType {
				name = "LongRange"
				x.X, x.Y = c.convert(x.X, types.LongType), c.convert(checked(x.Y, yt), types.LongType)
			} else {
				x.X, x.Y = c.convert(x.X, types.IntType), c.convert(checked(x.Y, yt), types.IntType)
			}
		}
		cls := c.u.ext.pkgClass("kotlin.ranges", name)
		if cls == nil {
			c.errorf(x.P, "", "ranges are only supported in 'for' loops and 'in' checks")
			return types.InvalidType
		}
		id := &syntax.Ident{Name: name}
		id.P = x.P
		call := &syntax.Call{Fun: id, Args: []syntax.Expr{x.X, x.Y}}
		call.P = x.P
		x.Call = call
		t := c.construct(call, cls, x.P, want, nil)
		call.SetType(t)
		return t
	case syntax.RANGE_LT, syntax.UNTIL:
		if xt := x.X.Type().Flex(); x.Op == syntax.RANGE_LT && (xt == types.CharType || xt == types.LongType || isIntLike(xt)) && len(c.extCallees("until", xt)) == 0 {
			// a..<b is a member of the builtins, rangeUntil, without
			// the standard library's until (kotlinc's minimal test
			// library): a..(b - 1), which differs only for a b of
			// MIN_VALUE.
			one := &syntax.IntLit{Val: 1}
			one.P = x.P
			y := &syntax.Binary{Op: syntax.MINUS, X: x.Y, Y: one}
			y.P = x.P
			r := &syntax.Binary{Op: syntax.RANGE, X: x.X, Y: y}
			r.P = x.P
			t := c.rangeValue(r, want)
			x.Call = r.Call
			return t
		}
		return infix("until", x.X)
	case syntax.DOWN_TO:
		return infix("downTo", x.X)
	}
	// r step n: r as a value, then step.
	rt := c.expr(x.X, noWant)
	return infix("step", checked(x.X, rt))
}

// rangeMember reports whether name is a member of a receiver of type t
// that makes a range, called with n arguments: an integral number's or a
// Char's rangeTo or rangeUntil, intrinsics without a JVM method.
func rangeMember(t types.Type, name string, n int) bool {
	return (name == "rangeTo" || name == "rangeUntil") && n == 1 && (t == types.LongType || isIntLike(t) || t == types.CharType)
}

// memberRange checks a call of rangeTo or rangeUntil on an integral
// number or a Char, r.rangeTo(b), as the range r..b used as a value, and
// r.rangeUntil(b) as r until b: x becomes the call that makes it. It
// reports false, checking only the argument, if that doesn't fit, for
// an extension to take the call.
func (c *Checker) memberRange(x *syntax.Call, fn *syntax.Member, rt types.Type, want types.Type) (types.Type, bool) {
	if len(x.Names) > 0 || x.Trailing() {
		return types.InvalidType, false
	}
	c.noSpread(x)
	at := c.value(x.Args[0], noWant)
	x.Args[0] = checked(x.Args[0], at)
	a := at.Flex()
	if rt == types.CharType && a != types.CharType || rt != types.CharType && a != types.LongType && !isIntLike(a) {
		return types.InvalidType, false
	}
	op := syntax.RANGE
	if fn.Name == "rangeUntil" {
		op = syntax.RANGE_LT
	}
	b := &syntax.Binary{Op: op, X: checked(fn.X, rt), Y: x.Args[0]}
	b.P = x.P
	t := c.rangeValue(b, want)
	if b.Call == nil || t.K == types.Invalid {
		return t, true
	}
	p := x.P
	*x = *b.Call
	x.P = p
	return t, true
}

// nullableIn reports whether x in r, for a range r written in place of
// type rt, tests a nullable x of r's element type, as kotlinc does with
// an inline contains of the standard library: IntRange.contains(Int?).
func (c *Checker) nullableIn(xt, rt types.Type) bool {
	if rt.K != types.Range || !types.MayBeNull(xt) || xt.P {
		return false
	}
	return xt.NonNull() == rt.RangeElem() || xt.NonNull().K == types.Nothing
}

// rangeAsValue turns range r, checked in place for an in check, into the
// programContains reports whether a value of type vt, not elem, is in a
// range of elem by a contains extension of the program's, not the
// standard library's: elem's range class has no such member.
func (c *Checker) programContains(vt, elem types.Type) bool {
	if vt.Flex() == elem || vt.K == types.Invalid {
		return false
	}
	name := map[types.Kind]string{types.Int: "IntRange", types.Long: "LongRange", types.Char: "CharRange"}[elem.K]
	cls := c.u.ext.pkgClass("kotlin.ranges", name)
	if name == "" || cls == nil {
		return false
	}
	for _, cl := range c.extCallees("contains", types.ClassType(cls)) {
		f := cl.f
		if f.Operator && !strings.HasPrefix(f.Facade, "kotlin/") && len(f.Params) == 1 && c.subtype(vt, f.Params[0].Type) {
			return true
		}
	}
	return false
}

// range object it stands for (see rangeValue).
func (c *Checker) rangeAsValue(r *syntax.Binary) syntax.Expr {
	if _, ok := r.Y.(*syntax.Checked); !ok {
		r.Y = checked(r.Y, r.Y.Type())
	}
	t := c.rangeValue(r, noWant)
	r.SetType(t)
	return checked(r, t)
}

// convert returns checked expression x converted to number type t, Int
// or Long, by a call of its toInt or toLong, if it has another type.
func (c *Checker) convert(x syntax.Expr, t types.Type) syntax.Expr {
	if xt := x.Type(); xt.Flex() == t || xt.K == types.Invalid {
		return x
	}
	m := &syntax.Member{X: x, Name: "to" + t.String()}
	m.P = x.Pos()
	call := &syntax.Call{Fun: m}
	call.P = x.Pos()
	return checked(call, c.expr(call, t))
}

// isIntOrLong reports whether t is Int or Long, which an Int or Long
// range can contain either of: n in 0 until size.
func isIntOrLong(t types.Type) bool {
	t = t.Flex()
	return t == types.IntType || t == types.LongType
}

// isIntLike reports whether t is an Int, a Short or a Byte, which ranges
// widen to Int.
func isIntLike(t types.Type) bool {
	t = t.Flex()
	return t == types.IntType || t == types.ShortType || t == types.ByteType
}

// integralBound reports whether a range's start of type t makes it one of
// the built-in progressions: an Int, a Long or a Char range. A Double's,
// a Float's or a Comparable's range is a call of its rangeTo, as
// 0.0..1.0 is a ClosedFloatingPointRange.
func integralBound(t types.Type) bool {
	t = t.Flex()
	return isIntLike(t) || t == types.LongType || t == types.CharType || t.K == types.Invalid || t.K == types.Nothing
}

func isRangeOp(k syntax.Kind) bool {
	switch k {
	case syntax.RANGE, syntax.RANGE_LT, syntax.UNTIL, syntax.DOWN_TO, syntax.STEP:
		return true
	}
	return false
}

func (c *Checker) binary(x *syntax.Binary, want types.Type, allowRange bool) types.Type {
	if t, ok := c.missingOperand(x); ok {
		return t
	}
	switch x.Op {
	case syntax.AND, syntax.OR:
		return c.binaryLogic(x)
	case syntax.ELVIS:
		return c.elvisExpr(x, want)
	case syntax.RANGE, syntax.RANGE_LT, syntax.UNTIL, syntax.DOWN_TO, syntax.STEP:
		return c.binaryRange(x, want, allowRange)
	case syntax.IN, syntax.NOT_IN:
		return c.binaryIn(x)
	case syntax.EQ, syntax.NE, syntax.EQ_EQ_EQ, syntax.NOT_EQ_EQ:
		return c.binaryEquality(x)
	}
	return c.binaryOperator(x, want)
}

// binaryLogic checks a && b and a || b.
func (c *Checker) binaryLogic(x *syntax.Binary) types.Type {
	c.value(x.X, types.BoolType)
	c.wantBool(x.X)
	whenTrue, whenFalse := c.narrowing(x.X)
	c.push()
	if x.Op == syntax.AND {
		c.scope.narrows = whenTrue
	} else {
		c.scope.narrows = whenFalse
	}
	base := len(c.scope.narrows)
	yt := c.value(x.Y, types.BoolType)
	added := slices.Clone(c.scope.narrows[min(base, len(c.scope.narrows)):])
	c.pop()
	// The right side may not run: what it assigns, as an in-place
	// lambda's r = null in q || r.also { r = null }!!, ends the
	// smart casts that don't hold of its values too.
	n := len(c.scope.narrows)
	c.scope.narrows = append(c.scope.narrows, added...)
	c.mayNotRun(n, nil)
	c.wantBool(x.Y)
	if yt.K == types.Nothing {
		// a && throw E(), a || return: the code after it sees a false,
		// or true.
		if x.Op == syntax.AND {
			c.scope.narrows = append(c.scope.narrows, whenFalse...)
		} else {
			c.scope.narrows = append(c.scope.narrows, whenTrue...)
		}
	} else if x.Op == syntax.OR && endsFalse(x.Y) || x.Op == syntax.AND && endsTrue(x.Y) {
		// a || (b && throw E()): the right side ends only false, so
		// the code after it sees a true, or a false and b false.
		c.push()
		if x.Op == syntax.AND {
			c.scope.narrows = whenTrue
		} else {
			c.scope.narrows = whenFalse
		}
		yTrue, yFalse := c.narrowing(x.Y)
		c.pop()
		if x.Op == syntax.AND {
			c.scope.narrows = append(c.scope.narrows, c.eitherNarrows(whenFalse, whenTrue, yTrue)...)
		} else {
			c.scope.narrows = append(c.scope.narrows, c.eitherNarrows(whenTrue, whenFalse, yFalse)...)
		}
	}
	return types.BoolType
}

// elvisExpr checks a ?: b.
func (c *Checker) elvisExpr(x *syntax.Binary, want types.Type) types.Type {
	// As kotlinc's elvis(x: K?, y: K): K, the left side expects the
	// expected type's nullable: findObject(key) ?: default infers T.
	xw := noWant
	if want.K != types.Invalid && want.K != types.Unit {
		xw = want.Nullable()
	} else if u := c.u.ext.class("kotlin/Unit"); (want.K == types.Unit || c.unitElvisWant(x)) && u != nil {
		xw = types.ClassType(u).Nullable()
	}
	c.sink = c.takeBranchSink()
	sink, n := c.sink, len(c.errs)
	rights := []syntax.Expr{x.Y}
	if x == c.elvisInner {
		rights = append(rights, c.elvisLeftOf...)
	}
	c.elvisInner, c.elvisLeftOf = nil, nil
	if l, ok := x.X.(*syntax.Binary); ok && l.Op == syntax.ELVIS && xw.K == types.Invalid && sink == nil {
		c.elvisInner, c.elvisLeftOf = l, rights
	}
	if call, ok := x.X.(*syntax.Call); ok && x == c.elvisFull && xw.K == types.Invalid && sink == nil && hasLambda(call.Args) {
		c.elvisCall, c.elvisWant = call, rights
	} else if x == c.elvisFull {
		c.standalone(x.X) // a ?: b of a ?: b ?: c
	}
	xt := c.safeUnit(x.X, c.value(x.X, xw)) // x?.f() ?: y for a Unit f
	c.elvisCall = nil
	if xw.K == types.Invalid && sink == nil && c.cannotInferSince(n) && (retryableCall(x.X) || retryableIndex(x.X)) {
		// Nothing gives the left call's variables, but K2's K is fixed
		// from the right side first, and the call's result is below it:
		// V of fun <V : A> test(): V? is Nothing in test() ?: error("").
		if lit := c.clArg(x.Y); lit != nil {
			// A collection literal of the left side's class: T of
			// nullableSet() ?: [1, 2] is setOf's Int.
			c.clBranchPlan(lit, xt.NonNull())
		}
		if yt, ok := c.elvisRightType(rights); ok {
			c.errs = c.errs[:n]
			xt = c.elvisLeft(x.X, starsBounded(yt))
		}
	}
	nn, nonNull := len(c.scope.narrows), c.notNullOf(x.X) // the right side's casts may not run
	c.noteMaybeNull(x, xt)
	var yt types.Type
	if lt := xt.Flex().NonNull(); intLitExpr(x.Y) && (lt == types.LongType || lt == types.ShortType || lt == types.ByteType) {
		// An integer literal is of the left side's type: l ?: 0 is
		// a Long for a Long? l, whatever is expected.
		yt = c.value(x.Y, lt)
	} else if want.K == types.Invalid && xt.K != types.Invalid {
		// The right side expects the left's type, unless it can't be
		// one: as kotlinc's K is a supertype of both, ktor's
		// kotlinType?.let { serializer(it) } ?: type.serializer() is a
		// KSerializer<Any?> or a KSerializer<T> for a T : Any.
		// A call of a supertype's class expects that supertype:
		// foo ?: listOf() for a MutableList<String>? foo is a
		// List<String>.
		// A mutable collection's is the read-only one, which the
		// elvis's type is below: values ?: emptyList() for a
		// MutableCollection.
		yw := xt.NonNull()
		if yw.K == types.Class && yw.C.ReadOnly != nil {
			yw.C = yw.C.ReadOnly
		}
		if cls := c.peekClass(x.Y); cls != nil && yw.K == types.Class && yw.C != cls {
			if sup, ok := c.asSuper(yw, cls); ok {
				yw = sup
			} else {
				// Or the nearest supertype of both classes: x ?:
				// emptySet() for a List<Int>? x expects a
				// Collection<Int>, which infers emptySet's T.
				for _, s := range c.supertypes(types.ClassType(cls))[1:] {
					if sup, ok := c.asSuper(yw, s.C); ok && s.C.Name != "kotlin/Any" {
						yw = sup
						break
					}
				}
			}
		}
		// The left's type is a hint, not a type expected of the
		// right side: a lambda's nullable result there makes the
		// elvis nullable, as in a ?: b.let { it.firstOrNull() }.
		saved := c.operator
		c.operator = x
		if lit := c.clArg(x.Y); lit != nil && yw.Has(func(t types.Type) bool { return t.K == types.Invalid }) {
			// A collection literal of the class of a left side whose
			// call can't infer its variables: [] of
			// myNullableList() ?: [] can't infer its own either.
			c.clBranchPlan(lit, yw)
			yt = c.value(x.Y, noWant)
		} else {
			yt = c.elvisRight(x.Y, yw, xt, true) // see expected.go
		}
		c.operator = saved
	} else {
		yt = c.elvisRight(x.Y, want, xt, false)
	}
	c.mayNotRun(nn, nonNull)
	t, ok := c.join(xt.NonNull(), yt)
	// As K2's call ELVIS(x: K?, y: K), whose K an error type
	// doesn't bound where the other side's is another (see
	// joinBranch): n ?: XYZ is an Int for an Int? n.
	switch {
	case yt.K == types.Invalid && !isDynamic(yt) && xt.K != types.Invalid:
		t, ok = xt.NonNull(), true
	case xt.K == types.Invalid && !isDynamic(xt) && yt.K != types.Invalid && yt.K != types.Nothing:
		// But XYZ ?: return stays an error.
		t, ok = yt, true
	}
	if !ok {
		c.errorf(x.P, "", "type mismatch: incompatible types %s and %s", xt.NonNull(), yt)
		return types.InvalidType
	}
	if yt.K == types.Unit && !yt.N && t.K == types.Class && t.C.Name == "kotlin/Unit" && !t.N {
		// x?.f() ?: g() for Unit f and g is a Unit, as either call is.
		t = types.UnitType
	}
	if c.recorder() != nil {
		c.recorder().Elvis(x, c.subtype(xt.NonNull(), yt))
	}
	if yt.K == types.Nothing || yt.K == types.Invalid && c.elselessJumps(x.Y) {
		// x ?: return: the code after it sees x not null.
		c.scope.narrows = append(c.scope.narrows, c.elvisNonNull(x.X)...)
	}
	if yt.P {
		// a ?: javaCall() is of a platform type, as the Java value:
		// null if both are, and unchecked where a T? is expected.
		t = t.Platform()
	}
	if isRaw(t) && javaClass(t.C) {
		// As K2's, whose elvis is a call, the raw type is lost: a
		// raw Generic's ?: return is a Generic<Any!>, whose generic
		// methods aren't erased.
		t = rawLower(t)
	}
	return t
}

// elvisLeft checks l, the left side of an elvis whose call can't infer
// its variables, again for the right side's type, yt, as K2 fixes K of
// its elvis(x: K?, y: K) to the two sides' common supertype: with yt's
// nullable expected, or else the first of its supertypes' under which
// the call infers them. T of nullableSet() in
// id(nullableSet()) ?: nid(listOf("!")) is String, of a
// Collection<String> (stdlibTypes/withElvis.kt).
func (c *Checker) elvisLeft(l syntax.Expr, yt types.Type) types.Type {
	if w := yt.NonNull(); w.K == types.Class && w.C != nil {
		for _, s := range c.supertypes(types.ClassType(w.C)) {
			if s.C.Name == "kotlin/Any" {
				break
			}
			sup, ok := c.asSuper(w, s.C)
			if !ok {
				continue
			}
			n, nw := len(c.errs), len(c.warns)
			t := c.safeUnit(l, c.value(l, sup.Nullable()))
			if len(c.errs) == n {
				return t
			}
			c.errs = c.errs[:n]
			for _, w := range c.warns[nw:] {
				delete(c.warned, warnKey{w.Pos, w.Name, w.Msg})
			}
			c.warns = c.warns[:nw]
		}
	}
	return c.safeUnit(l, c.value(l, yt.Nullable()))
}

// binaryRange checks a range, a..b, a..<b, a until b, a downTo b or
// r step n.
func (c *Checker) binaryRange(x *syntax.Binary, want types.Type, allowRange bool) types.Type {
	if xr, ok := x.X.(*syntax.Binary); x.Op == syntax.STEP && c.u.ext.kotlin && (!ok || !isRangeOp(xr.Op) || xr.Op == syntax.STEP) {
		// A progression's step: the standard library's infix step, as
		// in xs.indices step 2.
		m := &syntax.Member{X: checked(x.X, c.value(x.X, noWant)), Name: "step"}
		m.P = x.P
		call := &syntax.Call{Fun: m, Args: []syntax.Expr{x.Y}, Infix: true}
		call.P = x.P
		x.Call = call
		return c.expr(call, want)
	}
	var xt types.Type
	if x.Op != syntax.STEP {
		// a..b on other types than Int and Char: a.rangeTo(b), and the
		// standard library's a until b and a downTo b for UInt.
		n := len(c.errs)
		xt = c.value(x.X, types.IntType)
		if x.Op == syntax.RANGE && xt.K == types.Invalid && c.noneApplicableOp(x.X, n) {
			// As K2, whose type for the operator's call that none of
			// its candidates applies to stands for a Double's in a
			// rangeTo: r + 1 .. k of an r: R is Double.rangeTo(k).
			xt = types.DoubleType
		}
		x.X, xt = c.opBound(x.X, xt, map[syntax.Kind]string{syntax.RANGE: "rangeTo", syntax.RANGE_LT: "rangeUntil"}[x.Op])
		x.X, xt = builtinBound(x.X, xt)
		if xt.Flex().K == types.Nothing {
			// (return) downTo 1u: the other bound's range.
			yt := c.value(x.Y, noWant)
			if x.Y = checked(x.Y, yt); !builtinOperand(yt) {
				xt = yt
			}
		}
		custom := false
		if (x.Op == syntax.RANGE || x.Op == syntax.RANGE_LT) && c.u.ext.kotlin && xt.Flex().K != types.Nothing && integralBound(xt) {
			// 1.."a": a rangeTo of the program's, Int.rangeTo(String).
			if _, ok := x.Y.(*syntax.Checked); !ok {
				w := types.IntType
				if f := xt.Flex(); f == types.LongType || f == types.CharType {
					w = f
				}
				yt := c.value(x.Y, w)
				x.Y, custom = checked(x.Y, yt), !integralBound(yt)
			}
		}
		if !builtinOperand(xt) || (x.Op == syntax.RANGE || x.Op == syntax.RANGE_LT) && (!integralBound(xt) || custom) {
			if x.Op == syntax.UNTIL || x.Op == syntax.DOWN_TO {
				m := &syntax.Member{X: checked(x.X, xt), Name: map[syntax.Kind]string{syntax.UNTIL: "until", syntax.DOWN_TO: "downTo"}[x.Op]}
				m.P = x.P
				call := &syntax.Call{Fun: m, Args: []syntax.Expr{x.Y}, Infix: true}
				call.P = x.P
				x.Call = call
				return c.expr(call, want)
			}
			name := map[syntax.Kind]string{syntax.RANGE: "rangeTo", syntax.RANGE_LT: "rangeUntil"}[x.Op]
			call, t := c.opCall(x.P, checked(x.X, xt), name, []syntax.Expr{x.Y}, want)
			x.Call = call
			return t
		}
		x.X = checked(x.X, xt)
	}
	if !allowRange {
		if c.u.ext.kotlin {
			return c.rangeValue(x, want)
		}
		c.errorf(x.P, "", "ranges are only supported in 'for' loops and 'in' checks")
	}
	if x.Op == syntax.STEP {
		if xr, ok := x.X.(*syntax.Binary); !ok || !isRangeOp(xr.Op) || xr.Op == syntax.STEP {
			c.errorf(x.P, "", "'step' must follow a range")
		}
		rt := c.rangeExpr(x.X)
		if rt.K != types.Range && rt.K != types.Invalid && c.u.ext.kotlin {
			// A progression of the standard library's, as 1u..9u:
			// its infix step.
			m := &syntax.Member{X: checked(x.X, rt), Name: "step"}
			m.P = x.P
			call := &syntax.Call{Fun: m, Args: []syntax.Expr{x.Y}, Infix: true}
			call.P = x.P
			x.Call = call
			return c.expr(call, want)
		}
		if rt.RangeElem() == types.LongType {
			c.wantType(x.Y, c.value(x.Y, types.LongType), types.LongType)
		} else {
			c.wantInt(x.Y, c.value(x.Y, types.IntType))
		}
		if rt.K == types.Range {
			return rt
		}
		return types.RangeType
	}
	// An Int, a Long or a Char range. One bound of a Long range may
	// be an Int: 0 until size.
	// Byte and Short bounds give an Int range, as their rangeTo does.
	elem := types.IntType
	switch xt := c.value(x.X, types.IntType).Flex(); {
	case xt == types.CharType, xt == types.LongType:
		elem = xt
	case xt.K == types.Nothing:
		if yt := x.Y.Type().Flex(); yt == types.CharType || yt == types.LongType {
			elem = yt
		}
	case !isIntLike(xt):
		c.wantInt(x.X, xt)
	}
	yt := c.value(x.Y, elem)
	if ch, ok := x.Y.(*syntax.Checked); ok && ch.SAM == nil && ch.T == ch.X.Type() {
		x.Y = ch.X // checked above, and still a constant: 1..100
	}
	switch {
	case yt.Flex().K == types.Nothing:
	case elem == types.IntType && yt.Flex() == types.LongType:
		elem = types.LongType
	case elem == types.LongType && isIntLike(yt), elem == types.IntType && isIntLike(yt):
	default:
		c.wantType(x.Y, yt, elem)
	}
	return types.RangeOf(elem)
}

// binaryIn checks a in b and a !in b.
func (c *Checker) binaryIn(x *syntax.Binary) types.Type {
	if r, ok := x.Y.(*syntax.Binary); !ok || !isRangeOp(r.Op) {
		return c.containsOp(x)
	} else if r.Op == syntax.STEP {
		if c.u.ext.kotlin {
			// A progression of the standard library's, a value:
			// y.contains(x), as kotlinc's x in 9 downTo 0 step 3.
			return c.containsOp(x)
		}
		c.errorf(x.Y.Pos(), "", "'in' is only supported with ranges written in place, without 'step'")
	}
	rt := c.rangeExpr(x.Y)
	if rt.K != types.Range && rt.K != types.Invalid {
		// A range of another type, from rangeTo: y.contains(x).
		x.Y = checked(x.Y, rt)
		return c.containsOp(x)
	}
	elem := rt.RangeElem()
	vt := c.value(x.X, elem)
	if vt.IsIntersection() && c.subtype(vt, elem) {
		// An Int & String x is an Int, which the range's own contains
		// takes, as in K2.
		x.X, vt = checked(x.X, elem), elem
	}
	x.X, vt = builtinBound(x.X, vt)
	if c.programContains(vt, elem) {
		// The program's contains, as ClosedRange<Int>.contains(Long),
		// comes before the standard library's.
		x.X, x.Y = checked(x.X, vt), c.rangeAsValue(x.Y.(*syntax.Binary))
		return c.containsOp(x)
	}
	if c.nullableIn(vt, rt) {
		// The standard library's inline IntRange.contains(Int?).
		x.X, x.Y = checked(x.X, vt), c.rangeAsValue(x.Y.(*syntax.Binary))
		return c.containsOp(x)
	}
	if !((isIntLike(vt) || vt.Flex() == types.LongType) && isIntOrLong(elem)) {
		if f := vt.Flex(); f != elem && f.K != types.Invalid && c.u.ext.kotlin {
			// Another contains of the range's: "s" in 0..1 with
			// IntRange.contains(String).
			x.X, x.Y = checked(x.X, vt), c.rangeAsValue(x.Y.(*syntax.Binary))
			return c.containsOp(x)
		}
		c.wantType(x.X, vt, elem)
	}
	return types.BoolType
}

// binaryEquality checks ==, !=, === and !==.
func (c *Checker) binaryEquality(x *syntax.Binary) types.Type {
	xt := c.value(c.standalone(x.X), noWant)
	yWant := xt
	if l, ok := x.Y.(*syntax.Lambda); ok && l.Ref != nil {
		// As in Kotlin, a reference compared is checked on its own,
		// as equals' argument: ::top == Int::intExt.
		yWant = noWant
	}
	if branching(x.Y) {
		// As in Kotlin, an if or a when compared is resolved on its
		// own, as equals' argument: s == if (c) 10 else "20".
		yWant = noWant
	}
	if c.clArg(x.Y) != nil || c.clArg(x.X) != nil {
		// So is a collection literal, as listOf's: list == ["!"].
		// Nor does one on the left give its type to the right side:
		// listOf() of [1, 2] == listOf() can't infer its T.
		yWant = noWant
	}
	if call, ok := x.Y.(*syntax.Call); ok && !call.Literal && !call.CL && !c.plugin {
		// And a call, as equals' argument, an Any?, whose type the
		// left side's doesn't infer: list == listOf() can't infer
		// its T, which child == child.transform() infers from its
		// bound for <T : Base> Base.transform(): T. Not in a
		// plugin's code, which compares a property with its default
		// value, of the property's type: emptyMap() for a Map.
		yWant = types.AnyType.Nullable()
	}
	if signedIntLit(x.Y) && !c.plugin {
		// An integer literal compared is an Int, as on the left: x ==
		// 3 for a Long x is an error, as 3 == x is. A plugin's code
		// compares a property with its default value, a literal of
		// the property's type.
		yWant = noWant
	}
	yt := c.csrCompared(x.Y, yWant)
	c.csrAmbiguity(x.Y, xt)
	ne, nw := len(c.errs), len(c.warns)
	x.OpType = c.castEquality(x, xt, yt)
	if x.OpType.K != types.Invalid && len(c.errs) == ne && len(c.warns) == nw {
		c.equalityBoundWarnings(x)
	}
	c.noteIdentTypes(x, xt, yt)
	if len(c.pclaRuns) > 0 {
		c.pclaFailedEquality(x)
	}
	return types.BoolType
}

// binaryOperator checks the arithmetic and comparison operators, of
// builtin types or by their operator functions.
func (c *Checker) binaryOperator(x *syntax.Binary, want types.Type) types.Type {
	opWant := noWant
	if want.NonNull() == types.LongType && literalArith(x) {
		// Arithmetic of integer literals is a Long where one is
		// expected: val n: Long = 8 * 1024.
		opWant = types.LongType
	}
	// A builder's element is its type, which may be a built-in one:
	// get(0) + "y" in buildList { add("x") } (see fixedStub).
	nx := len(c.errs)
	xt := c.fixedStub(c.value(c.standalone(x.X), opWant)).Flex()
	x.X, xt = c.opBound(x.X, xt, binaryOpName(x.Op))
	x.X, xt = builtinBound(x.X, xt)
	recursive := xt.K == types.Invalid && binaryOpName(x.Op) != "" && c.recursiveRecv(nx, x.X)
	if !builtinOperand(xt) {
		switch x.Op {
		case syntax.PLUS, syntax.MINUS, syntax.STAR, syntax.SLASH, syntax.PERCENT,
			syntax.LT, syntax.GT, syntax.LE, syntax.GE:
			return c.binaryOp(x, xt, want)
		}
	}
	if name := binaryOpName(x.Op); name != "" && nullableOperand(xt) && c.opExtension(xt, name, x.Y) {
		// An operator extension of a nullable receiver: Int?.plus(Int),
		// Long?.compareTo(Long?).
		return c.binaryOp(x, xt, want)
	}
	if _, lambda := x.Y.(*syntax.Lambda); lambda && binaryOpName(x.Op) != "" {
		// A built-in operator takes no lambda, an operator function may,
		// which gives it its type: 3 * { verify() } for an
		// Int.times(block: Scope.() -> Unit).
		return c.binaryOp(x, xt, want)
	}
	yWant := xt
	switch x.Y.(type) {
	case *syntax.If, *syntax.When, *syntax.Try:
		// An operand's branches have their own types: n - (if (s) 0 else
		// pos) subtracts an Int from a Long.
		yWant = noWant
	}
	cl := false
	if c.clArg(x.Y) != nil && x.Op == syntax.PLUS && xt.NonNull() == types.StringType {
		// A collection literal is String.plus's Any? argument.
		yWant, cl = types.AnyType.Nullable(), true
	}
	yt := c.fixedStub(c.value(x.Y, yWant)).Flex() // 1 + get(0), as get(0) + 1
	x.Y, yt = builtinBound(x.Y, yt)
	if cl && xt == types.StringType && c.clUnresolvedAt(x.Y) {
		// Without listOf, it fits neither the member plus nor, at the
		// next level, the String?.plus extension: as K2, none applies
		// (collectionLiteralAsReceiver.kt).
		c.errorf(x.P, "NONE_APPLICABLE", "none of the following candidates is applicable: String.plus and String?.plus take no collection literal without listOf")
		return types.InvalidType
	}
	reported := reportedError(xt) && !isDynamic(xt) && !isPlaceholder(xt) && binaryOpName(x.Op) != ""
	if recursive || reported {
		// fact(n - 1) * n in fact's own body: as K2, whose error type of
		// the recursive call has no times, an unresolved operator, unless
		// an extension takes it, as the standard library's
		// BigInteger.times does, or one that isn't an operator, which K2
		// reports as such: the standard library's Comparable<T>.compareTo
		// of x > 1, without the minimal standard library's
		// UNRESOLVED_REFERENCE (samConversions/kotlinSam.kt). So too of
		// an error type whose members K2 reports, x of a lambda's
		// parameter it can't infer.
		name := binaryOpName(x.Op)
		exts := c.errorRecvExts(name, nil, xt)
		switch i := slices.IndexFunc(exts, func(cl callee) bool { return !cl.f.Operator }); {
		case slices.ContainsFunc(exts, func(cl callee) bool { return cl.f.Operator }):
		case i >= 0:
			c.errorf(x.P, "OPERATOR_MODIFIER_REQUIRED", "'operator' modifier is required on '%s'", exts[i].f.Name)
		default:
			c.errorf(x.P, "UNRESOLVED_REFERENCE", "unresolved reference: %s", name)
		}
	}
	if !recursive && !reported {
		if t, ok := c.errorRecvOperator(x, xt, yt); ok {
			return t
		}
	}
	if xt.K == types.Invalid || yt.K == types.Invalid {
		return types.InvalidType
	}
	switch x.Op {
	case syntax.PLUS:
		if xt.Flex() == types.StringType.Nullable() && c.opExtension(xt, "plus", x.Y) {
			return c.binaryOp(x, xt, want) // a String?.plus extension
		}
		if xt.NonNull() == types.StringType || xt.K == types.Null {
			// null + x is the built-in String?.plus(Any?), as s + x for
			// a String? s: "null" and x's string.
			x.OpType = types.StringType
			return types.StringType
		}
		if xt == types.CharType && yt == types.StringType {
			// Char.plus(String), the stdlib's inline-only operator.
			x.OpType = types.StringType
			return types.StringType
		}
		fallthrough
	case syntax.MINUS, syntax.STAR, syntax.SLASH, syntax.PERCENT:
		op, t, ok := arith(x.Op, xt, yt)
		if !ok && (!builtinOperand(yt) || c.opExtension(xt, opNames[x.Op], checked(x.Y, yt))) {
			// An operator extension of a built-in type: 3 * v is
			// 3.times(v).
			x.Y = checked(x.Y, yt)
			return c.binaryOp(x, xt, want)
		}
		if !ok && (never(xt) || never(yt)) {
			// An operand that never completes, as todo() * "": the
			// operator is dead code.
			x.OpType = types.NothingType
			return types.NothingType
		}
		if !ok && (xt.IsNumeric() || xt == types.CharType) && types.MayBeNull(yt) && !c.unstableCast(x.Y) {
			if op, t, ok := arith(x.Op, xt, yt.NonNull()); ok {
				// As K2, the operator that takes the non-null number,
				// which fails only by its nullability, is the one whose
				// mismatch is reported: plus(Int) of 1 + n for an Int? n.
				c.assignableExpr(yt, yt.NonNull(), x.Y, syntax.StartPos(x.Y), "ARGUMENT_TYPE_MISMATCH")
				x.OpType = op
				return t
			}
		}
		if !ok && xt == types.CharType && (x.Op == syntax.PLUS || x.Op == syntax.MINUS) {
			// Char's plus(Int) and the standard library's plus(String),
			// or its minus(Char) and minus(Int): 'a' + 'b'.
			c.errorf(x.P, "NONE_APPLICABLE", "none of the following candidates is applicable: operator '%s' of Char for %s", x.Op, yt)
			return types.InvalidType
		}
		if !ok && !builtinNullable(xt) {
			// As K2, the operator function, of a type without it or
			// for another argument: true + 1 is unresolved, 1 - "1"
			// none of Int's minus. Its type is an error's.
			x.Y = checked(x.Y, yt)
			n := len(c.errs)
			t := c.binaryOp(x, xt, want)
			if len(c.errs) > n {
				return types.InvalidType
			}
			return t
		}
		if !ok {
			if !c.shadowImpossible(x.X) {
				// Or, as K2, the smart cast to non-null of a property that
				// isn't stable: a.property + 1 after a.property != null.
				c.errorf(x.P, "UNSAFE_OPERATOR_CALL", "operator '%s' cannot be applied to %s and %s", x.Op, xt, yt)
			}
			// As K2, which resolves it on the number: x + 1 is an Int
			// for an Int? x.
			if _, t, ok := arith(x.Op, xt.NonNull(), yt.NonNull()); ok {
				if _, _, ok := arith(x.Op, xt.NonNull(), yt); !ok && types.MayBeNull(yt) && !c.unstableCast(x.Y) {
					// And a nullable operand that only its nullability
					// keeps from the operator, as for a non-null
					// receiver: i + i of an Int? i.
					c.assignableExpr(yt, yt.NonNull(), x.Y, syntax.StartPos(x.Y), "ARGUMENT_TYPE_MISMATCH")
				}
				return t
			}
			return types.InvalidType
		}
		x.OpType = op
		return t
	case syntax.LT, syntax.GT, syntax.LE, syntax.GE:
		switch {
		case xt.IsNumeric() && yt.IsNumeric():
			x.OpType = types.Wider(xt, yt)
		case xt == types.CharType && yt == types.CharType:
			x.OpType = types.CharType
		case xt == types.StringType && yt == types.StringType:
			x.OpType = types.StringType
		case c.comparable(xt, yt):
			x.OpType = types.ClassType(c.u.ext.class("java/lang/Comparable"))
		case xt.IsParam(), c.opExtension(xt, "compareTo", checked(x.Y, yt)):
			// An operator extension of a type parameter: a context
			// parameter's T.compareTo, as Arrow's x <= y in
			// with(comparator). Or of a built-in type, for another type
			// than its own compareTo takes: Int.compareTo(Char).
			x.Y = checked(x.Y, yt)
			return c.binaryOp(x, xt, want)
		case !builtinNullable(xt):
			c.compareMismatch(x, xt.Flex(), yt)
		case c.shadowImpossible(x.X): // see the arithmetic operators'
		default:
			c.errorf(x.P, "UNSAFE_OPERATOR_CALL", "operator '%s' cannot be applied to %s and %s", x.Op, xt, yt)
		}
		return types.BoolType
	}
	c.errorf(x.P, "", "unsupported operator %s", x.Op)
	return types.InvalidType
}

// arith returns the type an arithmetic operator computes in, op, and its
// result's type. Numbers are computed in the wider of their types, with
// Byte and Short promoted to Int. A Char plus or minus an Int is a Char,
// and the difference of two Chars an Int; both are computed as Ints.
func arith(k syntax.Kind, xt, yt types.Type) (op, result types.Type, ok bool) {
	switch {
	case xt.IsNumeric() && yt.IsNumeric():
		w := types.Wider(xt, yt)
		return w, w, true
	case xt != types.CharType:
	case (k == syntax.PLUS || k == syntax.MINUS) && yt == types.IntType:
		return types.IntType, types.CharType, true
	case k == syntax.MINUS && yt == types.CharType:
		return types.IntType, types.IntType, true
	}
	return types.InvalidType, types.InvalidType, false
}

// comparable reports whether x < y compiles to x.compareTo(y): x is a
// non-null Comparable<T> and y a T.
func (c *Checker) comparable(xt, yt types.Type) bool {
	cmp := c.u.ext.class("java/lang/Comparable")
	if cmp == nil || types.MayBeNull(xt) {
		return false
	}
	sup, ok := c.asSuper(xt, cmp)
	if !ok || sup.A.Len() != 1 || sup.A.Get(0).V == types.Star || sup.A.Get(0).V == types.Out {
		return false
	}
	return c.subtype(yt, sup.A.Get(0).T)
}

func (c *Checker) wantInt(x syntax.Expr, t types.Type) { c.wantType(x, t, types.IntType) }

// wantType checks that x, of type t, has the builtin type w.
func (c *Checker) wantType(x syntax.Expr, t, w types.Type) {
	if t = t.Flex(); t != w && t.K != types.Invalid && w.K != types.Invalid {
		c.errorf(x.Pos(), "ARGUMENT_TYPE_MISMATCH", "type mismatch: inferred type is %s but %s was expected", t, w)
	}
}

// noneApplicableOp reports whether x is the call of an arithmetic
// operator that none of its candidates applies to, reported since the
// n-th error.
func (c *Checker) noneApplicableOp(x syntax.Expr, n int) bool {
	b, ok := x.(*syntax.Binary)
	if !ok {
		return false
	}
	switch b.Op {
	case syntax.PLUS, syntax.MINUS, syntax.STAR, syntax.SLASH, syntax.PERCENT:
	default:
		return false
	}
	return slices.ContainsFunc(c.errs[n:], func(e *syntax.Error) bool { return e.Name == "NONE_APPLICABLE" && e.Pos == b.P })
}
