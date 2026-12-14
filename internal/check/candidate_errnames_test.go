package check

import (
	"slices"
	"testing"
)

// TestCandidateErrorNames checks, against kotlinc 2.5.0's names, the
// errors of calls whose candidates don't apply, which kc reported under
// other names.
func TestCandidateErrorNames(t *testing.T) {
	for _, tc := range []struct {
		name, src string
		want      []string
	}{
		// x[i] op= v without opAssign is x.set(i, x.get(i) op v): when op
		// applies and set doesn't take its result, K2 reports the
		// assignment operator unresolved; an op that doesn't apply is
		// op's error, and x[i]++ keeps set's (operatorsOverloading/
		// InconsistentGetSet.kt, parenthesesWithIndexedAssignmentOrSet*).
		{"compound assignment of an element that set doesn't take", `
object M {
    operator fun get(i: Int) = 0
    operator fun set(i: Int, newValue: String) {}
}
object N {
    operator fun get(i: Int) = 0
    operator fun set(i: Int, newValue: Int) {}
}
object Q {
    operator fun get(i: Int) = 0
    operator fun set(i: Int, j: Int, newValue: Int) {}
}
class P
operator fun P?.plus(n: Int): P? = this
fun t(a: Array<P>, l: MutableList<P>) {
    M[0] += 1
    N[0] += "s"
    M[0] -= 1
    Q[0] *= 1
    a[0] += 1
    l[0] += 1
    ++M[0]
    N[0] += 1
}
`, []string{"17:UNRESOLVED_REFERENCE", "18:NONE_APPLICABLE", "19:UNRESOLVED_REFERENCE", "20:UNRESOLVED_REFERENCE", "21:UNRESOLVED_REFERENCE", "22:UNRESOLVED_REFERENCE", "23:ARGUMENT_TYPE_MISMATCH"}},
		// A lambda that declares no parameters, of a function type that
		// has several, has no it; an anonymous function without the
		// expected receiver is checked without one (AutoCreatedIt.kt,
		// functionAsExpression/ReceiverByExpectedType.kt).
		{"function literals that don't fit their function type", `
fun bar(f: (Int, Int) -> Int) {}
fun foo(f: String.() -> Int) {}
fun test() {
    bar { it + 1 }
    foo(fun () = length)
}
`, []string{"5:ARGUMENT_TYPE_MISMATCH", "5:UNRESOLVED_REFERENCE", "6:ARGUMENT_TYPE_MISMATCH", "6:UNRESOLVED_REFERENCE"}},
		// x++ of a builder's variable whose type isn't inferred yet: K2's
		// candidates are every inc (pcla/unsafeAssignmentExtra.kt).
		{"increment of a builder's variable", `
interface Foo<T : Any> {
    var a: T
}
fun <T : Any> myBuilder(block: Foo<T>.() -> Unit): Foo<T> = null!!
fun main() {
    myBuilder {
        a = 45
        a++
    }
}
`, []string{"9:NONE_APPLICABLE"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := checkErrorNames(t, tc.src)
			if !slices.Equal(got, tc.want) {
				t.Errorf("errors\n got %q\nwant %q", got, tc.want)
			}
		})
	}
}
