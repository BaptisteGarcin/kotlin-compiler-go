package check

import (
	"strings"
	"testing"

	"github.com/barteo/kotlin-compiler-go/internal/langfeat"
)

// TestMissingCheckErrorNames checks, as kotlinc 2.5.0 reports them, the
// errors of a call compared with ==, which the other side's type doesn't
// infer, of a collection literal that is the default value of an
// annotation's parameter that isn't an array, of a value assigned to an
// expression that isn't a variable, which is checked against its type,
// of a class's call of an operator imported as its companion's invoke,
// of lambdas made suspend by an expected type over a variable's
// function-typed bound, and of lambdas called without their first
// argument, which an implicit receiver is passed for.
func TestMissingCheckErrorNames(t *testing.T) {
	cl := Options{Features: langfeat.Set(0).With(langfeat.CollectionLiterals, true)}
	annot := Options{Features: langfeat.Set(0).With(langfeat.CollectionLiteralsBasedAnnotationResolution, true)}
	for _, tc := range []struct {
		name, src string
		opts      Options
		want      []string
	}{
		{"a call compared", `
fun test(l: List<Int>, s: Set<String>?) {
    val b = l == listOf()
    val c = l == emptyList()
    val d = s == null
    val e = s == emptySet()
    val f = l == listOf(1)
}
`, Options{}, []string{"3:CANNOT_INFER_PARAMETER_TYPE", "4:CANNOT_INFER_PARAMETER_TYPE", "6:CANNOT_INFER_PARAMETER_TYPE"}},
		{"a call compared with a collection literal", `
fun test(l: List<Int>) {
    val a = [1, 2, 3] == listOf()
    val b = l == listOf()
    val c = [1, 2] == [1]
}
`, cl, []string{"3:CANNOT_INFER_PARAMETER_TYPE", "4:CANNOT_INFER_PARAMETER_TYPE"}},
		{"annotation defaults that aren't arrays", `
import kotlin.reflect.KClass
enum class E { ENTRY }
annotation class A1(val x: Int = [])
annotation class A2(val x: E = [])
annotation class A3(val x: KClass<Int> = [1])
annotation class A4(val x: IntArray = [])
annotation class A5(val x: Array<String> = ["a"])
`, annot, []string{
			"4:ANNOTATION_PARAMETER_DEFAULT_VALUE_MUST_BE_CONSTANT", "4:UNRESOLVED_COLLECTION_LITERAL",
			"5:ANNOTATION_PARAMETER_DEFAULT_VALUE_MUST_BE_CONSTANT", "5:UNRESOLVED_COLLECTION_LITERAL",
			"6:ANNOTATION_PARAMETER_DEFAULT_VALUE_MUST_BE_CONSTANT", "6:UNRESOLVED_COLLECTION_LITERAL",
		}},
		{"annotation literals of elements that aren't arrays", `
annotation class IntAnno(vararg val args: Int)
@Repeatable
annotation class SAnno(vararg val args: Array<String>)
annotation class D1(vararg val args: String = [[]])
annotation class D2(val arg: Array<String> = [[]])
annotation class D3(val arg: Array<String> = [])
@IntAnno([1, 2])
@SAnno([1], ["a"], [])
@SAnno([[]])
@SAnno(*[[[]]])
fun f() = Unit
`, annot, []string{
			"10:ANNOTATION_ARGUMENT_MUST_BE_CONST", "10:NON_CONST_VAL_USED_IN_CONSTANT_EXPRESSION", "10:UNRESOLVED_COLLECTION_LITERAL",
			"11:ANNOTATION_ARGUMENT_MUST_BE_CONST", "11:NON_CONST_VAL_USED_IN_CONSTANT_EXPRESSION", "11:NON_CONST_VAL_USED_IN_CONSTANT_EXPRESSION", "11:UNRESOLVED_COLLECTION_LITERAL",
			"4:INVALID_TYPE_OF_ANNOTATION_MEMBER", "5:UNRESOLVED_COLLECTION_LITERAL", "6:UNRESOLVED_COLLECTION_LITERAL",
			"8:ANNOTATION_ARGUMENT_MUST_BE_CONST", "8:UNRESOLVED_COLLECTION_LITERAL",
			"9:ARGUMENT_TYPE_MISMATCH",
		}},
		{"values assigned to expressions that aren't variables", `
fun foo(): Int = 1
fun test() {
    foo() = 1
    foo().toString() = 1
    run {
        print("")
    } = 1
}
`, Options{}, []string{"4:VARIABLE_EXPECTED", "5:ASSIGNMENT_TYPE_MISMATCH", "5:VARIABLE_EXPECTED", "6:VARIABLE_EXPECTED", "8:ASSIGNMENT_TYPE_MISMATCH"}},
		{"an operator imported as a companion's invoke", `
package p

import p.times as invoke

class B {
    companion object
}

operator fun B.Companion.times(other: B): B = B()

fun test() {
    p.B(B())
    B(B())
}
`, Options{}, []string{"13:OPERATOR_MODIFIER_REQUIRED", "14:OPERATOR_MODIFIER_REQUIRED"}},
		// Lambdas passed for a variable whose declared bound is a function
		// type and whose expected type is that type but suspend: K2
		// analyzes them as suspend, by the expected type, before it fixes
		// the variable, which then violates its bound.
		{"suspend lambdas over a function-typed bound", `
fun <T: (Int) -> Unit> f(x: T) = x
fun <T: (Int) -> Unit, K: T> h(x: T, y: K) = x
fun <T: (Int) -> Unit> g(x: T) = x
fun main() {
    val a: suspend (Int) -> Unit = f { x -> }
    val b: suspend (Int) -> Unit = h({ x -> }, { x -> })
    val c: (Int) -> Unit = g { x -> }
}
`, Options{}, []string{"6:ARGUMENT_TYPE_MISMATCH", "6:UPPER_BOUND_VIOLATED", "7:ARGUMENT_TYPE_MISMATCH", "7:ARGUMENT_TYPE_MISMATCH", "7:UPPER_BOUND_VIOLATED"}},
		// A lambda called where it is written, without its first
		// argument: K2 passes an implicit receiver, the innermost whose
		// type fits, else the innermost, whose mismatch it reports at the
		// declaration, once; not the class's this in a delegation call
		// (diagnostics/instanceAccessBeforeSuperCallErrorOnRed.kt).
		{"an implicit receiver as a called lambda's first argument", `
class Foo(a: Any) {
    constructor(): this({ data: Int -> }())
    constructor(x: Int): this({ data: Foo -> }())
    fun f() { { data: Int -> }() }
    fun g() { { data: Foo -> }() }
    fun h(m: (Foo) -> Unit) { m() }
    fun i() { ({ data: Foo -> })() }
    fun j() { with(1) { { d: Foo -> }() } }
    fun k() {
        with("s") { { d: Int -> }() }
    }
    fun l() { (fun(d: Foo) {})() }
}
fun Int.ext() { { d: Int -> }() }
fun top() { { data: Int -> }() }
`, Options{}, []string{"11:ARGUMENT_TYPE_MISMATCH", "16:NO_VALUE_FOR_PARAMETER", "2:ARGUMENT_TYPE_MISMATCH",
			"3:INSTANCE_ACCESS_BEFORE_SUPER_CALL", "4:INSTANCE_ACCESS_BEFORE_SUPER_CALL", "7:NO_VALUE_FOR_PARAMETER"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := checkErrorNamesWith(t, tc.src, tc.opts); strings.Join(got, " ") != strings.Join(tc.want, " ") {
				t.Errorf("got  %v\nwant %v", got, tc.want)
			}
		})
	}
}
