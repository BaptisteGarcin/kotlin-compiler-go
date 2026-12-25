package check

import (
	"fmt"

	"github.com/barteo/kotlin-compiler-go/internal/syntax"
	"github.com/barteo/kotlin-compiler-go/internal/types"
)

// Language features that are off by default in Kotlin 2.5 (sinceVersion
// null in LanguageFeature), whose use kotlinc reports as UNSUPPORTED_FEATURE
// with the feature's presentable name, as FirHelpers' requireFeatureSupport
// does.

// unsupportedFeature reports the use, at p, of the disabled language
// feature whose presentable name (LanguageFeature.presentableName, the
// entry's name split into lower-case words) is name.
func (c *Checker) unsupportedFeature(p syntax.Pos, name string) {
	c.errorf(p, "UNSUPPORTED_FEATURE", "The feature \"%s\" is unsupported.", name)
}

// experimentalFeature reports the use, at p, of the experimental language
// feature whose presentable name is name, which kotlinc 2.5 enables with
// the compiler argument arg, as FirHelpers' requireFeatureSupport does for
// a feature without a sinceVersion.
func (c *Checker) experimentalFeature(p syntax.Pos, name, arg string) {
	c.errorf(p, "UNSUPPORTED_FEATURE", "%s", experimentalMsg(name, arg))
}

// experimentalMsg is kotlinc's message for the use of the experimental
// feature name, which the compiler argument arg enables.
func experimentalMsg(name, arg string) string {
	return fmt.Sprintf("The feature \"%s\" is experimental and should be enabled explicitly. This can be done by supplying the compiler argument '%s', but note that no stability guarantees are provided.", name, arg)
}

// companionExt reports whether modifiers mods, of a function or property
// that has an extension receiver if recv is set, make it a companion
// extension, companion fun C.f(), which needs CompanionExtensions, off by
// default in Kotlin 2.5. kotlinc declares it, as an extension of C's
// companion, but with the feature off no call finds it: kc declares it
// hidden.
func companionExt(mods *syntax.Modifiers, recv bool) bool {
	if !recv {
		return false
	}
	for _, w := range mods.Written {
		if w.Name == "companion" {
			return true
		}
	}
	return false
}

// equalityBounds checks the @EqualityBound annotations of function f's
// parameters, a member of class owner or a top-level function if owner is
// nil, as FirExplicitEqualityBoundAnnotationChecker: on a parameter of
// another function than equals the annotation is UNSUPPORTED, and on
// equals' it needs StrictEquals, off by default (see strict_equals.go).
// The annotation is recognized through a typealias or an import alias
// too.
func (c *Checker) equalityBounds(f *syntax.FunDecl, owner *types.ClassSym) {
	for _, p := range f.Params {
		for i := range p.Annotations {
			a := &p.Annotations[i]
			if a.Source == nil || a.Source.Name != "kotlin/EqualityBound" {
				continue
			}
			switch {
			case isEqualsDecl(f, owner) && c.strictEqualsOn():
				c.checkEqualityBound(f, owner, a)
			case isEqualsDecl(f, owner):
				c.unsupportedFeature(a.P, "strict equals")
			default:
				c.errorf(a.P, "UNSUPPORTED", "'EqualityBound' annotation is only supported for parameters of 'equals' operator.")
			}
		}
	}
}

// isEqualsDecl reports whether f, declared in class owner, is an equals
// that overrides Any's: a member equals(Any?): Boolean without a receiver.
func isEqualsDecl(f *syntax.FunDecl, owner *types.ClassSym) bool {
	if owner == nil || f.Name != "equals" || f.Recv != nil || len(f.Params) != 1 || len(f.Contexts) > 0 {
		return false
	}
	s := f.Params[0].Sym
	if s == nil || s.Type != types.AnyType.Nullable() {
		return false
	}
	return f.Sym == nil || f.Sym.Ret == types.BoolType
}

// syntheticPropRef reports callable reference x, checked, that names a
// synthetic property of a Java class, getX() seen as x, as
// FirUnsupportedSyntheticCallableReferenceChecker: references to them need
// ReferencesToSyntheticJavaProperties, off by default. A Java getter that
// overrides a Kotlin property's is that property, and a reference that is
// a property's delegate is allowed (KT-47299).
func (c *Checker) syntheticPropRef(x *syntax.Lambda) {
	if x.Ref == nil || x.Body == nil || len(x.Body.Stmts) != 1 {
		return
	}
	s, ok := x.Body.Stmts[0].(*syntax.ExprStmt)
	if !ok {
		return
	}
	m, ok := s.X.(*syntax.Member)
	if !ok || m.Getter == nil || m.Getter.Ext || m.Getter.Static || m.Getter.Owner == nil || m.Name != x.Ref.Name || m.Getter.Name == x.Ref.Name {
		return
	}
	// The getter may be the program's override of a Java one.
	if !isJavaClass(m.Getter.Owner) && m.Getter.Owner.External || kotlinPropAbove(m.Getter.Owner, x.Ref.Name, m.Getter.Name) || c.delegateRefs[x] {
		return
	}
	c.unsupportedFeature(x.Ref.NameP, "references to synthetic java properties")
}

// kotlinPropAbove reports whether cls or a class it extends has a Kotlin
// property named name: of a class Kotlin compiled or of the program, or
// of a Java class Kotlin sees as its own that declares its getter, getter
// (java.lang.Throwable's getMessage, Kotlin's message).
func kotlinPropAbove(cls *types.ClassSym, name, getter string) bool {
	found := false
	cls.Supertypes(func(k *types.ClassSym) bool {
		k.Ensure()
		mapped := platformMapped[k.Name] != "" || k.External && !k.FromKotlin && !isJavaClass(k)
		p := k.Prop(name)
		if !isJavaClass(k) && (k.KProps[name] != nil || p != nil && !p.Private) || mapped && len(k.Methods[getter]) > 0 {
			found = true
		}
		return !found
	})
	return found
}

// markDelegateRef records x, a property's delegate, val p by x, if it is
// a callable reference.
func (c *Checker) markDelegateRef(x syntax.Expr) {
	if l, ok := x.(*syntax.Lambda); ok && l.Ref != nil {
		if c.delegateRefs == nil {
			c.delegateRefs = map[*syntax.Lambda]bool{}
		}
		c.delegateRefs[l] = true
	}
}
