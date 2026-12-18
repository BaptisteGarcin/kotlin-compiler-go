package check

import (
	"slices"
	"strings"
	"testing"

	"github.com/barteo/kotlin-compiler-go/internal/langfeat"
)

// TestErrorLambdaUninferredNames checks, as kotlinc 2.5.0 reports them,
// the errors of a generic call that a lambda whose result is of the error
// type is passed to for a parameter of a type parameter's type: K2's
// lambda of an unknown return type, which leaves the type parameter
// uninferred, as id { [] } without a listOf (kt85842NoStdlib.kt).
func TestErrorLambdaUninferredNames(t *testing.T) {
	for _, tc := range []struct {
		name, src string
		want      []string
	}{
		{"a lambda passed for a type parameter", `
fun <T> id(t: T): T = t
fun test() {
    id { undefined() }
    id { undefinedName }
    id { 1; undefined() }
    id { x: Int -> undefined() }
    id(fun() = undefined())
}
`, []string{
			"4:CANNOT_INFER_PARAMETER_TYPE", "4:UNRESOLVED_REFERENCE",
			"5:CANNOT_INFER_PARAMETER_TYPE", "5:UNRESOLVED_REFERENCE",
			"6:CANNOT_INFER_PARAMETER_TYPE", "6:UNRESOLVED_REFERENCE",
			"7:CANNOT_INFER_PARAMETER_TYPE", "7:UNRESOLVED_REFERENCE",
			"8:CANNOT_INFER_PARAMETER_TYPE", "8:UNRESOLVED_REFERENCE",
		}},
		{"nested calls and a second type parameter", `
fun <T> id(t: T): T = t
fun <A, B> pair(a: A, b: B): A = a
fun test() {
    id(id { undefined() })
    pair({ undefined() }, 1)
    id({ undefined() }).toString()
}
`, []string{
			"5:CANNOT_INFER_PARAMETER_TYPE", "5:CANNOT_INFER_PARAMETER_TYPE", "5:UNRESOLVED_REFERENCE",
			"6:CANNOT_INFER_PARAMETER_TYPE", "6:UNRESOLVED_REFERENCE",
			"7:CANNOT_INFER_PARAMETER_TYPE", "7:UNRESOLVED_REFERENCE",
		}},
		// An expected type makes the lambda its mismatch; a lambda stored
		// first, or whose result is another statement's, infers the
		// variable; and a type parameter that is the lambda's result is
		// uninferred as before.
		{"what infers the type parameter", `
fun <T> id(t: T): T = t
fun <T> run2(f: () -> T): T = f()
fun test() {
    val x: String = id { undefined() }
    val f = { undefined() }
    id(f)
    id { undefined(); 1 }
    run2 { undefined() }
    run2<String> { undefined() }
}
`, []string{
			"5:ARGUMENT_TYPE_MISMATCH", "5:UNRESOLVED_REFERENCE",
			"6:UNRESOLVED_REFERENCE",
			"8:UNRESOLVED_REFERENCE",
			"9:CANNOT_INFER_PARAMETER_TYPE", "9:UNRESOLVED_REFERENCE",
			"10:UNRESOLVED_REFERENCE",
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

// TestLegacyFunctionElementNames checks, as kotlinc 2.5.0 reports them
// without CollectionLiterals, the errors of a lambda, an anonymous
// function or a callable reference that is an element of an annotation's
// array literal of another type, typed as by arrayOf: spread into a
// vararg it is its own mismatch and not reported as not constant, in an
// array the array's type is the mismatch, and passed for the vararg itself
// it is not constant too (kt81777/inAnnotations.disabled.kt,
// invalidTargetCrashesCompiler.kt); and of an anonymous function passed
// for a type parameter that the expected type makes a function type, whose
// result isn't the declared one (kt81777/inAnnotationDefaults.disabled.kt).
func TestLegacyFunctionElementNames(t *testing.T) {
	for _, tc := range []struct {
		name, src string
		want      []string
	}{
		{"elements of an annotation's array", `
annotation class AnnoString(val args: Array<String>)
@Repeatable annotation class AnnoInt(vararg val args: Int)
@Repeatable annotation class AnnoStrings(val args: Array<String>)
fun skip() {}
fun <T> consume(it: T) {}
fun const42() = 42
@AnnoInt(*[fun() {}])
@AnnoInt(*[::const42])
@AnnoInt(*[::consume])
@AnnoInt({})
fun a() = Unit
@AnnoString([::skip])
@AnnoStrings([fun() = 42])
@AnnoStrings([{}])
fun b() = Unit
`, []string{
			"8:ARGUMENT_TYPE_MISMATCH",
			"9:ARGUMENT_TYPE_MISMATCH",
			"10:ARGUMENT_TYPE_MISMATCH", "10:CANNOT_INFER_PARAMETER_TYPE",
			"11:ANNOTATION_ARGUMENT_MUST_BE_CONST", "11:ARGUMENT_TYPE_MISMATCH",
			"13:ARGUMENT_TYPE_MISMATCH",
			"14:ANNOTATION_ARGUMENT_MUST_BE_CONST", "14:ARGUMENT_TYPE_MISMATCH", "14:NON_CONST_VAL_USED_IN_CONSTANT_EXPRESSION",
			"15:ANNOTATION_ARGUMENT_MUST_BE_CONST", "15:ARGUMENT_TYPE_MISMATCH", "15:NON_CONST_VAL_USED_IN_CONSTANT_EXPRESSION",
		}},
		{"an anonymous function for a type parameter", `
fun test() {
    val a: Array<() -> Int> = arrayOf(fun() {})
    val b: Array<() -> Int> = arrayOf(fun(): String = "")
    val c: Array<() -> Int> = arrayOf(fun() { return 42 })
    val d: Array<() -> Unit> = arrayOf(fun() {})
    val e: Array<() -> Any> = arrayOf(fun() {})
    val f: Array<() -> Int> = arrayOf(fun() = 42)
}
`, []string{
			"3:ARGUMENT_TYPE_MISMATCH",
			"4:ARGUMENT_TYPE_MISMATCH",
			"5:ARGUMENT_TYPE_MISMATCH", "5:RETURN_TYPE_MISMATCH",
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

// TestCLBasedAnnotationResolutionNames checks, as kotlinc 2.5.0 reports
// them with CollectionLiteralsBasedAnnotationResolution and without
// CollectionLiterals, the errors of collection literals outside
// annotations: resolved as with CollectionLiterals, each an unsupported
// feature (clBasedAnnotationResolveEnabled.kt).
func TestCLBasedAnnotationResolutionNames(t *testing.T) {
	opts := Options{Features: langfeat.Set(0).With(langfeat.CollectionLiteralsBasedAnnotationResolution, true)}
	src := `
annotation class Anno(val arr: Array<String> = ["!"])
class NonAnno(itr: Iterable<String> = ["1", "2", "3"])
@Anno([])
fun test(): String {
    val set: Set<Int> = [42]
    val a: List<Int> = [1]
    val b = [1, 2]
    val c: IntArray = [1]
    val e: String = []
    return ['a', 'b', 'c']
}
`
	want := []string{
		"3:UNSUPPORTED_FEATURE",
		"6:UNSUPPORTED_FEATURE",
		"7:UNSUPPORTED_FEATURE",
		"8:UNSUPPORTED_FEATURE",
		"9:UNSUPPORTED_FEATURE",
		"10:UNRESOLVED_COLLECTION_LITERAL", "10:UNSUPPORTED_FEATURE",
		"11:UNRESOLVED_COLLECTION_LITERAL", "11:UNSUPPORTED_FEATURE",
	}
	want = slices.Sorted(slices.Values(want))
	if got := checkErrorNamesWith(t, src, opts); strings.Join(got, " ") != strings.Join(want, " ") {
		t.Errorf("got %v, want %v", got, want)
	}
}

// TestAnnotationLiteralShapesNames checks, as kotlinc 2.5.0 reports them,
// an annotation parameter's default value with a this, which is never
// constant (defaultValuesWithConstantsInAnnotation.kt), and the literals
// inside an annotation's literal that doesn't resolve, collection
// literals of no expected type: [] an uninferred listOf
// (inVarargsInAnnotations.kt).
func TestAnnotationLiteralShapesNames(t *testing.T) {
	for _, tc := range []struct {
		name string
		opts Options
		src  string
		want []string
	}{
		{"this in a default value", Options{}, `
annotation class Baz(
    val c: IntArray = [this],
    val d: Int = this,
    val e: IntArray = [1, this],
    val g: String = this.toString(),
)
`, []string{
			"3:ANNOTATION_PARAMETER_DEFAULT_VALUE_MUST_BE_CONSTANT", "3:INSTANCE_ACCESS_BEFORE_SUPER_CALL",
			"4:ANNOTATION_PARAMETER_DEFAULT_VALUE_MUST_BE_CONSTANT", "4:INSTANCE_ACCESS_BEFORE_SUPER_CALL",
			"5:ANNOTATION_PARAMETER_DEFAULT_VALUE_MUST_BE_CONSTANT", "5:INSTANCE_ACCESS_BEFORE_SUPER_CALL",
			"6:ANNOTATION_PARAMETER_DEFAULT_VALUE_MUST_BE_CONSTANT", "6:INSTANCE_ACCESS_BEFORE_SUPER_CALL",
		}},
		{"literals in an unresolved literal", Options{Features: langfeat.Set(0).With(langfeat.CollectionLiterals, true)}, `
annotation class StringAnno(vararg val args: String)
@StringAnno(*[[[]]])
fun a() = Unit
@StringAnno(*[[[1]]])
fun b() = Unit
@StringAnno(*[[[[]]]])
fun d() = Unit
`, []string{
			"3:ANNOTATION_ARGUMENT_MUST_BE_CONST", "3:CANNOT_INFER_PARAMETER_TYPE", "3:NON_CONST_VAL_USED_IN_CONSTANT_EXPRESSION", "3:UNRESOLVED_COLLECTION_LITERAL",
			"5:ANNOTATION_ARGUMENT_MUST_BE_CONST", "5:NON_CONST_VAL_USED_IN_CONSTANT_EXPRESSION", "5:UNRESOLVED_COLLECTION_LITERAL",
			"7:ANNOTATION_ARGUMENT_MUST_BE_CONST", "7:CANNOT_INFER_PARAMETER_TYPE", "7:CANNOT_INFER_PARAMETER_TYPE", "7:NON_CONST_VAL_USED_IN_CONSTANT_EXPRESSION", "7:UNRESOLVED_COLLECTION_LITERAL",
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			want := slices.Sorted(slices.Values(tc.want))
			if got := checkErrorNamesWith(t, tc.src, tc.opts); strings.Join(got, " ") != strings.Join(want, " ") {
				t.Errorf("got %v, want %v", got, want)
			}
		})
	}
}

// TestCLDeclaredBoundNames checks, as kotlinc 2.5.0 reports them, the
// errors of a collection literal passed for a type parameter whose
// declared bound is of a class with an operator of: kotlinc resolves the
// literal with its type a subtype of the parameter, so the bound's
// element type is its elements', and they are the errors, not the call
// (testsWithId.kt, declaredUpperBounds.kt).
func TestCLDeclaredBoundNames(t *testing.T) {
	opts := Options{Features: langfeat.Set(0).With(langfeat.CollectionLiterals, true)}
	src := `
open class MyList<T> {
    companion object {
        operator fun <T> of(vararg t: T): MyList<T> = MyList()
    }
}
interface X
interface MyListOutA<out A> {
    companion object {
        operator fun <A> of(vararg t: A): MyListOutA<A> = object : MyListOutA<A> { }
    }
}
fun <Z : MyList<String>> fullyRestrictedId(z: Z): Z = z
fun <T: MyListOutA<X>> idOutA(t: T): T = t
fun test(x: X) {
    fullyRestrictedId([null])
    fullyRestrictedId([42])
    fullyRestrictedId(["a", null])
    idOutA([42])
    idOutA([42, null])
    val a: MyList<String> = fullyRestrictedId([null])
    fullyRestrictedId([])
    fullyRestrictedId(["a"])
    idOutA([x])
}
`
	want := slices.Sorted(slices.Values([]string{
		"16:NULL_FOR_NONNULL_TYPE",
		"17:ARGUMENT_TYPE_MISMATCH",
		"18:NULL_FOR_NONNULL_TYPE",
		"19:ARGUMENT_TYPE_MISMATCH",
		"20:ARGUMENT_TYPE_MISMATCH", "20:NULL_FOR_NONNULL_TYPE",
		"21:NULL_FOR_NONNULL_TYPE",
	}))
	if got := checkErrorNamesWith(t, src, opts); strings.Join(got, " ") != strings.Join(want, " ") {
		t.Errorf("got %v, want %v", got, want)
	}
}

// TestCLAmbiguousBeforeLambdaNames checks, as kotlinc 2.5.0 reports them,
// a collection literal whose variable's bounds give several classes and
// a lambda's parameter type is: it is ambiguous before the lambda fixes
// the variable (nestedCallWithCLMustResolveFully.kt).
func TestCLAmbiguousBeforeLambdaNames(t *testing.T) {
	opts := Options{Features: langfeat.Set(0).With(langfeat.CollectionLiterals, true)}
	src := `
fun <T : Set<*>, R> dubRun(x: T, y: T, b: (T) -> R): R = TODO()
fun foo(x: Int) {}
fun foo(x: String) {}
fun bar(x: Int) {}
fun main() {
    dubRun([1, 2, 3], mutableSetOf(4, 5, 6)) { 42 }
    foo(dubRun([1, 2, 3], mutableSetOf(4, 5, 6)) { 42 })
    bar(dubRun([1, 2, 3], mutableSetOf(4, 5, 6)) { 42 })
    bar(dubRun([1, 2, 3], setOf(4, 5, 6)) { 42 })
}
`
	want := []string{
		"7:AMBIGUOUS_COLLECTION_LITERAL",
		"8:AMBIGUOUS_COLLECTION_LITERAL", "8:OVERLOAD_RESOLUTION_AMBIGUITY",
		"9:AMBIGUOUS_COLLECTION_LITERAL",
	}
	if got := checkErrorNamesWith(t, src, opts); strings.Join(got, " ") != strings.Join(want, " ") {
		t.Errorf("got %v, want %v", got, want)
	}
}

// TestCLRefElementNames checks, as kotlinc 2.5.0 reports them, a callable
// reference that is an element of a collection literal whose element
// type isn't a function: the reference's INAPPLICABLE_CANDIDATE
// (collectionLiteralsWithNestedExpressionsInside.kt).
func TestCLRefElementNames(t *testing.T) {
	opts := Options{Features: langfeat.Set(0).With(langfeat.CollectionLiterals, true)}
	src := `
class MyList<T> {
    companion object {
        operator fun <T> of(vararg t: T): MyList<T> = MyList()
    }
}
fun String.twice() = this + this
fun takeMyList(l: MyList<String>) {}
fun takeList(l: List<String>) {}
fun test() {
    takeMyList([""::twice])
    takeMyList([String::twice])
    takeList([String::twice])
    val x: MyList<String> = [String::twice]
}
`
	want := []string{"11:INAPPLICABLE_CANDIDATE", "12:INAPPLICABLE_CANDIDATE", "13:INAPPLICABLE_CANDIDATE", "14:INAPPLICABLE_CANDIDATE"}
	if got := checkErrorNamesWith(t, src, opts); strings.Join(got, " ") != strings.Join(want, " ") {
		t.Errorf("got %v, want %v", got, want)
	}
}

// TestCLSamLambdaElementNames checks, as kotlinc 2.5.0 reports them, a
// lambda that is an element of a generic operator of's collection literal
// for a fun interface whose method's result it doesn't return: the
// lambda's RETURN_TYPE_MISMATCH (samType.kt).
func TestCLSamLambdaElementNames(t *testing.T) {
	opts := Options{Features: langfeat.Set(0).With(langfeat.CollectionLiterals, true)}
	src := `
fun interface MyGenericSam<T> {
    fun foo(): T?
    companion object {
        operator fun <T> of(vararg subtasks: MyGenericSam<T>): MyGenericSam<T> = MyGenericSam { null }
    }
}
fun <K> takeGenericSam(sam: MyGenericSam<K>) { }
fun test() {
    takeGenericSam<Int>([{ 42L }])
    val x: MyGenericSam<Int> = [{ 42L }]
    takeGenericSam<Int>([{ 42 }, { 42L }])
    takeGenericSam<Int>([{ 42 }, MyGenericSam<String> { "" }])
    takeGenericSam<Int>([{ 42 }, 1])
    takeGenericSam<Int>([{ 42 }, { null }])
}
`
	want := []string{
		"10:RETURN_TYPE_MISMATCH",
		"11:RETURN_TYPE_MISMATCH",
		"12:RETURN_TYPE_MISMATCH",
		"13:ARGUMENT_TYPE_MISMATCH",
		"14:ARGUMENT_TYPE_MISMATCH",
	}
	if got := checkErrorNamesWith(t, src, opts); strings.Join(got, " ") != strings.Join(want, " ") {
		t.Errorf("got %v, want %v", got, want)
	}
}

// TestCLNoCandidateNames checks, as kotlinc 2.5.0 reports them, the
// collection literals of a call that no candidate takes, or several: each
// resolves as without an expected type, to listOf, not as unresolved
// (overloadsByDifferentCollections.kt, nestedInCollectionLiteral.kt).
func TestCLNoCandidateNames(t *testing.T) {
	opts := Options{Features: langfeat.Set(0).With(langfeat.CollectionLiterals, true)}
	src := `
class MyList<T> {
    companion object {
        operator fun <T1> of(vararg vals: T1): MyList<T1> = MyList<T1>()
    }
}
class OtherList<K> {
    companion object {
        operator fun <K1> of(vararg vals: K1): OtherList<K1> = OtherList<K1>()
    }
}
fun acceptList(l: MyList<String>) = Unit
fun acceptList(l: OtherList<String>) = Unit
fun test() {
    acceptList([1, 2, 3])
    acceptList(["1", "2", "3"])
    acceptList([])
    acceptList([1, undefinedX])
    acceptList([undefinedX])
    acceptList([{ 1 }])
}
`
	want := slices.Sorted(slices.Values([]string{
		"15:NONE_APPLICABLE",
		"16:OVERLOAD_RESOLUTION_AMBIGUITY",
		"17:CANNOT_INFER_PARAMETER_TYPE", "17:OVERLOAD_RESOLUTION_AMBIGUITY",
		"18:NONE_APPLICABLE", "18:UNRESOLVED_REFERENCE",
		"19:CANNOT_INFER_PARAMETER_TYPE", "19:NONE_APPLICABLE", "19:UNRESOLVED_REFERENCE",
		"20:NONE_APPLICABLE",
	}))
	if got := checkErrorNamesWith(t, src, opts); strings.Join(got, " ") != strings.Join(want, " ") {
		t.Errorf("got %v, want %v", got, want)
	}
}
