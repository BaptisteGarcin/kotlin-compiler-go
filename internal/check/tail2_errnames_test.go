package check

import (
	"strings"
	"testing"
)

// TestTail2ErrorNames checks code of the diagnostics conformance tests
// where kc found the line of an error of kotlinc 2.5.0 but named it
// otherwise, or missed one K2 reports with it.
func TestTail2ErrorNames(t *testing.T) {
	for _, tc := range []struct {
		name, src string
		want      []string
	}{
		// A function type's invoke names the parameters its type
		// doesn't p1, p2, ..., which a named argument, not allowed, may
		// name, once.
		{"named arguments of a function type's invoke", `
fun f(g: (Int, x: String) -> Unit) {
    g(p1 = 1, x = "")
    g(p1 = 1, p1 = 2)
}
`, []string{"3:NAMED_ARGUMENTS_NOT_ALLOWED", "3:NAMED_ARGUMENTS_NOT_ALLOWED", "4:ARGUMENT_PASSED_TWICE", "4:NAMED_ARGUMENTS_NOT_ALLOWED", "4:NAMED_ARGUMENTS_NOT_ALLOWED", "4:NO_VALUE_FOR_PARAMETER"}},
		// 2.(f)(2) of an f without a receiver: the receiver is passed as
		// invoke's first argument, the 2 is one too many.
		{"receiver passed to a function value without one", `
fun f(g: (Int) -> Int) {
    2.(g)(2)
}
`, []string{"3:NO_RECEIVER_ALLOWED", "3:TOO_MANY_ARGUMENTS"}},
		// An unresolved name indexed, or an operator on the result of a
		// local function called in its own inferred body: as K2, the
		// standard library's extensions of the name take the error
		// type, where without them get and times are unresolved too.
		{"index of an unresolved name", `
fun f(i: Int, j: Int) {
    unknown[i, j]
}
`, []string{"3:UNRESOLVED_REFERENCE"}},
		{"operator on a recursive local call", `
fun f() {
    fun fact(n: Int) = { if (n > 0) { fact(n - 1) * n } else 1 }
}
`, []string{"3:TYPECHECKER_HAS_RUN_INTO_RECURSIVE_PROBLEM"}},
		// compareTo, contains and plusAssign must return Int, Boolean
		// and Unit, which an unresolved type isn't.
		{"operator returning an unresolved type", `
interface E {
    operator fun compareTo(other: Any): Unknown
    operator fun contains(other: Any): Unknown
}
`, []string{"3:INAPPLICABLE_OPERATOR_MODIFIER", "3:UNRESOLVED_REFERENCE", "4:INAPPLICABLE_OPERATOR_MODIFIER", "4:UNRESOLVED_REFERENCE"}},
		// A property of the outer class's function type with the outer
		// class for its receiver, invoked in a nested class.
		{"invoke needing a nested class's outer receiver", `
class Manager {
    class Task(val callback: Manager.() -> Unit) {
        fun run() {
            callback()
        }
    }
}
`, []string{"5:INACCESSIBLE_OUTER_CLASS_RECEIVER"}},
		// x.toString("") of an x known to be null: no toString of
		// Nothing? takes an argument, and the member needs x non-null.
		{"toString with an argument on null", `
fun f(x: Int?) {
    if (x == null) {
        x.toString("")
    }
}
`, []string{"4:NONE_APPLICABLE", "4:UNSAFE_CALL"}},
		// A lambda under !! is the argument of checkNotNull: a
		// parameter it can't infer the type of is an error.
		{"lambda under !!", `
fun f() {
    { x -> x }!!
}
`, []string{"3:CANNOT_INFER_VALUE_PARAMETER_TYPE"}},
		// ++"a": as K2, inc() is resolved on the value, which isn't a
		// variable either.
		{"increment of a literal", `
fun f() {
    ++"a"
}
`, []string{"3:UNRESOLVED_REFERENCE", "3:VARIABLE_EXPECTED"}},
		// A destructured lambda parameter that can't be inferred is K2's
		// implicit it.
		{"destructured lambda parameter", `
fun f() {
    val x = run { (c, d) -> }
}
`, []string{"3:ARGUMENT_TYPE_MISMATCH", "3:CANNOT_INFER_IT_PARAMETER_TYPE", "3:COMPONENT_FUNCTION_AMBIGUITY", "3:COMPONENT_FUNCTION_AMBIGUITY"}},
		// A function type supertype is kept with an unresolved part, and
		// one that is called too: its invoke is to be implemented.
		{"function type supertypes", `
class A : () -> Unit()
class C : (Int) -> Unknown
class D : (Int) -> Unknown()
`, []string{"2:ABSTRACT_MEMBER_NOT_IMPLEMENTED", "2:NO_CONSTRUCTOR", "3:ABSTRACT_MEMBER_NOT_IMPLEMENTED", "3:UNRESOLVED_REFERENCE", "4:ABSTRACT_MEMBER_NOT_IMPLEMENTED", "4:NO_CONSTRUCTOR", "4:UNRESOLVED_REFERENCE"}},
		// A built-in type's name is its companion object, which isn't
		// a variable: Char = 1 assigns an Int to a Char.Companion, and
		// Int += 1 and Int++ call operators it doesn't have.
		{"assignment to a built-in type's companion", `
typealias S = String
fun f() {
    Char = 1
    S = 2
    Int += 1
    Int++
}
`, []string{"4:ASSIGNMENT_TYPE_MISMATCH", "4:VARIABLE_EXPECTED", "5:ASSIGNMENT_TYPE_MISMATCH", "5:VARIABLE_EXPECTED", "6:UNRESOLVED_REFERENCE", "7:UNRESOLVED_REFERENCE", "7:VARIABLE_EXPECTED"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := checkErrorNames(t, tc.src); strings.Join(got, " ") != strings.Join(tc.want, " ") {
				t.Errorf("got  %v\nwant %v", got, tc.want)
			}
		})
	}
}
