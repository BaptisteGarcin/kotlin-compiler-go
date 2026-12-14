package check

import (
	"slices"
	"testing"
)

// TestDeclarationErrorNames checks, against kotlinc 2.5.0's names, errors
// of declarations that kc reported under other names or not besides the
// line's other errors.
func TestDeclarationErrorNames(t *testing.T) {
	for _, tc := range []struct {
		name, src string
		opts      Options
		want      []string
	}{
		// An annotation class in a local class is local too
		// (localAnnotationClass.kt), and a class or object has one
		// companion object at most, the misplaced ones too
		// (multipleDissallowedDefaultObjects.kt). kc reports a misplaced
		// companion twice where kotlinc reports it once.
		{"local annotation classes and companions", `
fun f() {
    class L {
        annotation class A
    }
}
class C {
    companion object
    object O {
        companion object X
        companion object Y
    }
}
`, Options{}, []string{"10:WRONG_MODIFIER_CONTAINING_DECLARATION", "10:WRONG_MODIFIER_CONTAINING_DECLARATION", "11:MANY_COMPANION_OBJECTS", "11:WRONG_MODIFIER_CONTAINING_DECLARATION", "11:WRONG_MODIFIER_CONTAINING_DECLARATION", "4:LOCAL_ANNOTATION_CLASS_ERROR", "4:NESTED_CLASS_NOT_ALLOWED"}},
		// A member that hides, without override, functions of two
		// supertypes that both give the parameter a default inherits
		// both (MultipleDefaultParametersInSupertypesNoOverride.kt).
		{"defaults inherited by a hiding member", `
interface I {
    fun g(x: Int = 1)
}
interface J {
    fun g(x: Int = 2)
}
abstract class K : I, J {
    fun g(x: Int) {}
}
`, Options{}, []string{"9:MULTIPLE_DEFAULTS_INHERITED_FROM_SUPERTYPES", "9:VIRTUAL_MEMBER_HIDDEN"}},
		// An extension property's setter of a projected-out type takes
		// nothing (kt10443.kt); a member property's assignment is a
		// mismatch.
		{"setter projected out", `
class Y<T>(var t: T)
var <T> Y<T>.proxyT: T
    get() = t
    set(value) { t = value }
fun test(y: Y<out Number>) {
    y.t = 5
    y.proxyT = 5
}
`, Options{}, []string{"7:ASSIGNMENT_TYPE_MISMATCH", "8:SETTER_PROJECTED_OUT"}},
		// Without -Xmulti-platform, an expect declaration and its actual
		// one are both reported (noMultiplatformProjects.kt), and an
		// anonymous function can't be expect or actual
		// (anonymousFunctionWithModifiersInStatementPosition.kt).
		{"expect and actual outside multiplatform", `
expect class E
actual class E
expect fun k(x: Int)
actual fun k(x: Int) {}
expect fun k(x: String)
fun m() {
    expect fun() {}
    actual fun() {}
}
`, Options{NotMultiplatform: true}, []string{"2:EXPECT_AND_ACTUAL_IN_THE_SAME_MODULE", "2:NOT_A_MULTIPLATFORM_COMPILATION", "3:EXPECT_AND_ACTUAL_IN_THE_SAME_MODULE", "3:NOT_A_MULTIPLATFORM_COMPILATION", "4:EXPECT_AND_ACTUAL_IN_THE_SAME_MODULE", "4:NOT_A_MULTIPLATFORM_COMPILATION", "5:EXPECT_AND_ACTUAL_IN_THE_SAME_MODULE", "5:NOT_A_MULTIPLATFORM_COMPILATION", "6:NOT_A_MULTIPLATFORM_COMPILATION", "8:EXPECTED_DECLARATION_WITH_BODY", "8:NOT_A_MULTIPLATFORM_COMPILATION", "8:WRONG_MODIFIER_TARGET", "9:NOT_A_MULTIPLATFORM_COMPILATION", "9:WRONG_MODIFIER_TARGET"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := checkErrorNamesWith(t, tc.src, tc.opts)
			if !slices.Equal(got, tc.want) {
				t.Errorf("errors\n got %q\nwant %q", got, tc.want)
			}
		})
	}
}
