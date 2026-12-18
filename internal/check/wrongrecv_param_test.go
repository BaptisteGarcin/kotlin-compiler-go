package check

import (
	"slices"
	"testing"
)

// TestWrongReceiverTypeParam checks calls on a value of a type
// parameter's type that its bounds have no member or extension of: as
// K2, the default imports' extensions are wrong receivers then, not an
// unsafe call, and the call is of the one candidate's type
// (tests/inference/pcla/regresssions/exponentialErrorsInCSInitial.kt).
func TestWrongReceiverTypeParam(t *testing.T) {
	got := checkErrorNames(t, `fun String.foo(): Int = 1
fun <T> g1(r: T) { r.foo() }
fun <T> g2(r: T): Int {
    val i = r[1]
    return i
}
fun <T : Any> g3(r: T): Int {
    val i = r[1]
    return i
}
fun <T> g4(r: T) { r.lines() }
fun g5(r: Any) { r[1] }
fun g6(k: Int) {
    sequence {
        val references = MutableList234(k) { it }.apply { }
        fun mark(): Int {
            val index = references[1]
            return index
        }
        yield(1)
    }
}
`)
	want := []string{
		"11:UNRESOLVED_REFERENCE_WRONG_RECEIVER",
		"12:NO_GET_METHOD",
		"14:CANNOT_INFER_PARAMETER_TYPE",
		"15:CANNOT_INFER_PARAMETER_TYPE", // apply's T, which K2 doesn't report
		"15:CANNOT_INFER_RECEIVER_PARAMETER_TYPE",
		"15:UNRESOLVED_REFERENCE",
		"15:UNRESOLVED_REFERENCE",
		"17:UNRESOLVED_REFERENCE_WRONG_RECEIVER",
		"18:RETURN_TYPE_MISMATCH",
		"20:ARGUMENT_TYPE_MISMATCH",
		"2:UNRESOLVED_REFERENCE_WRONG_RECEIVER",
		"4:UNRESOLVED_REFERENCE_WRONG_RECEIVER",
		"5:RETURN_TYPE_MISMATCH",
		"8:UNRESOLVED_REFERENCE_WRONG_RECEIVER",
		"9:RETURN_TYPE_MISMATCH",
	}
	if !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
}

// TestFailedSystemFixation checks the values of a builder's shared
// system that a call failed: as K2, an explicit this of the failed
// call's lambda is a receiver nothing infers, the failed call's variable
// is fixed to the receiver type of the first candidate that doesn't
// take its value, MatchGroupCollection of references[1], whose uses
// after it resolve on it, and a failed operator's call is a Double in a
// rangeTo (tests/inference/pcla/regresssions/exponentialErrorsInCSInitial.kt).
func TestFailedSystemFixation(t *testing.T) {
	got := checkErrorNames(t, `fun <R> g(r: R, k: Int) { for (t in r - 1 .. k) {} }
fun f(k: Int) {
    sequence {
        val references = MutableList234(k) { it }.apply {
            this[1] = k + 1
            val q = this[1]
        }
        fun mark(): Int {
            val index = references[1]
            references[1] = 2
            return 0
        }
        yield(1)
    }
}
`)
	want := []string{
		"10:NO_SET_METHOD",
		"13:ARGUMENT_TYPE_MISMATCH",
		"1:ARGUMENT_TYPE_MISMATCH",
		"1:ITERATOR_MISSING",
		"1:NONE_APPLICABLE",
		"3:CANNOT_INFER_PARAMETER_TYPE",
		"4:CANNOT_INFER_PARAMETER_TYPE", // apply's T, which K2 doesn't report
		"4:CANNOT_INFER_RECEIVER_PARAMETER_TYPE",
		"4:UNRESOLVED_REFERENCE",
		"4:UNRESOLVED_REFERENCE",
		"5:CANNOT_INFER_RECEIVER_PARAMETER_TYPE",
		"6:CANNOT_INFER_PARAMETER_TYPE",
		"6:CANNOT_INFER_RECEIVER_PARAMETER_TYPE",
		"9:UNRESOLVED_REFERENCE_WRONG_RECEIVER",
	}
	if !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
}
