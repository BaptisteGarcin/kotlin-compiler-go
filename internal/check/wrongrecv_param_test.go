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
