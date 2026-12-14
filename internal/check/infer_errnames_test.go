package check

import (
	"slices"
	"testing"
)

// TestInferenceErrorNames checks, against kotlinc 2.5.0's names, errors
// of type variables K2 can't infer, which kc reported under other names
// or not besides the line's other errors.
func TestInferenceErrorNames(t *testing.T) {
	for _, tc := range []struct {
		name, src string
		want      []string
	}{
		// A call whose type arguments are out of their bounds doesn't
		// apply, and K2 doesn't complete its system: the variables of a
		// generic argument of no arguments are inferred by nothing
		// (generics/projectionsScope/typeParameterBounds.kt).
		{"arguments of a call out of its bounds", `
class Out<out X>
class A<T> {
    fun <E : Out<T>> foo1(x: E) = 1
}
fun <E : Number> num(x: List<E>) = 1
fun <T> make(): Out<T> = Out()
fun t(a: A<out CharSequence>) {
    a.foo1<Out<CharSequence>>(Out())
    a.foo1<Out<CharSequence>>(make())
    num<String>(emptyList())
}
`, []string{"10:CANNOT_INFER_PARAMETER_TYPE", "10:INAPPLICABLE_CANDIDATE", "10:UPPER_BOUND_VIOLATED", "11:CANNOT_INFER_PARAMETER_TYPE", "11:INAPPLICABLE_CANDIDATE", "11:UPPER_BOUND_VIOLATED", "9:CANNOT_INFER_PARAMETER_TYPE", "9:INAPPLICABLE_CANDIDATE", "9:UPPER_BOUND_VIOLATED"}},
		// A receiver of a type K2 can't infer has its variable's bound's
		// members only (inference/expectedTypeDoubleReceiver.kt).
		{"receiver of a type not inferred", `
fun <T> foo(): T = TODO()
class B {
    fun <T> fooB(): T = TODO()
}
val b1 = foo().fooB() as B
val b2 = B().fooB().fooB() as B
val b3 = foo().toString()
`, []string{"6:CANNOT_INFER_PARAMETER_TYPE", "6:UNRESOLVED_REFERENCE", "7:CANNOT_INFER_PARAMETER_TYPE", "7:UNRESOLVED_REFERENCE", "8:CANNOT_INFER_PARAMETER_TYPE"}},
		// A conflicting projection is a star, which constrains nothing
		// (diagnostics/conflictingProjection.kt).
		{"expected type with a conflicting projection", `
class InInner<in G>
fun c1(): InInner<out Char> = InInner()
fun c2(): InInner<in Char> = InInner()
`, []string{"3:CANNOT_INFER_PARAMETER_TYPE", "3:CONFLICTING_PROJECTION"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := checkErrorNames(t, tc.src)
			if !slices.Equal(got, tc.want) {
				t.Errorf("errors\n got %q\nwant %q", got, tc.want)
			}
		})
	}
}
