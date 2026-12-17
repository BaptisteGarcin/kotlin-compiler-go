package check

import (
	"strings"
	"testing"

	"github.com/barteo/kotlin-compiler-go/internal/langfeat"
)

// TestGapErrorNames checks code from the diagnostics conformance gaps,
// where kc reported errors kotlinc 2.5.0 doesn't, or under another name,
// or missed one, against kotlinc's errors.
func TestGapErrorNames(t *testing.T) {
	cl := Options{Features: langfeat.Set(0).With(langfeat.CollectionLiterals, true)}
	rich := Options{Features: langfeat.Set(0).With(langfeat.RichErrors, true)}
	for _, tc := range []struct {
		name, src string
		opts      Options
		want      []string
	}{
		// A cast in a collection literal passed to overloads smart casts
		// the arguments after it, as kotlinc's data flow follows the
		// code's order.
		{"cast in a collection literal argument", `
fun <T> foo(s: Set<T>, x: Int) { }
fun <T> foo(s: Sequence<T>, x: String) { }
fun <T> bar(t: T, x: Int) { }
fun <T> bar(t: T, x: String) { }
fun test(x: Any, y: Any) {
    foo([x as String], x)
    bar([y as String], y)
}
`, cl, nil},
		// After an assignment of a value that doesn't fit, a var is the
		// intersection of its type and the value's, as in K2: its
		// members and the built-in operators of either resolve.
		{"var after a mismatched assignment", `
fun f() {
    var x: Int? = 1
    x = "a"
    x.length
    x.inc()
    x..2
    x in 1..2
    x === "1"
}
`, Options{}, []string{"4:ASSIGNMENT_TYPE_MISMATCH", "9:FORBIDDEN_IDENTITY_EQUALS"}},
		// x += 1 of an x known to be null is x = x + 1, null's
		// String?.plus, a String that x: Int? doesn't take.
		{"+= on a var known to be null", `
fun f() {
    var x: Int? = 1
    x = null
    x += 1
    x..2
}
`, Options{}, []string{"5:ASSIGNMENT_TYPE_MISMATCH"}},
		// x.f() of a function value whose receiver type is unresolved
		// is invoked without more errors.
		{"invoke of a function type with an unresolved receiver", `
class Bar
fun zbar(body: Unresolved.() -> Unit) = Bar().body()
`, Options{}, []string{"3:UNRESOLVED_REFERENCE"}},
		// The arguments of a call with no candidate are resolved each
		// without an expected type, as in K2: a lambda's parameter
		// without a type, a reference to a generic function and an
		// unresolved one are reported.
		{"arguments of unresolved calls", `
fun <T> consume(it: T) {}
class C
fun f(c: C) {
    undefined({ x -> }, ::consume, ::nonexistent)
    c.nope({ x -> })
    nope.x.y(::consume)
}
`, Options{}, []string{"5:CANNOT_INFER_PARAMETER_TYPE", "5:CANNOT_INFER_VALUE_PARAMETER_TYPE", "5:UNRESOLVED_REFERENCE", "5:UNRESOLVED_REFERENCE",
			"6:CANNOT_INFER_VALUE_PARAMETER_TYPE", "6:UNRESOLVED_REFERENCE", "7:CANNOT_INFER_PARAMETER_TYPE", "7:UNRESOLVED_REFERENCE"}},
		// A generic call's argument whose K? can't be the type that
		// isn't null its parameter has there: K isn't inferred, and the
		// argument doesn't fit, as K2's error type stays nullable.
		{"uninferred nullable variable in an argument", `
class A<T1, T2>
class V<R> {
    fun foo2(x: A<String?, R & Any>) {}
    fun foo4(x: Array<out R & Any>) {}
}
fun <K> g(): A<String?, K?> = null!!
fun <K> arr(): Array<K?> = null!!
fun <R> f(vp: V<R>) {
    vp.foo2(g())
    vp.foo4(arr())
}
`, Options{}, []string{"10:ARGUMENT_TYPE_MISMATCH", "10:CANNOT_INFER_PARAMETER_TYPE", "11:ARGUMENT_TYPE_MISMATCH", "11:CANNOT_INFER_PARAMETER_TYPE"}},
		// A public declaration's inferred type that is a local class is
		// its first supertype that isn't local, as in K2; a private one,
		// or one of a class in an object expression, keeps it.
		{"local class types approximated in public declarations", `
open class Base
fun <T> run(f: () -> T): T = f()
fun f() = run { class L : Base() { val x = 1 }; L() }
fun g() = f().x
private fun p() = run { class L2 : Base() { val y = 1 }; L2() }
fun q() = p().y
fun r() = object {
    inner class D { fun m() = run { class L3 : Base() { val z = 1 }; L3() } }
    fun s() = D().m().z
}
`, Options{}, []string{"5:UNRESOLVED_REFERENCE"}},
		// The right side of an actual typealias, as K2's
		// FirActualTypeAliasChecker checks it, whether or not an expect
		// class matches it.
		{"actual typealias right sides", `
class A<T : A<T>>
class B<T>
typealias MyNothing = Nothing
typealias Tmp<K> = MutableList<K>
typealias MyNullable = String?
actual typealias C1 = String
actual typealias C2<A> = List<String>
actual typealias C4<D, E> = MutableMap<D, E>
actual typealias C5<F, G> = MutableMap<G, F>
actual typealias C51 = MutableMap<String, String>
actual typealias C53<T> = A<A<T>>
actual typealias C6<H> = MutableList<H>
actual typealias C7<I> = MutableList<out I>
actual typealias C8<J> = MutableList<*>
actual typealias C10<L> = Tmp<L>
actual typealias E01 = Nothing
actual typealias E02 = MyNothing
actual typealias E03 = String?
actual typealias E04 = MyNullable
actual typealias E05 = NonError
actual typealias E06 = Deprecated
actual typealias E07 = Synchronized
`, rich, []string{
			"10:ACTUAL_TYPE_ALIAS_WITH_COMPLEX_SUBSTITUTION",
			"11:ACTUAL_TYPE_ALIAS_WITH_COMPLEX_SUBSTITUTION",
			"12:ACTUAL_TYPE_ALIAS_WITH_COMPLEX_SUBSTITUTION",
			"14:ACTUAL_TYPE_ALIAS_WITH_USE_SITE_VARIANCE",
			"15:ACTUAL_TYPE_ALIAS_WITH_USE_SITE_VARIANCE",
			"16:ACTUAL_TYPE_ALIAS_NOT_TO_CLASS",
			"17:ACTUAL_TYPE_ALIAS_TO_NOTHING",
			"18:ACTUAL_TYPE_ALIAS_NOT_TO_CLASS",
			"19:ACTUAL_TYPE_ALIAS_TO_NULLABLE_TYPE",
			"20:ACTUAL_TYPE_ALIAS_NOT_TO_CLASS",
			"21:ACTUAL_TYPEALIAS_TO_NON_ERROR",
			"22:ACTUAL_TYPEALIAS_TO_SPECIAL_ANNOTATION",
			"22:TYPEALIAS_EXPANDS_TO_COMPILER_REQUIRED_ANNOTATION_ERROR",
			"8:ACTUAL_TYPE_ALIAS_TO_CLASS_WITH_DECLARATION_SITE_VARIANCE",
		}},
		// Not of a compilation that isn't multiplatform, where actual is
		// an error itself.
		{"actual typealias not multiplatform", `
actual typealias E01 = Nothing
`, Options{NotMultiplatform: true}, []string{"2:NOT_A_MULTIPLATFORM_COMPILATION"}},
		// K2's FirClassLiteralChecker: NonError has no class literal.
		{"NonError class literal", `
typealias NE = NonError
fun test() {
    NonError::class
    NE::class
}
`, rich, []string{"4:NON_ERROR_GET_CLASS_CALL", "5:NON_ERROR_GET_CLASS_CALL"}},
		// As kotlinc, a when subject variable may be annotated, and its
		// annotations are resolved; other modifiers are a syntax error.
		{"annotated when subject variable", `
fun foo() = 1
fun test() {
    when (@Suppress("x") val x = foo()) { 1 -> x }
    when (@Unresolved val y = foo()) { 1 -> y }
}
`, Options{}, []string{"5:UNRESOLVED_REFERENCE"}},
		// K2's names of a for loop's errors: the ambiguity of hasNext(),
		// and a variable of another type than the elements.
		{"for loop names", `
class MyList { operator fun iterator(): MyIterator = TODO() }
interface One
interface Two
class MyIterator : One, Two
operator fun One.hasNext(): Boolean = TODO()
operator fun Two.hasNext(): Boolean = TODO()
operator fun Any.next(): Any = TODO()
open class Base
class Derived : Base()
fun test(list: MyList, bases: Array<Base>) {
    for (x in list) {}
    for (d: Derived in bases) {}
}
`, Options{}, []string{"12:HAS_NEXT_FUNCTION_AMBIGUITY", "13:TYPE_MISMATCH"}},
		// A nullable receiver of a value of extension function type.
		{"nullable receiver of an extension function value", `
fun bar(doIt: Int.() -> Int, i: Int?) {
    i.doIt()
    "".doIt()
}
`, Options{}, []string{"3:UNSAFE_IMPLICIT_INVOKE_CALL", "4:UNRESOLVED_REFERENCE_WRONG_RECEIVER"}},
		// Char() is its private constructor's, not Char(code: Int)'s.
		{"Char()", `
fun test() {
    Char()
    Char(65)
}
`, Options{}, []string{"3:INVISIBLE_REFERENCE"}},
		// An override's setter more visible than the visibility it
		// inherits.
		{"override setter visibility", `
abstract class A {
    protected open var p: Int
        get() = 1
        set(value) {}
}
class B : A() {
    override var p: Int
        get() = 2
        internal set(value) {}
}
`, Options{}, []string{"10:CANNOT_CHANGE_ACCESS_PRIVILEGE", "10:SETTER_VISIBILITY_INCONSISTENT_WITH_PROPERTY_VISIBILITY"}},
		// A reference to the one function of its name that doesn't fit
		// the type expected of it: K2 resolves it to that function,
		// and reports the mismatch, except in a call's arguments.
		{"one inapplicable callable reference", `
class One
fun two(x: Int) = Unit
val t1: (String) -> One = ::One
fun r1(): (String) -> Unit { return ::two }
fun a() {
    var f: (String) -> Unit = {}
    f = ::two
    f("")
}
fun take(f: (String) -> Unit) {}
fun b() { take(::two) }
`, Options{}, []string{"12:INAPPLICABLE_CANDIDATE", "4:INITIALIZER_TYPE_MISMATCH", "5:RETURN_TYPE_MISMATCH", "8:ASSIGNMENT_TYPE_MISMATCH"}},
		// ::A of an interface: no constructor to refer to.
		{"reference to an interface's constructor", `
interface A
fun main() {
    val a = ::A
}
`, Options{}, []string{"4:UNRESOLVED_REFERENCE"}},
		// A class's bound's type arguments are checked beside an
		// unresolved bound.
		{"bound violated beside an unresolved bound", `
open class Foo
class Bar<T : Foo>
class Buzz<T> where T : Bar<Int>, T : Nioho
`, Options{}, []string{"4:UNRESOLVED_REFERENCE", "4:UPPER_BOUND_VIOLATED"}},
		// A parameter referred to in its own default value.
		{"reference to a parameter in its default value", `
fun test1(test2: () -> Unit = ::test2) {}
private fun test2() {}
fun test3(test4: () -> Unit = ::test4) {}
`, Options{}, []string{"4:UNSUPPORTED"}},
		// An annotation with a use-site target before the package
		// directive: a file annotation of that target, as K2 reports it.
		{"use-site targets before the package directive", `@get:Deprecated("x")
@param:Deprecated("x")
@field:Deprecated("x")
package p
class A
`, Options{}, []string{
			"1:INAPPLICABLE_TARGET_ON_PROPERTY", "1:WRONG_ANNOTATION_TARGET_WITH_USE_SITE_TARGET",
			"2:INAPPLICABLE_PARAM_TARGET", "2:WRONG_ANNOTATION_TARGET_WITH_USE_SITE_TARGET",
			"3:WRONG_ANNOTATION_TARGET_WITH_USE_SITE_TARGET",
		}},
		// A reference to a builtin type's overloaded operator without an
		// expected type is ambiguous.
		{"builtin overloaded operator reference", `
fun consume(x: Any?) {}
fun a() = consume((Int::plus))
val b = 1::plus
val h: (Int, Int) -> Int = Int::plus
`, Options{}, []string{"3:OVERLOAD_RESOLUTION_AMBIGUITY", "4:OVERLOAD_RESOLUTION_AMBIGUITY"}},
		// An extension property of this whose value has an invoke
		// operator, called in a class's code.
		{"extension property of this, invoked in a class", `
val Bar.foo1 get() = Foo<Int>()
val <C> C.foo2 get() = Foo<C>()
class Foo<K> {
    operator fun invoke(x: Int) {}
    operator fun <T> invoke(body: () -> Unit) {}
}
class Bar {
    val c1 = foo1(1)
    fun f() { foo2(2) }
    val c3 = foo2 {}
}
`, Options{}, []string{"11:CANNOT_INFER_PARAMETER_TYPE"}},
		// (l) += v, only l.plusAssign(v), of a generic function whose
		// receiver l doesn't fit: as the call, its type parameters
		// aren't inferred either.
		{"wrapped plusAssign target of a wrong receiver", `
fun test(l: List<Int>) {
    (l) += 42
}
operator fun <T> Set<T>.plusAssign(x: T) {}
`, Options{Features: langfeat.Set(0).With(langfeat.ForbidParenthesizedLhsInAssignments, true)}, []string{"3:CANNOT_INFER_PARAMETER_TYPE", "3:UNRESOLVED_REFERENCE_WRONG_RECEIVER"}},
		// A class whose only constructor is internal to another module:
		// its candidate's argument errors first, else invisible.
		{"internal constructor of another module", `
val a = UInt()
val b = UInt(1)
`, Options{}, []string{"2:NO_VALUE_FOR_PARAMETER", "3:INVISIBLE_REFERENCE"}},
		// A reference to an enum entry.
		{"reference to an enum entry", `
enum class My { V }
val r = My::V
`, Options{}, []string{"3:UNSUPPORTED"}},
		// A property of an annotation class without a value: a class's
		// member to K2, not an interface's.
		{"annotation class property without a value", `
annotation class A() {
    val bar: Nothing?
    val baz get() = Unit
}
`, Options{}, []string{"3:ANNOTATION_CLASS_MEMBER", "3:MUST_BE_INITIALIZED_OR_BE_ABSTRACT", "4:ANNOTATION_CLASS_MEMBER"}},
		// A function of a class's name that takes the arguments' number
		// but not their types, beside a class none of whose
		// constructors takes their number: the function's mismatch.
		{"function past a constructor the arguments don't map to", `
class A private constructor(x: Boolean, y: Int)
fun A(y: Int) {}
class B(x: Boolean, y: Int)
fun B(y: Int) {}
fun test() {
    A("1")
    B("1")
    B(true, 1)
}
`, Options{}, []string{"7:ARGUMENT_TYPE_MISMATCH", "8:ARGUMENT_TYPE_MISMATCH"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := checkErrorNamesWith(t, tc.src, tc.opts); strings.Join(got, " ") != strings.Join(tc.want, " ") {
				t.Errorf("got  %v\nwant %v", got, tc.want)
			}
		})
	}
}
