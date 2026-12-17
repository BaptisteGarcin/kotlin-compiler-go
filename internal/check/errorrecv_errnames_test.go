package check

import (
	"strings"
	"testing"
)

// TestErrorRecvErrorNames checks the errors of calls on a receiver that
// is itself an error, as kotlinc 2.5.0 reports them. A generic extension
// whose receiver mentions its own type parameters cannot take an error
// receiver: it is inapplicable for the receiver (unless the receiver is
// an unresolved name), and its type parameters are not inferred. A
// non-generic extension takes it silently. The members of an ambiguous
// call's result are unresolved.
func TestErrorRecvErrorNames(t *testing.T) {
	for _, tc := range []struct {
		name, src string
		want      []string
	}{
		{"ambiguous receiver", `
fun f(a: Any, b: String) = 1
fun f(a: String, b: Any) = 2
fun Any.ext() {}
fun <T> T.gen() {}
fun test() {
    f("", "").ext()
    f("", "").gen()
    f("", "").length
}
`, []string{
			"7:OVERLOAD_RESOLUTION_AMBIGUITY",
			"8:CANNOT_INFER_PARAMETER_TYPE", "8:OVERLOAD_RESOLUTION_AMBIGUITY", "8:UNRESOLVED_REFERENCE_WRONG_RECEIVER",
			"9:OVERLOAD_RESOLUTION_AMBIGUITY", "9:UNRESOLVED_REFERENCE",
		}},
		{"unresolved type", `
fun Any.ext() {}
fun <T> T.gen() {}
fun test(y: Unresolved) {
    y.ext()
    y.gen()
    y.let { it.length }
}
`, []string{
			"4:UNRESOLVED_REFERENCE",
			"6:CANNOT_INFER_PARAMETER_TYPE", "6:UNRESOLVED_REFERENCE_WRONG_RECEIVER",
			// T and R of let, and the lambda's it.
			"7:CANNOT_INFER_PARAMETER_TYPE", "7:CANNOT_INFER_PARAMETER_TYPE", "7:CANNOT_INFER_PARAMETER_TYPE",
			"7:UNRESOLVED_REFERENCE", "7:UNRESOLVED_REFERENCE_WRONG_RECEIVER",
		}},
		{"lambda of an inapplicable candidate", `
fun f(a: Any, b: String) = 1
fun f(a: String, b: Any) = 2
class CheckTypeInv<T>
fun <E> CheckTypeInv<E>.chk() {}
infix fun <T> T.checkType(f: CheckTypeInv<T>.() -> Unit) {}
fun test() {
    f("", "") checkType { chk<Int>() }
    zz() checkType { chk<Int>() }
}
`, []string{
			// checkType's T, chk's receiver, and chk's E, not inferred, at
			// its type argument (testWithModifiedMockJdk/notConsideredMethod.kt).
			"8:CANNOT_INFER_PARAMETER_TYPE", "8:CANNOT_INFER_PARAMETER_TYPE", "8:OVERLOAD_RESOLUTION_AMBIGUITY",
			"8:UNRESOLVED_REFERENCE_WRONG_RECEIVER", "8:UNRESOLVED_REFERENCE_WRONG_RECEIVER",
			"9:CANNOT_INFER_PARAMETER_TYPE", "9:CANNOT_INFER_PARAMETER_TYPE", "9:UNRESOLVED_REFERENCE", "9:UNRESOLVED_REFERENCE_WRONG_RECEIVER",
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := strings.Join(checkErrorNames(t, tc.src), " ")
			if want := strings.Join(tc.want, " "); got != want {
				t.Errorf("got  %s\nwant %s", got, want)
			}
		})
	}
}
