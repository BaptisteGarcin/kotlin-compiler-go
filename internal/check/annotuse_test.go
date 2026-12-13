package check

import (
	"strings"
	"testing"
)

// TestAnnotationUseErrors checks kotlinc 2.5.0's errors of collection
// literals outside annotations, of annotation classes whose @Target
// arguments don't resolve, and of repeated annotations of a property and
// its accessors, against kotlinc's (each case's comment is its output).
func TestAnnotationUseErrors(t *testing.T) {
	for _, tc := range []struct {
		name, src string
		want      []string
	}{
		{"array literals outside annotations", `
annotation class Ann(val x: IntArray)
annotation class B(val x: IntArray = [1], val a: Ann = Ann([3]))
annotation class N(val a: Ann, val b: Array<String> = ["a"])
@B([1, 2]) fun h() {}
@B(a = Ann([4])) fun g() {}
@N(Ann([1]), ["x", "y"]) fun i() {}
fun f(x: Int) {
    val a: IntArray = intArrayOf()
    val b = [1, 2]
    if (x == 1) [3]
    @B([5]) val c = 1
}
class C {
    val p: IntArray get() = [8]
    companion object { fun t(): Array<Int> { return [1, 2, 3] } }
}
`, []string{
			"10:UNSUPPORTED_ARRAY_LITERAL_OUTSIDE_OF_ANNOTATION_ERROR", "10:UNSUPPORTED_FEATURE",
			"11:UNSUPPORTED_ARRAY_LITERAL_OUTSIDE_OF_ANNOTATION_ERROR", "11:UNSUPPORTED_FEATURE",
			"15:UNSUPPORTED_ARRAY_LITERAL_OUTSIDE_OF_ANNOTATION_ERROR", "15:UNSUPPORTED_FEATURE",
			"16:UNSUPPORTED_ARRAY_LITERAL_OUTSIDE_OF_ANNOTATION_ERROR", "16:UNSUPPORTED_FEATURE",
		}},
		// A file's arrayOf and intArrayOf don't take the place of the
		// standard library's for literals, inside annotations or not.
		{"array literals call the stdlib's factories", `
annotation class Anno(val a: Array<String> = [""], val b: IntArray = [])
@Anno([], []) fun test() {}
fun arrayOf(): Array<Int> = TODO()
fun intArrayOf(): Array<Int> = TODO()
fun local() {
    val a1: IntArray = [1, 2]
    val s1: Array<String> = [""]
}
`, []string{
			"7:UNSUPPORTED_ARRAY_LITERAL_OUTSIDE_OF_ANNOTATION_ERROR", "7:UNSUPPORTED_FEATURE",
			"8:UNSUPPORTED_ARRAY_LITERAL_OUTSIDE_OF_ANNOTATION_ERROR", "8:UNSUPPORTED_FEATURE",
		}},
		// After the error, a literal outside annotations is typed as
		// arrayOf of its elements where kotlinc resolves it without the
		// expected type, an argument or a lambda's result, [] as an
		// Array<Any>; with it otherwise, as a primitive array if its
		// elements fit.
		{"array literals typed outside annotations", `
annotation class Foo(val arr: Array<String>)
fun takeInts(a: IntArray) {}
fun <R> myRun(f: () -> R): R = f()
fun test() {
    Foo(["42"])
    Foo([])
    takeInts([42])
    takeInts(myRun { [42] })
    val a: IntArray = [42]
    val b: IntArray = [1.0]
    takeInts(myRun { val x: IntArray = [42]; x })
}
`, []string{
			"10:UNSUPPORTED_ARRAY_LITERAL_OUTSIDE_OF_ANNOTATION_ERROR", "10:UNSUPPORTED_FEATURE",
			"11:INITIALIZER_TYPE_MISMATCH", "11:UNSUPPORTED_ARRAY_LITERAL_OUTSIDE_OF_ANNOTATION_ERROR", "11:UNSUPPORTED_FEATURE",
			"12:UNSUPPORTED_ARRAY_LITERAL_OUTSIDE_OF_ANNOTATION_ERROR", "12:UNSUPPORTED_FEATURE",
			"6:UNSUPPORTED_ARRAY_LITERAL_OUTSIDE_OF_ANNOTATION_ERROR", "6:UNSUPPORTED_FEATURE",
			"7:ARGUMENT_TYPE_MISMATCH", "7:UNSUPPORTED_ARRAY_LITERAL_OUTSIDE_OF_ANNOTATION_ERROR", "7:UNSUPPORTED_FEATURE",
			"8:ARGUMENT_TYPE_MISMATCH", "8:UNSUPPORTED_ARRAY_LITERAL_OUTSIDE_OF_ANNOTATION_ERROR", "8:UNSUPPORTED_FEATURE",
			"9:ARGUMENT_TYPE_MISMATCH", "9:UNSUPPORTED_ARRAY_LITERAL_OUTSIDE_OF_ANNOTATION_ERROR", "9:UNSUPPORTED_FEATURE",
		}},
		{"targets that don't resolve", `
@Target(AnnotationTarget.EXPRESSION)
@Retention(AnnotationRetention.SOURCE)
annotation class M
@Target((@M AnnotationTarget).FIELD)
annotation class Parenthesized
@Target((kotlin).annotation.AnnotationTarget.FIELD)
annotation class ParenthesizedPackage
@Target((@M kotlin).annotation.AnnotationTarget.FIELD)
annotation class AnnotatedPackage
@Target(AnnotationTarget.CLASS, (@M kotlin).annotation.AnnotationTarget.FIELD)
annotation class ClassOnly
class K {
    @Parenthesized
    @ParenthesizedPackage
    @AnnotatedPackage
    @ClassOnly
    val field = 1
}
`, []string{"11:UNRESOLVED_REFERENCE", "16:WRONG_ANNOTATION_TARGET", "17:WRONG_ANNOTATION_TARGET",
			"7:PARENTHESIZED_PACKAGE_QUALIFIER_ERROR", "9:UNRESOLVED_REFERENCE"}},
		{"repeated annotations of accessors", `
annotation class Ann
@get:Ann
@set:Ann
var p1: Int = 42
    @Ann get
    @Ann set
@get:Ann
val p2: Int = 42
    @get:Ann get
class B(
    @all:Ann
    @setparam:Ann
    var t: Int,
    @get:Ann
    @all:Ann
    val w: Int,
)
@get:Ann
val p3: String
    @Ann get() = "foo"
`, []string{"10:INAPPLICABLE_TARGET_ON_PROPERTY", "12:REPEATED_ANNOTATION", "16:REPEATED_ANNOTATION", "21:REPEATED_ANNOTATION", "3:REPEATED_ANNOTATION", "4:REPEATED_ANNOTATION"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := checkErrorNames(t, tc.src); strings.Join(got, " ") != strings.Join(tc.want, " ") {
				t.Errorf("got  %v\nwant %v", got, tc.want)
			}
		})
	}
}
