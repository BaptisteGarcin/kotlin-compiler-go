package check

import (
	"slices"
	"testing"
)

// TestContextualRefErrorNames checks, against kotlinc 2.5.0's names, the
// errors of callable references to declarations with context parameters
// and of calls of values of context function types, which kc reported
// under other names (contextParameters/callableReference.kt,
// specificity/callableReference.kt and invoke.kt).
func TestContextualRefErrorNames(t *testing.T) {
	for _, tc := range []struct {
		name, src string
		opts      Options
		want      []string
	}{
		// K2 leaves out the candidates whose context arguments aren't
		// found before it matches the expected type: none left is
		// NO_CONTEXT_ARGUMENT of one, NONE_APPLICABLE of several.
		{"candidates without their context arguments", `
class A
class B
context(a: A) val foo2: Int get() = 42
context(b: B) val foo2: Int get() = 42
context(a: A) fun foo4(): Int = 42
context(b: B) fun foo4(): String = "42"
context(s: String) val Int.p3 get() = Unit
fun <T> accept(t: T) {}
fun test() {
    val t21: () -> Int = ::foo2
    val t40 = ::foo4
    val t42: () -> String = ::foo4
    accept<Int.() -> Unit>(Int::p3)
    accept<() -> Unit>(1::p3)
}
`, contextualRefOptions, []string{"11:NONE_APPLICABLE", "12:NONE_APPLICABLE", "13:NONE_APPLICABLE", "14:NO_CONTEXT_ARGUMENT", "15:NO_CONTEXT_ARGUMENT"}},
		// A reference binds its context arguments where it is made, so its
		// type never has context parameters: one candidate left is a
		// mismatch, several are NONE_APPLICABLE. One left of several that
		// doesn't fit a plain function type is a mismatch too.
		{"expected types with context parameters", `
class A
class B
fun foo0() {}
context(a: A) fun foo0() {}
context(a: A) val foo2: Int get() = 42
context(b: B) val foo2: Int get() = 42
context(a: A) fun foo4(): Int = 42
context(b: B) fun foo4(): String = "42"
context(s: String) fun f1() {}
fun <T> accept(t: T) {}
fun <A, R> context(context: A, block: context(A) () -> R): R = block(context)
fun test() {
    val t02: context(A) () -> Unit = ::foo0
    context(A()) {
        val t05: context(A) () -> Unit = ::foo0
        val t26: context(A) () -> Int = ::foo2
        val t47: () -> String = ::foo4
    }
    context("") {
        accept<context(String) () -> Unit>(::f1)
    }
}
`, contextualRefOptions, []string{"14:INITIALIZER_TYPE_MISMATCH", "16:NONE_APPLICABLE", "17:INITIALIZER_TYPE_MISMATCH", "18:INITIALIZER_TYPE_MISMATCH", "21:INAPPLICABLE_CANDIDATE"}},
		// A reference to a property that can't be invoked, whose type the
		// expected function type doesn't return, is the property's
		// mismatch, not the unresolved call of its value.
		{"property whose type doesn't fit", `
val p: Int = 1
fun test() {
    val t: () -> String = ::p
}
`, Options{}, []string{"4:INITIALIZER_TYPE_MISMATCH"}},
		// Local functions none of which has its context arguments give way
		// to those outside.
		{"local function without its context", `
fun foo() {}
fun test() {
    context(s: String)
    fun foo() {}
    ::foo
}
`, Options{}, nil},
		// The arguments of a call of a value of context function type are
		// all its parameters', or those after its contexts.
		{"calls of values of context function types", `
fun qux(
    f1: context(String, Int) () -> Unit,
    f2: context(String, Int) (Boolean) -> Unit,
    f3: context(String, Int) Boolean.() -> Unit,
    f4: context(String, Int) String.() -> Unit,
    x: context(String) Int.() -> Unit,
) {
    with("") {
        f1(1)
        f2(1, true)
        f3(1, true)
        f4(1)
        x(2)
    }
}
`, Options{}, []string{"10:ARGUMENT_TYPE_MISMATCH", "10:NO_VALUE_FOR_PARAMETER", "11:ARGUMENT_TYPE_MISMATCH", "11:ARGUMENT_TYPE_MISMATCH", "11:NO_VALUE_FOR_PARAMETER", "12:UNSUPPORTED_CONTEXTUAL_DECLARATION_CALL", "13:ARGUMENT_TYPE_MISMATCH", "13:NO_CONTEXT_ARGUMENT"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := checkErrorNamesWith(t, tc.src, tc.opts)
			if !slices.Equal(got, tc.want) {
				t.Errorf("errors\n got %q\nwant %q", got, tc.want)
			}
		})
	}
}
