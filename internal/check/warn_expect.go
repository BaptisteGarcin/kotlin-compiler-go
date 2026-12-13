package check

import (
	"strings"

	"github.com/barteo/kotlin-compiler-go/internal/syntax"
	"github.com/barteo/kotlin-compiler-go/internal/types"
)

// This file reports, with -Wextra, the redundant visibility modifiers and
// Unit return types of the file's expect declarations, which kotlinc
// judges as it does the others, though the parser leaves them out of the
// program (see expect.go) and the checker resolves nothing of them: by
// what is written, then. An override function's visibility without a
// modifier, which its supertypes give, is its actual's, and an override
// property's isn't judged.

// expectRedundancies reports the expect declarations' redundant
// visibility modifiers and Unit return types.
func (c *Checker) expectRedundancies() {
	if !c.u.extraWarnings {
		return
	}
	c.expectDecls(c.file.Expects, nil)
}

// expectDecls reports those of ds, the members of the expect classes
// outer, innermost last, or top-level declarations.
func (c *Checker) expectDecls(ds []syntax.Decl, outer []*syntax.ClassDecl) {
	in := len(outer) > 0
	cv, known := expectContainer(outer)
	for _, d := range ds {
		switch d := d.(type) {
		case *syntax.FunDecl:
			if !d.Override {
				c.visibilityWarningIn(d.Written, syntax.Public, in, false, cv, known)
			} else if k, f := c.actualMember(outer, d); f != nil {
				// An override's visibility is the overridden members',
				// which its actual's give.
				if v, ok := c.overriddenVisibility(k, f); ok {
					c.visibilityWarningIn(d.Written, v, in, false, cv, known)
				}
			}
			if d.Ret != nil && d.Body == nil && d.ExprBody == nil && c.writtenUnit(d.Ret) {
				c.warnf(d.Ret.P, "REDUNDANT_RETURN_UNIT_TYPE", "redundant 'Unit' return type")
			}
		case *syntax.PropDecl:
			if !d.Override {
				c.visibilityWarningIn(d.Written, syntax.Public, in, false, cv, known)
			}
		case *syntax.ClassDecl:
			c.visibilityWarningIn(d.Written, syntax.Public, in, false, cv, known)
			inner := append(outer[:len(outer):len(outer)], d)
			icv, iknown := expectContainer(inner)
			for _, cp := range d.CtorParams {
				if cp.IsProp && !cp.Override {
					c.visibilityWarningIn(cp.Written, syntax.Public, true, false, icv, iknown)
				}
			}
			if !d.Interface && !d.Object {
				c.visibilityWarningIn(d.CtorMods.Written, ctorVisibilityOf(d), true, false, icv, iknown)
			}
			c.expectDecls(d.Members, inner)
		case *syntax.SecondaryCtor:
			if in {
				c.visibilityWarningIn(d.Written, ctorVisibilityOf(outer[len(outer)-1]), true, false, cv, known)
			}
		}
	}
}

// expectContainer returns the effective visibility of the members of
// the innermost of expect classes outer, as containerVisibility does: the
// lowest of theirs, if they are comparable.
func expectContainer(outer []*syntax.ClassDecl) (syntax.Visibility, bool) {
	v, known := syntax.Public, true
	for _, k := range outer {
		switch d, ok := compareVisibility(k.Visibility, v); {
		case !ok:
			known = false
		case d < 0:
			v = k.Visibility
		}
	}
	return v, known
}

// writtenUnit reports whether type ref, written on a declaration that
// isn't resolved, is certainly kotlin.Unit: Unit, which no class or
// typealias of the program's or of an import shadows, or kotlin.Unit.
func (c *Checker) writtenUnit(ref *syntax.TypeRef) bool {
	if ref.Nullable || len(ref.Args) > 0 || ref.Ret != nil || ref.And != nil || ref.Outer != nil || len(ref.Annotations) > 0 {
		return false
	}
	switch ref.Name {
	case "kotlin.Unit":
		return true
	case "Unit":
		k := c.findClassifier("Unit")
		return k.alias == nil && (k.cls == nil || strings.TrimSuffix(k.cls.Name, ";") == "kotlin/Unit")
	}
	return false
}

// actualMember returns the actual class of expect classes outer, the
// innermost last, and its own function that is the actual of member d,
// the one of d's name with as many parameters, or nils.
func (c *Checker) actualMember(outer []*syntax.ClassDecl, d *syntax.FunDecl) (*types.ClassSym, *types.FunSym) {
	if len(outer) == 0 || d.Recv != nil {
		return nil, nil
	}
	k := c.pkg.Classes[outer[0].Name]
	for _, o := range outer[1:] {
		if k == nil {
			return nil, nil
		}
		k = k.Nested[o.Name]
	}
	if k == nil {
		return nil, nil
	}
	var f *types.FunSym
	for _, m := range c.javaMethods(k, d.Name) {
		if m.Owner == k && len(m.Params) == len(d.Params) && m.Recv.K == types.Invalid {
			if f != nil {
				return nil, nil
			}
			f = m
		}
	}
	return k, f
}

// expectActualClassesInBeta reports EXPECT_ACTUAL_CLASSIFIERS_ARE_IN_BETA_WARNING
// on the file's expect and actual classes and typealiases, nested ones
// too, as K2's FirExpectActualClassifiersAreInBetaChecker does in a
// multiplatform compilation without -Xexpect-actual-classes: at the
// modifier, or the name of a class nested in an expect class, which is
// expect without one.
func (c *Checker) expectActualClassesInBeta() {
	if c.u.notMultiplatform || c.u.expectActualClasses {
		return
	}
	seen := map[syntax.Decl]bool{}
	var walk func(ds []syntax.Decl, inExpect bool)
	walk = func(ds []syntax.Decl, inExpect bool) {
		for _, d := range ds {
			if seen[d] {
				continue
			}
			seen[d] = true
			var m *syntax.Modifiers
			var members []syntax.Decl
			switch d := d.(type) {
			case *syntax.ClassDecl:
				m, members = &d.Modifiers, d.Members
			case *syntax.TypeAliasDecl:
				m = &d.Modifiers
			default:
				continue
			}
			expect := inExpect || m.Expect
			switch {
			case m.Expect && m.ExpectP.Line > 0:
				c.robustWarnf(m.ExpectP, "EXPECT_ACTUAL_CLASSIFIERS_ARE_IN_BETA_WARNING", "%s", inBetaMsg)
			case m.Actual && m.ActualP.Line > 0:
				c.robustWarnf(m.ActualP, "EXPECT_ACTUAL_CLASSIFIERS_ARE_IN_BETA_WARNING", "%s", inBetaMsg)
			case expect || m.Actual:
				c.robustWarnf(declNamePos(d), "EXPECT_ACTUAL_CLASSIFIERS_ARE_IN_BETA_WARNING", "%s", inBetaMsg)
			}
			walk(members, expect)
		}
	}
	walk(c.file.Expects, true)
	walk(c.file.Decls, false)
}

const inBetaMsg = "'expect'/'actual' classes (including interfaces, objects, annotations, enums, and 'actual' typealiases) are in Beta. " +
	"Consider using the '-Xexpect-actual-classes' flag to suppress this warning. Also see: https://youtrack.jetbrains.com/issue/KT-61573"
