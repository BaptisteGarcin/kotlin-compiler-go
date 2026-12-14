package check

import (
	"slices"

	"github.com/barteo/kotlin-compiler-go/internal/syntax"
	"github.com/barteo/kotlin-compiler-go/internal/types"
)

// This file reports kotlinc's WRONG_TYPE_FOR_JAVA_OVERRIDE
// (FirOverrideJavaNullabilityWarningChecker): an override of a Java
// method whose types the nullability that Java annotations kotlinc only
// warns by (types.WarnNull, see jsr305.go), or the mutability
// (types.WarnMut), doesn't allow. With them, the
// Java method's result is a type the override's must be a subtype of, and
// its parameters' types the override's must be: fun get(): T of a
// T get() that a @Nonnull default makes not null, T & Any, may return
// null, and fun set(x: T) of a void set(T x) takes a nullable value where
// the method doesn't.
//
// As the other warnings, each is judged only where kc's types make it
// certain: by the top of the types, of a result or parameter that is a
// platform type in the Java method, the override's written as nullable or
// a type parameter that may be (a bare T), and, for a parameter that the
// annotations make nullable, written as one that can't be null.

// javaOverrideWarning reports override fd of the methods over.
func (c *Checker) javaOverrideWarning(fd *syntax.FunDecl, over []*types.FunSym) {
	f := fd.Sym
	for _, g := range over {
		if !isJavaClass(g.Owner) {
			if c.inferredNotNullOverride(f, g, over) {
				c.warnf(modPos(fd.Written, "override", fd.P), "WRONG_TYPE_FOR_JAVA_OVERRIDE", "override '%s' has incorrect nullability/mutability in its signature compared to the overridden declaration in '%s'", f.Name, g.Owner.DisplayName())
				return
			}
			continue
		}
		if len(g.Params) != len(f.Params) {
			continue
		}
		// Only those it overrides directly: not one that another of
		// them, of a subclass of its class, overrides.
		if slices.ContainsFunc(over, func(h *types.FunSym) bool { return h.Owner != g.Owner && h.Owner.IsSubclassOf(g.Owner) }) {
			continue
		}
		if wrongJavaOverride(f, g) {
			c.warnf(modPos(fd.Written, "override", fd.P), "WRONG_TYPE_FOR_JAVA_OVERRIDE", "override '%s' has incorrect nullability/mutability in its signature compared to the overridden declaration in '%s'", f.Name, g.Owner.DisplayName())
			return
		}
	}
}

// inferredNotNullOverride reports whether f gives a nullable result in
// place of g's, a Kotlin function it overrides directly whose result type
// is inferred from an expression body that Java annotations only warn is
// not null: of open fun g() = J.foo(), a @NonNull foo in warning mode,
// override fun g(): Foo?.
func (c *Checker) inferredNotNullOverride(f, g *types.FunSym, over []*types.FunSym) bool {
	d, ok := g.Decl.(*syntax.FunDecl)
	if !ok || d.Ret != nil || d.ExprBody == nil || !g.Ret.P || !mayBeNullWritten(f.Ret) {
		return false
	}
	if slices.ContainsFunc(over, func(h *types.FunSym) bool { return h.Owner != g.Owner && h.Owner.IsSubclassOf(g.Owner) }) {
		return false
	}
	return c.warnOfExpr(d.ExprBody) == types.WarnNotNull
}

// wrongJavaOverride reports whether f's types are not those that the
// warning-level nullability of g, a Java method it overrides, allows.
func wrongJavaOverride(f, g *types.FunSym) bool {
	if g.Ret.P && g.WarnRet == types.WarnNotNull && mayBeNullWritten(f.Ret) {
		return true
	}
	// A read-only collection result of a method whose mutability
	// annotation, @Mutable, makes it the mutable one.
	if g.WarnRetMut == types.WarnMutable && f.Ret.K == types.Class && f.Ret.C.Mutable != nil && !f.Ret.P {
		return true
	}
	for i, p := range g.Params {
		t := f.Params[i].Type
		if !p.Type.P {
			continue
		}
		switch p.WarnNull {
		case types.WarnNotNull:
			if mayBeNullWritten(t) {
				return true
			}
		case types.WarnNullable:
			if definitelyNonNull(t) {
				return true
			}
		}
	}
	return false
}

// mayBeNullWritten reports whether t, a type of a Kotlin declaration, may
// be null: nullable, or a type parameter whose bound is.
func mayBeNullWritten(t types.Type) bool {
	return t.K != types.Invalid && !t.P && types.MayBeNull(t)
}
