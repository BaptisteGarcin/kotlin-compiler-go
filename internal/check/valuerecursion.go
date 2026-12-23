package check

import (
	"github.com/barteo/kotlin-compiler-go/internal/syntax"
	"github.com/barteo/kotlin-compiler-go/internal/types"
)

// valueRecursionViaTypeParams reports the parameter of value class d, of
// type t, that is a type parameter bounded, directly or through other
// type parameters, by d itself, as T of value class V<T : V<T>>(val x: T)
// (VALUE_CLASS_CANNOT_BE_RECURSIVE_VIA_TYPE_PARAMETERS_ERROR, Kotlin 2.5's
// ForbidValueClassRecursionViaTypeParameters). kotlinc's
// getValueClassTypeRecursionType takes the least upper bound of the
// type parameter for its class. It returns whether it did.
func (c *Checker) valueRecursionViaTypeParams(d *syntax.ClassDecl, t types.Type) bool {
	if t.K != types.TypeParam || d.CtorParams[0].Type == nil {
		return false
	}
	seen := map[*types.TypeParamSym]bool{}
	for t.K == types.TypeParam {
		p := t.Param()
		if seen[p] || len(p.Bounds) == 0 {
			return false
		}
		seen[p] = true
		t = p.Bounds[0]
	}
	if t.K != types.Class || t.C != d.Sym {
		return false
	}
	c.recursiveValue(d.CtorParams[0].Type.P, d.CtorParams[0].Sym.Type)
	return true
}

// recursiveValue reports a value class's parameter at pos, of type t, a
// value class or a type parameter bounded by one, that makes it recursive.
func (c *Checker) recursiveValue(pos syntax.Pos, t types.Type) {
	if t.K == types.TypeParam {
		c.errorf(pos, "VALUE_CLASS_CANNOT_BE_RECURSIVE_VIA_TYPE_PARAMETERS_ERROR", "Value class cannot be recursive.")
		return
	}
	c.errorf(pos, "VALUE_CLASS_CANNOT_BE_RECURSIVE", "value class cannot be recursive")
}
