package check

import (
	"slices"
	"strings"
	"testing"
)

// TestLambdaForVariableErrorNames checks, as kotlinc 2.5.0 reports them,
// the errors of a lambda passed for a bare type variable whose other
// bounds are no function types: the lambda's own type joins them.
func TestLambdaForVariableErrorNames(t *testing.T) {
	for _, tc := range []struct {
		name, src string
		want      []string
	}{
		// T is Any, which @OnlyInputTypes rejects but an ordinary T
		// takes (onlyInputTypesWithLambda.kt).
		{"a lambda joining a lower bound", `
fun <T> idx2(a: Array<out T>, e: T): Int = 0
fun <T> List<T>.idx3(e: T): Int = 0
fun <T> two(a: T, b: T): T = a
fun test(l: List<Int>) {
    val a: Int = idx2(arrayOf<Int>()) {}
    val c: Int = l.idx3 {}
    val b: Any = two(1) {}
    arrayOf<Int>().indexOf {}
    val s: String = two("") {}
}
`, []string{
			"9:TYPE_INFERENCE_ONLY_INPUT_TYPES_ERROR",
			"10:ARGUMENT_TYPE_MISMATCH",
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
