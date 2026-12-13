package check

import (
	"slices"
	"strings"

	"github.com/barteo/kotlin-compiler-go/internal/syntax"
	"github.com/barteo/kotlin-compiler-go/internal/types"
)

// equality checks the operands of ==, or of === (op), and returns the
// comparison type: a non-null primitive for primitive comparison, otherwise
// a reference type. The operands of === are compatible when those of ==
// are; a primitive compared with a reference is boxed, as with kotlinc.
func (c *Checker) equality(p syntax.Pos, op syntax.Kind, xt, yt types.Type) types.Type {
	if xt.K == types.Invalid || yt.K == types.Invalid {
		return types.InvalidType
	}
	if mx, my := c.kotlinViewType(xt), c.kotlinViewType(yt); mx != xt || my != yt {
		// A Java class itself is compared as the Kotlin class, as kotlinc
		// compares it: "a" == x for an x of java.lang.CharSequence.
		return c.equality(p, op, mx, my)
	}
	if xt.K == types.Unit || yt.K == types.Unit {
		// kotlin.Unit is an object: x == Unit for an x of type R or Any
		// calls equals with Unit.INSTANCE.
		o := yt
		if xt.K != types.Unit {
			o = xt
		}
		if o.K == types.Unit || o.K == types.Null || o.IsParam() || o.NonNull().K == types.Any {
			return types.AnyType.Nullable()
		}
		c.errorf(p, "EQUALITY_NOT_APPLICABLE", "operator '==' cannot be applied to %s and %s", xt, yt)
		return types.InvalidType
	}
	if xt.K == types.Null || yt.K == types.Null {
		return types.NullType
	}
	if op == syntax.EQ || op == syntax.NE {
		if f := floatOf(xt); f.K != types.Invalid && f == floatOf(yt) {
			// As in kotlinc, floating-point numbers, nullable or not, are
			// equal as IEEE 754 says: 0.0 == -0.0 and NaN != NaN.
			if types.MayBeNull(xt) || types.MayBeNull(yt) {
				return f.Nullable()
			}
			return f
		}
	}
	if (op == syntax.EQ_EQ_EQ || op == syntax.NOT_EQ_EQ) && (identityForbidden(xt) || identityForbidden(yt)) {
		c.errorf(p, "FORBIDDEN_IDENTITY_EQUALS", "identity equality for arguments of types '%s' and '%s' is prohibited", xt, yt)
		return types.InvalidType
	}
	if xt.IsParam() || yt.IsParam() || xt.K == types.Class && yt.K == types.Class && xt.C == yt.C {
		// A type parameter can stand for any type its bounds allow, and
		// instances of one class with different type arguments may still
		// be equal.
		if c.paramEqualityInapplicable(op, xt, yt) {
			name := "=="
			if op == syntax.EQ_EQ_EQ || op == syntax.NOT_EQ_EQ {
				name = "==="
				if primitiveIdentity(xt) || primitiveIdentity(yt) {
					// p === 20, as K2's FirEqualityCompatibilityChecker.
					c.errorf(p, "FORBIDDEN_IDENTITY_EQUALS", "identity equality for arguments of types '%s' and '%s' is prohibited", xt, yt)
					return types.InvalidType
				}
			}
			c.errorf(p, "EQUALITY_NOT_APPLICABLE", "operator '%s' cannot be applied to %s and %s", name, xt, yt)
			return types.InvalidType
		}
		return types.AnyType.Nullable()
	}
	if xt.NonNull() != yt.NonNull() {
		// Values of related reference types, such as Any and String, are
		// compared with equals().
		x, y := xt.NonNull(), yt.NonNull()
		if op == syntax.EQ || op == syntax.NE {
			// A value of type Nothing is any value: kotlinc compares
			// x == 2 of an x of type Nothing too, though reading x jumps.
			if x.K == types.Nothing && !xt.N || y.K == types.Nothing && !yt.N {
				return types.AnyType.Nullable()
			}
		}
		if c.subtype(x, y) && !y.IsPrimitive() || c.subtype(y, x) && !x.IsPrimitive() || c.mayBeSame(x, y) {
			return types.AnyType.Nullable()
		}
		if !c.equalityInapplicable(op, xt, yt) {
			return types.AnyType.Nullable()
		}
		c.equalityError(p, op, xt, yt)
		return types.InvalidType
	}
	if xt.IsPrimitive() && yt.IsPrimitive() {
		return xt
	}
	return xt.Nullable()
}

// primitiveIdentity reports whether t is a primitive type, or an
// intersection with one, Int & String of x = "a" for an x: Int?, whose
// identity K2 doesn't compare (FORBIDDEN_IDENTITY_EQUALS).
func primitiveIdentity(t types.Type) bool {
	t = t.Flex().NonNull()
	if t.IsIntersection() {
		return slices.ContainsFunc(t.Param().Bounds, func(b types.Type) bool { return types.IsPrimitiveKind(b.NonNull().K) })
	}
	return types.IsPrimitiveKind(t.K)
}

// identityForbidden reports whether t is of a value class that kotlinc
// forbids === on: not a generic one, which it allows. A final full value
// class, or value object, has no identity either; an abstract or sealed
// one's values may be of ordinary classes that extend it.
func identityForbidden(t types.Type) bool {
	return (types.IsValue(t) || t.K == types.Class && t.C != nil && t.C.FullValue && t.C.Final) && len(t.C.TypeParams) == 0
}

// equalityError reports that values of types xt and yt can't be compared
// with op, under the name K2's FirEqualityCompatibilityChecker gives it:
// an identity comparison of a primitive is FORBIDDEN_IDENTITY_EQUALS, and
// one of enums that K1 let have subtypes, as two enums, or an enum and an
// interface, INCOMPATIBLE_ENUM_COMPARISON_ERROR.
func (c *Checker) equalityError(p syntax.Pos, op syntax.Kind, xt, yt types.Type) {
	x, y := xt.Flex().NonNull(), yt.Flex().NonNull()
	identity := op == syntax.EQ_EQ_EQ || op == syntax.NOT_EQ_EQ
	switch {
	case identity && (types.IsPrimitiveKind(x.K) || types.IsPrimitiveKind(y.K)):
		c.errorf(p, "FORBIDDEN_IDENTITY_EQUALS", "identity equality for arguments of types '%s' and '%s' is prohibited", xt, yt)
	case (c.enumType(x) || c.enumType(y)) && canHaveSubtypesK1(x) && canHaveSubtypesK1(y):
		c.errorf(p, "INCOMPATIBLE_ENUM_COMPARISON_ERROR", "comparison of incompatible enums '%s' and '%s' is always unsuccessful", xt, yt)
	default:
		name := "=="
		if identity {
			name = "==="
		}
		c.errorf(p, "EQUALITY_NOT_APPLICABLE", "operator '%s' cannot be applied to %s and %s", name, xt, yt)
	}
}

// equalityInapplicable reports whether K2 rejects comparing values of
// unrelated types xt and yt with op, as FirEqualityCompatibilityChecker
// does. == is only checked where a primitive type, String, an enum or a
// value class is involved, === where one of them isn't nullable; either
// only if one class is final or both are classes, not interfaces. Where
// both types can have subtypes, as K1 had it, K2 only warns: A == B for
// an interface A and a class B is allowed, and so is a === b for an open
// class and an abstract one, and a == b for two nullable enums.
func (c *Checker) equalityInapplicable(op syntax.Kind, xt, yt types.Type) bool {
	return c.equalityCompat(op, xt, yt) == eqError
}

// The results of equalityCompat.
const (
	eqOK = iota
	eqWarning
	eqError
)

// equalityCompat is equalityInapplicable with K2's warning:
// EQUALITY_NOT_APPLICABLE_WARNING where it is inapplicable but K1 let
// both types have subtypes.
func (c *Checker) equalityCompat(op syntax.Kind, xt, yt types.Type) int {
	x, y := xt.Flex().NonNull(), yt.Flex().NonNull()
	if op == syntax.EQ || op == syntax.NE {
		if (c.enumType(x) || c.enumType(y)) && types.MayBeNull(xt) && types.MayBeNull(yt) {
			// K1 let a nullable enum be compared with any nullable type,
			// as both may be null: K2 only warns (see
			// enumComparisonWarning).
			return eqOK
		}
		if !c.builtinForEquality(x) && !c.builtinForEquality(y) && !types.IsValue(x) && !types.IsValue(y) {
			return eqOK
		}
	} else if !types.IsPrimitiveKind(x.K) && !types.IsPrimitiveKind(y.K) && types.MayBeNull(xt) && types.MayBeNull(yt) {
		// A primitive has no identity, nullable or not: a === b for an
		// Int? and a String? is an error.
		return eqOK
	}
	final := func(t types.Type) bool {
		switch t.K {
		case types.Class:
			t.C.Ensure()
			return !t.C.Interface && t.C.Final
		case types.Any:
			return false
		}
		return t.K != types.TypeParam
	}
	class := func(t types.Type) bool {
		if t.K == types.Class {
			return !t.C.Interface
		}
		return t.K != types.TypeParam
	}
	if !final(x) && !final(y) && !(class(x) && class(y)) {
		return eqOK
	}
	if canHaveSubtypesK1(x) && canHaveSubtypesK1(y) && c.missedByK1Enums(xt, yt) {
		return eqWarning
	}
	return eqError
}

// paramEqualityInapplicable reports whether K2 rejects comparing a value
// of type parameter type with a value of a type that isn't one, as it
// compares the intersection of the parameter's bounds: comparing with a
// type that one bound rules out, such as an Int with a P : Buffered, is
// an error. An unbounded parameter, or two parameters, can be compared,
// and an enum with a parameter only draws a warning.
func (c *Checker) paramEqualityInapplicable(op syntax.Kind, xt, yt types.Type) bool {
	pt, ot := xt, yt
	if pt.K != types.TypeParam {
		pt, ot = yt, xt
	}
	if pt.K != types.TypeParam || ot.IsParam() || ot.Flex().NonNull().K == types.TypeParam {
		return false
	}
	if c.enumType(ot.Flex().NonNull()) {
		// K1 only checked enums against enums: K2 warns (see
		// enumComparisonWarning).
		return false
	}
	for _, b := range pt.Param().Bounds {
		if b.IsParam() || b.K == types.Invalid {
			continue
		}
		if types.MayBeNull(pt) {
			b = b.Nullable()
		}
		x, y := b.Flex().NonNull(), ot.Flex().NonNull()
		if x == y || c.subtype(x, y) && !y.IsPrimitive() || c.subtype(y, x) && !x.IsPrimitive() || c.mayBeSame(x, y) {
			continue
		}
		if c.equalityInapplicable(op, b, ot) {
			return true
		}
	}
	return false
}

// builtinForEquality reports whether t is a primitive type, String or an
// enum, whose comparisons K2 checks.
func (c *Checker) builtinForEquality(t types.Type) bool {
	if types.IsPrimitiveKind(t.K) || t.K == types.String {
		return true
	}
	return c.enumType(t)
}

// enumType reports whether t is of an enum class.
func (c *Checker) enumType(t types.Type) bool {
	if t.K != types.Class {
		return false
	}
	t.C.Ensure()
	return t.C.Super != nil && t.C.Super.Name == "java/lang/Enum"
}

// missedByK1Enums reports whether K1's check of enum comparisons let xt and
// yt be compared (isIncompatibleEnums), which K2 then only warns about.
func (c *Checker) missedByK1Enums(xt, yt types.Type) bool {
	switch {
	case !c.enumType(xt.Flex().NonNull()) && !c.enumType(yt.Flex().NonNull()):
		return true
	case types.MayBeNull(xt) && types.MayBeNull(yt):
		return true
	case xt.K == types.Nothing || yt.K == types.Nothing:
		return true
	}
	return false
}

// canHaveSubtypesK1 reports whether a non-null type t can have subtypes,
// as K1's TypeUtils.canHaveSubtypes has it: a class that isn't final or
// is an enum can,
// and so can a final generic one with a star, an in projection or an out
// argument that can.
func canHaveSubtypesK1(t types.Type) bool {
	switch t.K {
	case types.Any, types.TypeParam:
		return true
	case types.Class:
	default:
		return false
	}
	t.C.Ensure()
	if t.C.Interface || !t.C.Final || t.C.Super != nil && t.C.Super.Name == "java/lang/Enum" {
		// K1's isFinalClass is false of an enum class, whose entries
		// may be its subclasses.
		return true
	}
	if t.A == nil {
		return false
	}
	for i, a := range t.A.List {
		v := a.V
		if v == types.Inv && i < len(t.C.TypeParams) {
			v = t.C.TypeParams[i].Var
		}
		switch v {
		case types.Star, types.In:
			return true
		case types.Out:
			if types.MayBeNull(a.T) || canHaveSubtypesK1(a.T) {
				return true
			}
		}
	}
	return false
}

// componentEquality reports whether op applies to a component of
// intersection xt or yt and the other operand's type, or a component of
// it, each judged as the Kotlin class of a Java class itself, as kotlinc
// judges it: "a" == x for an x smart cast to java.lang.CharSequence.
func (c *Checker) componentEquality(p syntax.Pos, op syntax.Kind, xt, yt types.Type) bool {
	if !xt.IsIntersection() && !yt.IsIntersection() && !c.hasKeptJava(xt) && !c.hasKeptJava(yt) {
		return false
	}
	comps := func(t types.Type) []types.Type {
		if t.IsIntersection() {
			var out []types.Type
			for _, b := range t.Param().Bounds {
				out = append(out, c.kotlinViewType(b))
			}
			return out
		}
		return []types.Type{c.kotlinViewType(t)}
	}
	n := len(c.errs)
	defer func() { c.errs = c.errs[:n] }()
	for _, a := range comps(xt) {
		for _, b := range comps(yt) {
			if a.IsIntersection() || b.IsIntersection() {
				continue
			}
			if t := c.equality(p, op, a, b); t.K != types.Invalid && len(c.errs) == n {
				return true
			}
			c.errs = c.errs[:n]
		}
	}
	return false
}

// castEquality is equality for the operands of x, of types xt and yt,
// where an operand smart-cast to another class is compared as Kotlin
// does: two numbers, as numbers of the wider type, -0.0 == 0 for x is
// Double and y is Int, and other operands whose declared types may be
// compared as values of those types, with equals.
func (c *Checker) castEquality(x *syntax.Binary, xt, yt types.Type) types.Type {
	dx, cx := declaredOf(x.X)
	dy, cy := declaredOf(x.Y)
	if (x.Op == syntax.EQ || x.Op == syntax.NE) && c.mayBeNullEnums(originalType(x.X, xt), originalType(x.Y, yt)) {
		// Two nullable enums, as declared, even if smart cast not to be
		// null: kotlinc only warns (see enumComparisonWarning).
		return types.AnyType.Nullable()
	}
	if !cx && !cy || xt.K == types.Invalid || yt.K == types.Invalid {
		return c.equality(x.P, x.Op, xt, yt)
	}
	if !cx {
		dx = xt
	}
	if !cy {
		dy = yt
	}
	n := len(c.errs)
	if xn, yn := xt.Flex().NonNull(), yt.Flex().NonNull(); xn.IsNumeric() && yn.IsNumeric() && xn != yn {
		if t := c.equality(x.P, syntax.EQ, dx, dy); t.K != types.Invalid {
			if x.Op == syntax.EQ || x.Op == syntax.NE {
				// Inapplicable to the smart-cast types: kotlinc warns.
				c.warnf(syntax.StartPos(x), "EQUALITY_NOT_APPLICABLE_WARNING", "operator '%s' cannot be applied to '%s' and '%s'", x.Op, xt, yt)
			}
			t = types.Wider(xn, yn)
			if types.MayBeNull(xt) || types.MayBeNull(yt) {
				t = t.Nullable()
			}
			return t
		}
		c.errs = c.errs[:n]
	}
	if t := c.equality(x.P, x.Op, xt, yt); t.K != types.Invalid {
		return t
	}
	m := len(c.errs)
	if t := c.equality(x.P, x.Op, dx, dy); t.K != types.Invalid {
		// Compared as the declared types: the operands are read as those.
		// As kotlinc, a comparison inapplicable only to the smart-cast
		// types is EQUALITY_NOT_APPLICABLE_WARNING, but of enums or of
		// values without identity.
		general := m == n+1 && strings.HasPrefix(c.errs[n].Msg, "operator '") && c.generalEquality(x.Op, xt, yt)
		c.errs = c.errs[:n]
		if general && c.componentEquality(x.P, x.Op, xt, yt) {
			// As K2, an intersection compares as any of its components:
			// x == "" for an x smart cast to String & Int.
			general = false
		}
		if general {
			c.warnf(syntax.StartPos(x), "EQUALITY_NOT_APPLICABLE_WARNING", "operator '%s' cannot be applied to '%s' and '%s'", x.Op, xt, yt)
		}
		for _, e := range []syntax.Expr{x.X, x.Y} {
			if id, ok := e.(*syntax.Ident); ok && id.Cast {
				id.Cast = false
				id.SetType(id.Sym.Type)
			}
		}
		return t
	}
	c.errs = c.errs[:m]
	return types.InvalidType
}

// generalEquality reports whether kotlinc's diagnostic of comparing
// values of types xt and yt with op, if it is inapplicable, is
// EQUALITY_NOT_APPLICABLE: not of enums, nor an identity comparison of a
// value without identity.
func (c *Checker) generalEquality(op syntax.Kind, xt, yt types.Type) bool {
	x, y := xt.Flex().NonNull(), yt.Flex().NonNull()
	if c.enumType(x) || c.enumType(y) {
		return false
	}
	if op == syntax.EQ_EQ_EQ || op == syntax.NOT_EQ_EQ {
		return !x.IsPrimitive() && !y.IsPrimitive() && !types.IsValue(x) && !types.IsValue(y)
	}
	return true
}

// originalType returns the type of x, of type t, before smart casts: a
// variable's declared type.
func originalType(x syntax.Expr, t types.Type) types.Type {
	if id, ok := x.(*syntax.Ident); ok && id.Sym != nil && id.Sym.Kind != types.Static && id.Sym.Type.K != types.Invalid {
		return id.Sym.Type
	}
	return t
}

// mayBeNullEnums reports whether values of types xt and yt are both of
// enums, or null.
func (c *Checker) mayBeNullEnums(xt, yt types.Type) bool {
	return types.MayBeNull(xt) && types.MayBeNull(yt) && c.enumType(xt.Flex().NonNull()) && c.enumType(yt.Flex().NonNull())
}

// declaredOf returns the declared type of x if x is a variable that a
// smart cast gives another class.
func declaredOf(x syntax.Expr) (types.Type, bool) {
	if id, ok := x.(*syntax.Ident); ok && id.Cast && id.Sym != nil && id.Sym.Type.K != types.Invalid {
		return id.Sym.Type, true
	}
	return types.Type{}, false
}

// floatOf returns Double or Float if values of type t are of that type:
// t is it, nullable or not, or a type parameter bounded by it, or else
// InvalidType.
func floatOf(t types.Type) types.Type {
	b := t.Flex().NonNull()
	for b.K == types.TypeParam {
		b = b.Param().Bound().Flex().NonNull()
	}
	if b.K == types.Double || b.K == types.Float {
		return b
	}
	return types.InvalidType
}

// mayBeSame reports whether values of class types x and y may be one
// object although neither type is a subtype of the other: their classes
// are, with other type arguments, or one is an interface and the other
// class can be subclassed. ktor compares a Continuation<TSubject> with an
// object that is a Continuation<Unit>.
func (c *Checker) mayBeSame(x, y types.Type) bool {
	if x.K != types.Class && y.K == types.Class {
		x, y = y, x
	}
	if x.K != types.Class {
		return false
	}
	if y.K != types.Class {
		// A built-in type and a supertype of its class with other type
		// arguments: Double and Comparable<Float>.
		_, ok := c.asSuper(y, x.C)
		return ok
	}
	if _, ok := c.asSuper(x, y.C); ok {
		return true
	}
	if _, ok := c.asSuper(y, x.C); ok {
		return true
	}
	x.C.Ensure()
	y.C.Ensure()
	if x.C.Annotation || y.C.Annotation {
		// As with kotlinc, an annotation may be compared with any
		// object: A == B for two annotation classes.
		return true
	}
	return x.C.Interface && !y.C.Final || y.C.Interface && !x.C.Final
}

// declaredIfNull returns the type of receiver x, of type t: a variable
// that a null check smart-casts to Nothing? has its declared type's
// members too, as Kotlin's intersection type has, s?.length for a
// String? s known to be null, so x is seen with its declared type.
//
// So has a variable of a class type smart-cast to a type parameter without
// bounds: ktor's first.remove() for a first: Node known to be a T.
func (c *Checker) declaredIfNull(x syntax.Expr, t types.Type) types.Type {
	id, ok := x.(*syntax.Ident)
	if !ok || id.Sym == nil || id.Sym.Type.K == types.Null || id.Sym.Type.K == types.Invalid {
		return t
	}
	declared := id.Sym.Type
	switch {
	case t.K == types.Null:
		// A platform value known to be null is a Nothing?, whose members
		// need a safe call: my.foo() after my == null.
		declared = declared.Nullable()
	case t.IsParam() && len(t.Param().Bounds) == 0 && !declared.IsParam() && declared.K != types.Any:
		if !types.MayBeNull(t) {
			declared = declared.NonNull()
		}
	default:
		return t
	}
	id.Cast = false
	id.SetType(declared)
	return declared
}
