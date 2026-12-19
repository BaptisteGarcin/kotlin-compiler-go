package check

import (
	"slices"
	"strings"
	"testing"
)

// TestPropInvokeErrorNames checks, as kotlinc 2.5.0 reports them, the
// errors of a property's value of an extension function type read or
// invoked without the receivers it needs, and of a call of conflicting
// properties the code can't see.
func TestPropInvokeErrorNames(t *testing.T) {
	for _, tc := range []struct {
		name, src string
		want      []string
	}{
		// b.foo is the call b.foo() of an implicit A's foo, whose
		// result (b.foo)() invokes (invokeOnVariableWithExtensionFunctionType.kt).
		{"an implicit receiver's property read on another", `
class A {
    val foo: B.() -> Unit get() = {}
    val bar: B.(Int) -> Int get() = { it }
}
class B
fun test(a: A, b: B) {
    with(a) {
        b.foo
        (b.foo)()
        b.bar
        b.foo()
    }
}
`, []string{
			"9:FUNCTION_CALL_EXPECTED",
			"10:FUNCTION_CALL_EXPECTED", "10:UNRESOLVED_REFERENCE",
			"11:FUNCTION_CALL_EXPECTED", "11:NO_VALUE_FOR_PARAMETER",
		}},
		// An extension property without its receiver is invoked all
		// the same, an implicit B its value's receiver: a of a.(foo)()
		// is one argument too many.
		{"an extension property of another receiver invoked", `
class A
class B
val A.foo: B.() -> Unit get() = {}
fun test(a: A, b: B) {
    with(b) {
        a.(foo)()
        (foo)()
        (foo)(a)
    }
}
`, []string{
			"7:TOO_MANY_ARGUMENTS", "7:UNRESOLVED_REFERENCE_WRONG_RECEIVER",
			"8:UNRESOLVED_REFERENCE_WRONG_RECEIVER",
			"9:TOO_MANY_ARGUMENTS", "9:UNRESOLVED_REFERENCE_WRONG_RECEIVER",
		}},
		// Conflicting private properties are no candidates outside
		// (invokeOnRedeclaredProperty.kt).
		{"conflicting private properties", `
object Foo {
    private val x = { 0 }
    private val x = ""
    private val w = { 0 }
}
fun main() {
    Foo.x()
    Foo.w()
    Foo.x
}
`, []string{
			"3:REDECLARATION", "4:REDECLARATION",
			"8:FUNCTION_EXPECTED", "9:INVISIBLE_REFERENCE", "10:NONE_APPLICABLE",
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
