package check

import (
	"github.com/barteo/kotlin-compiler-go/internal/syntax"
	"github.com/barteo/kotlin-compiler-go/internal/types"
)

// uselessAliasArgs reports whether class literal ref::class, written
// with type arguments, names a typealias whose arguments kotlinc 2.5 only
// warns of, and warns of them (CLASS_LITERAL_LHS_NOT_A_CLASS_WARNING, an
// error from Kotlin 2.6, ForbidUselessTypeArgumentsIn26): a typealias of
// a class without type arguments, as typealias A<T> = String, or of an
// array a class literal may name, as typealias A<T> = Array<Int>. t is
// the typealias's expansion.
func (c *Checker) uselessAliasArgs(ref *syntax.TypeRef, t types.Type) bool {
	if ref.Outer != nil || len(ref.Args) == 0 || c.lookupAlias(ref.Name) == nil {
		return false
	}
	if t.A.Len() > 0 && !(t.IsArray() && classLitArray(t)) {
		return false
	}
	c.uselessArgs(ref.P, "CLASS_LITERAL_LHS_NOT_A_CLASS_WARNING", "Only classes are allowed on the left-hand side of a class literal")
	return true
}
