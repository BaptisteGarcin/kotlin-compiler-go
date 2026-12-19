package check

import (
	"slices"
	"strings"
	"testing"
)

// TestLambdaParamErrorNames checks, as kotlinc 2.5.0 reports them, the
// errors of a lambda's parameters whose expected types are error types,
// and of a lambda that a generic call passes on for a fun interface.
func TestLambdaParamErrorNames(t *testing.T) {
	for _, tc := range []struct {
		name, src string
		want      []string
	}{
		// A declared parameter type that is unresolved is the lambda
		// parameter's own error; the same type as a call's type
		// argument is a placeholder K2 can't infer
		// (cannotInferParameterTypeWithInference.kt, kt49438.kt).
		{"unresolved parameter types", `
fun bar(f: (A) -> Unit) {}
fun <K> foo(x: K) {}
fun test() {
    bar { a -> }
    foo<(Unresolved) -> Float> { x -> 1f }
}
`, []string{
			"2:UNRESOLVED_REFERENCE",
			"5:UNRESOLVED_REFERENCE",
			"6:CANNOT_INFER_VALUE_PARAMETER_TYPE", "6:UNRESOLVED_REFERENCE",
		}},
		{"an unresolved receiver type in a type argument", `
fun <K> foo(x: K) {}
val x3 = foo<Unresolved.() -> Float> { this.toFloat() }
`, []string{
			"3:CANNOT_INFER_IT_PARAMETER_TYPE", "3:CANNOT_INFER_RECEIVER_PARAMETER_TYPE", "3:UNRESOLVED_REFERENCE",
		}},
		// select's variable is the fun interface to K2, which the lambda
		// isn't (TypeVariablesInWrappedSamCall.kt).
		{"a lambda passed on for a fun interface", `
fun <T> select(a: T, b: T): T = a
fun consumeTicker(ticker: Ticker?) {}
fun interface Ticker {
    fun tick(num: Int)
}
fun main(flag: Boolean) {
    consumeTicker(select(if (flag) null else { num -> num.dec() }, null))
    consumeTicker(select({ num -> }, null))
}
`, []string{
			"8:ARGUMENT_TYPE_MISMATCH", "8:CANNOT_INFER_VALUE_PARAMETER_TYPE",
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
