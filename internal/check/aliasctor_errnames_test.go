package check

import (
	"slices"
	"strings"
	"testing"
)

// TestAliasConstructorErrorNames checks, as kotlinc 2.5.0 reports them,
// the errors of typealias constructor calls whose type arguments can't be
// inferred and of inner class supertypes whose outer type argument is
// projected.
func TestAliasConstructorErrorNames(t *testing.T) {
	for _, tc := range []struct {
		name, src string
		want      []string
	}{
		// The alias's argument inside the class's is inferred with it,
		// and Int is no Cons (typeAliasConstructorTypeArgumentsInference.kt).
		{"an alias argument inside the class's", `
class Cons<T>(val head: T, val tail: Cons<T>?)
typealias C<T> = Cons<T>
typealias CC<T> = C<C<T>>
typealias CD<T> = Cons<Cons<T>>
val test3 = CC(1, 2)
val test4 = CD(1, null)
val test5 = CC(C(1, null), null)
`, []string{
			"6:ARGUMENT_TYPE_MISMATCH", "6:CANNOT_INFER_PARAMETER_TYPE",
			"7:CANNOT_INFER_PARAMETER_TYPE",
		}},
		// The two captures of one argument conflict, which no T is
		// (noApproximationInTypeAliasArgumentSubstitution.kt); those of
		// two arguments only make the second mismatch.
		{"one argument's conflicting captures", `
typealias TMap<T> = Map<T, T>
fun <T> foo2(m: TMap<T>) = m
fun <T> cp(a: MutableList<T>, b: MutableList<T>) {}
fun bar2(m: TMap<*>, x: MutableList<out Number>) {
    foo2(m)
    cp(x, x)
}
`, []string{
			"6:ARGUMENT_TYPE_MISMATCH", "6:CANNOT_INFER_PARAMETER_TYPE",
			"7:ARGUMENT_TYPE_MISMATCH",
		}},
		// A projected outer class type argument is the projection's error,
		// not a missing receiver (innerClassTypeAliasConstructorInSupertypes.kt).
		{"an inner superclass's projected outer argument", `
typealias GIInt = Generic<Int>.Inner
typealias GIStar = Generic<*>.Inner
class Generic<T1> {
    open inner class Inner
    inner class Test2 : GIInt()
    inner class Test3 : GIStar()
    inner class Test3a : Generic<*>.Inner()
}
`, []string{
			"6:INNER_CLASS_CONSTRUCTOR_NO_RECEIVER",
			"7:CONSTRUCTOR_OR_SUPERTYPE_ON_TYPEALIAS_WITH_TYPE_PROJECTION_ERROR",
			"8:PROJECTION_IN_IMMEDIATE_ARGUMENT_TO_SUPERTYPE",
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			want := slices.Sorted(slices.Values(tc.want))
			if got := checkErrorNames(t, tc.src); strings.Join(got, " ") != strings.Join(want, " ") {
				t.Errorf("got %v, want %v", got, want)
			}
		})
	}
}
