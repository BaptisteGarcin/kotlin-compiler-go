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
		// A contract's statements that aren't effects are code K2
		// resolves: their errors are reported with the contract's.
		{"contract statements that aren't effects", `
import kotlin.contracts.*
@OptIn(ExperimentalContracts::class)
fun test(x: Any) {
    contract {
        callsInPlace()
        true.holdsIn()
    }
}
@OptIn(ExperimentalContracts::class)
fun foo(boolean: Boolean) {
    contract {
        (returns() implies (boolean)) implies (!boolean)
    }
}
`, Options{}, []string{"13:ERROR_IN_CONTRACT_DESCRIPTION", "13:OPT_IN_USAGE_ERROR", "13:UNRESOLVED_REFERENCE_WRONG_RECEIVER",
			"6:CANNOT_INFER_PARAMETER_TYPE", "6:ERROR_IN_CONTRACT_DESCRIPTION", "6:NO_VALUE_FOR_PARAMETER",
			"7:CANNOT_INFER_PARAMETER_TYPE", "7:ERROR_IN_CONTRACT_DESCRIPTION", "7:NO_VALUE_FOR_PARAMETER", "7:OPT_IN_USAGE_ERROR"}},
		// An implicit receiver's member extension is a candidate of a
		// call on an explicit receiver it doesn't take.
		{"member extension on a receiver it doesn't take", `
class B { fun String.ext() {} }
interface E
fun B.f(e: E) { 1.ext(); e.ext() }
fun g(b: B) { b.run { 1.ext() } }
`, Options{}, []string{"4:UNRESOLVED_REFERENCE_WRONG_RECEIVER", "4:UNRESOLVED_REFERENCE_WRONG_RECEIVER", "5:UNRESOLVED_REFERENCE_WRONG_RECEIVER"}},
		// A callable reference passed for a parameter of a type that
		// doesn't take it is its candidate's inapplicability, in a
		// generic call as in one that isn't.
		{"reference for a parameter of a type it isn't", `
abstract class SubFunction : kotlin.Function0<Unit>
fun takeIt(f: SubFunction) {}
fun <T> takeG(x: T, f: SubFunction) {}
fun <T> takeF(x: T, f: () -> String) {}
fun cr() {}
fun test() {
    takeIt(::cr)
    takeG(1, ::cr)
    takeF(1, ::cr)
}
`, Options{}, []string{"10:INAPPLICABLE_CANDIDATE", "8:INAPPLICABLE_CANDIDATE", "9:INAPPLICABLE_CANDIDATE"}},
		// A reference passed to a call, of a function or property whose
		// type is being inferred, is its candidate's inapplicability;
		// elsewhere, the recursion.
		{"reference argument to a declaration being inferred", `
fun g() = run { ::g }
fun h(x: Int) = listOf(1).map(::h)
val a = listOf(1).map(::b)
fun b(x: Int) = a.size + x
`, Options{}, []string{"2:TYPECHECKER_HAS_RUN_INTO_RECURSIVE_PROBLEM", "3:CANNOT_INFER_PARAMETER_TYPE", "3:INAPPLICABLE_CANDIDATE",
			"4:CANNOT_INFER_PARAMETER_TYPE", "4:INAPPLICABLE_CANDIDATE", "5:TYPECHECKER_HAS_RUN_INTO_RECURSIVE_PROBLEM", "5:UNRESOLVED_REFERENCE"}},
		// null and Unit join as Unit?, also as a function type's result:
		// a lambda { } passed with a () -> Nothing? is a () -> Unit?,
		// which @OnlyInputTypes's T of indexOf can't be
		// (onlyInputTypesWithLambda.kt).
		{"join of Nothing? and Unit", `
fun <T> sel(a: T, b: T): T = a
interface F<out R>
fun test(x: () -> Nothing?, u: F<Nothing?>, v: F<Unit>) {
    val a: Unit? = sel(null, Unit)
    val b: F<Unit?> = sel(u, v)
    val c = sel(x, { })
    val d = sel(null as (() -> Nothing?)?, { })
    arrayOf<() -> Nothing>().indexOf { }
    arrayOf<() -> Nothing?>().indexOf { }
    val e: Int = c
}
`, Options{}, []string{"10:TYPE_INFERENCE_ONLY_INPUT_TYPES_ERROR", "11:INITIALIZER_TYPE_MISMATCH"}},
		// A name that context-sensitive resolution finds for a member
		// get it doesn't fit resolves for the extension get too, by its
		// K's bound: the @OnlyInputTypes K of Map's is then Any
		// (notNullAssertion.kt).
		{"context-sensitive name of a member that doesn't fit, for the extension", `
open class MyClass {
    companion object {
        val myClassProp: MyClass = MyClass()
        val stringProp: String = ""
    }
}
fun t(map: Map<MyClass, Int>): Int? {
    map.get(myClassProp)
    map.get(stringProp)
    return map[stringProp]
}
`, Options{Features: langfeat.Set(0).With(langfeat.ContextSensitiveResolutionUsingExpectedType, true)},
			[]string{"10:TYPE_INFERENCE_ONLY_INPUT_TYPES_ERROR", "11:TYPE_INFERENCE_ONLY_INPUT_TYPES_ERROR"}},
		// Of overloads chosen by a lambda's result, the one not marked
		// that it falls back to doesn't analyze the lambda that the
		// lambda returns again: K2 can't infer its parameter, nor the
		// variable its receiver has (subAtomAlreadyInitialized2.kt).
		// Where the candidate expects another type of it, as flatMap's
		// Iterable<R>, it is the mismatch (subAtomAlreadyInitialized.kt).
		{"lambda that an overload's lambda returns analyzed already", `
@OptIn(kotlin.experimental.ExperimentalTypeInference::class)
@OverloadResolutionByLambdaReturnType
fun <T, R> Iterable<T>.foo(transform: (T) -> Iterable<R>): List<R> = listOf()
fun <T, R> Iterable<T>.foo(transform: (T) -> (MutableList<R>.() -> Unit)): List<R> = listOf()
fun testIt(l: List<Int>) {
    l.foo {
        it -> {
            add(it)
        }
    }
    l.flatMap {
        f -> {}
    }
}
`, Options{}, []string{"12:CANNOT_INFER_PARAMETER_TYPE", "13:RETURN_TYPE_MISMATCH", "7:CANNOT_INFER_PARAMETER_TYPE", "8:CANNOT_INFER_IT_PARAMETER_TYPE", "9:UNRESOLVED_REFERENCE"}},
		// A call that a builder's smart-cast value, an X & B, fixes to
		// the intersection is uninferred with the builder's X, as K2
		// infers it with the builder's (intersectionExpectedTypes.kt).
		{"call fixed to an intersection with a builder's variable", `
interface B
fun <T> two(x: T, y: T) {}
fun <T> one(x: T) {}
class Box<U> { fun put(x: U) {}; fun get(): U = null!! }
fun <X> buildBox(block: Box<X>.() -> Unit): X = null!!
fun f() {
    buildBox {
        val x = get()
        x as B
        two(unres, x)
    }
    buildBox {
        val x = get()
        x as B
        one(x)
    }
    val n: Int = buildBox {
        val x = get()
        x as B
        one(x)
        put(1)
    }
}
`, Options{}, []string{"11:CANNOT_INFER_PARAMETER_TYPE", "11:UNRESOLVED_REFERENCE", "13:CANNOT_INFER_PARAMETER_TYPE", "16:CANNOT_INFER_PARAMETER_TYPE", "8:CANNOT_INFER_PARAMETER_TYPE"}},
		// The capture of an argument's call's in K, below the out X that
		// the stubs' common supertype makes the outer call's variable, is
		// K2's contradiction of the outer call, TYPE_MISMATCH, with K
		// inferred as X (cstWithTypeContainingNonFixedVariable.kt).
		{"in-projected argument call's variable below a common supertype", `
fun <T> select(x: T, y: T): T = x
open class Inv<K>
class SubInv<V> : Inv<V>()
fun <K> createInvIn(): Inv<in K> = TODO()
fun <K> createInvOut(): Inv<out K> = TODO()
fun f() {
    val c1 = select(SubInv<Number>(), createInvOut())
    val c3 = select(SubInv<Number>(), createInvIn())
}
`, Options{}, []string{"9:TYPE_MISMATCH"}},
		// A typealias constructor whose expansion's projected argument
		// is the bound of another type parameter is K2's inapplicable
		// substituted constructor, whose variables aren't inferred
		// (typealias/typeAliasConstructorCrazyProjections.kt); one
		// within the bound only the projection's error.
		{"typealias constructor out of a captured bound", `
class Bound<X, Y : X>(val x: X, val y: Y)
typealias BOutIn<T> = Bound<out List<T>, in T>
typealias BOut<T> = Bound<out List<T>, List<T>>
typealias BIn<T> = Bound<in List<T>, List<T>>
fun <T> lst(): List<T> = null!!
val t1 = BOutIn(lst(), null!!)
val t2 = BOut(lst<Int>(), lst<Int>())
val t3 = BIn(lst<Int>(), lst<Int>())
`, Options{}, []string{"7:CANNOT_INFER_PARAMETER_TYPE", "7:CANNOT_INFER_PARAMETER_TYPE", "7:CONSTRUCTOR_OR_SUPERTYPE_ON_TYPEALIAS_WITH_TYPE_PROJECTION_ERROR", "7:INAPPLICABLE_CANDIDATE",
			"8:CANNOT_INFER_PARAMETER_TYPE", "8:CONSTRUCTOR_OR_SUPERTYPE_ON_TYPEALIAS_WITH_TYPE_PROJECTION_ERROR", "8:INAPPLICABLE_CANDIDATE",
			"9:CONSTRUCTOR_OR_SUPERTYPE_ON_TYPEALIAS_WITH_TYPE_PROJECTION_ERROR"}},
		// A member of a property whose inference is in progress, read
		// through an implicit receiver, is unresolved, as K2 finds no
		// member of the recursion's error type (regressions/Jet81.kt).
		{"member of a property being inferred", `
class T {
    private val a = object {
        init { b }
    }
    val b = a.x
}
`, Options{}, []string{"4:TYPECHECKER_HAS_RUN_INTO_RECURSIVE_PROBLEM", "4:UNINITIALIZED_VARIABLE", "6:TYPECHECKER_HAS_RUN_INTO_RECURSIVE_PROBLEM", "6:UNRESOLVED_REFERENCE"}},
		// A single value for a vararg named in an annotation is one
		// mismatch, and in a nested annotation, a call's error.
		{"single value for a named vararg", `
annotation class Ann(vararg val xs: String)
annotation class Outer(val a: Ann)
@Ann(xs = 123) fun a() {}
@Outer(Ann(xs = 123)) fun d() {}
@Deprecated("", ReplaceWith("newFun()", imports = "a")) fun f() {}
`, Options{}, []string{"4:ARGUMENT_TYPE_MISMATCH", "4:ASSIGNING_SINGLE_ELEMENT_TO_VARARG_IN_NAMED_FORM_ANNOTATION_ERROR",
			"5:ARGUMENT_TYPE_MISMATCH", "5:ASSIGNING_SINGLE_ELEMENT_TO_VARARG_IN_NAMED_FORM_FUNCTION_ERROR",
			"6:ARGUMENT_TYPE_MISMATCH", "6:ASSIGNING_SINGLE_ELEMENT_TO_VARARG_IN_NAMED_FORM_FUNCTION_ERROR"}},
		// x op= v and x++ of a property whose setter an out projection
		// removes are x = x op v, an assignment it forbids, where what x
		// reads has the operator; otherwise the operator isn't found.
		{"compound assignment through an out projection", `
interface Tr<T> { var v: T }
fun t1(t: Tr<out String>) { t.v += null!! }
fun t2(t: Tr<out Int>) { t.v -= 1L }
fun t3(t: Tr<out Any>) { t.v += 1 }
fun t4(t: Tr<out Int>) { t.v++ }
fun t5(t: Tr<out Int?>) { t.v++ }
`, Options{}, []string{"3:SETTER_PROJECTED_OUT", "4:SETTER_PROJECTED_OUT", "5:NONE_APPLICABLE", "6:SETTER_PROJECTED_OUT",
			"7:SETTER_PROJECTED_OUT", "7:UNSAFE_CALL"}},
		// A value of a type parameter, which may be null, invoked by an
		// invoke extension of a nullable receiver: its type argument
		// isn't reified, at the value.
		{"implicit invoke of a type parameter's value", `
inline operator fun <reified T> T.invoke(): T = this
class H { val p: Int = 1 }
inline operator fun <reified T> Int.invoke(x: T) {}
fun <A> main(tp: A, h: H) {
    tp()
    h.p(tp)
}
`, Options{}, []string{"6:TYPE_PARAMETER_AS_REIFIED", "7:TYPE_PARAMETER_AS_REIFIED"}},
		// Type arguments that no candidate has as many parameters for:
		// a companion's generic invoke whose value arguments fit is the
		// candidate, and a sole candidate's arity error is its count's
		// too.
		{"wrong number of type arguments", `
class C<T> { companion object { operator fun <T> invoke(name: String) = C<T>() } }
class D<T>
fun <T> g() {}
fun h() {}
fun main() {
    C<Int, Int, Int>("")
    D<Int, Int>("")
    g<Int, Int>(1)
    h<Int>(1)
}
`, Options{}, []string{"10:TOO_MANY_ARGUMENTS", "10:WRONG_NUMBER_OF_TYPE_ARGUMENTS", "7:WRONG_NUMBER_OF_TYPE_ARGUMENTS",
			"8:TOO_MANY_ARGUMENTS", "8:WRONG_NUMBER_OF_TYPE_ARGUMENTS", "9:TOO_MANY_ARGUMENTS", "9:WRONG_NUMBER_OF_TYPE_ARGUMENTS"}},
		// A delegate's provideDelegate that is a property whose value
		// is invoked is no operator, as a getValue that is.
		{"provideDelegate property invoked", `
interface A<T1>
interface B<T2>
val <X1> A<X1>.provideDelegate: B<X1> get() = TODO()
operator fun <X2> B<X2>.invoke(x: Any?, y: Any?): String = TODO()
fun foo(a: A<String>) {
    val x1 by a
}
val top by object : A<Int> {}
`, Options{}, []string{"7:NOT_FUNCTION_AS_OPERATOR", "9:NOT_FUNCTION_AS_OPERATOR"}},
		// A lambda ending in a statement, whose result is Unit, contradicts
		// the type expected of the call that returns its result: there.
		{"lambda ending in a statement for a type expected", `
fun u() {}
fun takeInt(x: Int) {}
fun test() {
    var bar = 4
    val f: Int = run { bar += 4 }
    val g: Int = run { u() }
    val e: Unit = run { bar += 4 }
    takeInt(run { bar = 4 })
}
`, Options{}, []string{"6:RETURN_TYPE_MISMATCH", "7:RETURN_TYPE_MISMATCH", "9:ARGUMENT_TYPE_MISMATCH"}},
		// A receiver of a nullable type whose non-null version an
		// extension's receiver type takes is an unsafe call, also where
		// that type is a type parameter that may be null.
		{"nullable receiver of a type parameter's extension", `
class A<T : CharSequence?, E2 : T?> {
    fun T.bar() {}
    fun foo(y: E2, z: T?) {
        y.bar()
        z.bar()
    }
}
`, Options{}, []string{"5:UNSAFE_CALL", "6:UNSAFE_CALL"}},
		// A member extension that no implicit receiver takes and a
		// top-level extension of its name are both candidates.
		{"member and top-level extensions of a wrong receiver", `
class M
fun M.f() {}
val M.p: Int get() = 1
class A {
    fun M.f() {}
    val M.p: Int get() = 1
    val M.q: Int get() = 1
    fun main() {
        f()
        p
        q
    }
}
`, Options{}, []string{"10:NONE_APPLICABLE", "11:NONE_APPLICABLE", "12:UNRESOLVED_REFERENCE_WRONG_RECEIVER"}},
		// An anonymous function's context parameters are the leading
		// parameters of a function type without contexts; one of
		// another type is the function's mismatch.
		{"anonymous function's contexts for leading parameters", `
fun foo(f: suspend (String) -> Unit) {}
fun foo2(f: (String) -> Unit) {}
fun fooc(f: context(String) () -> Unit) {}
fun bar() {
    foo(context(s: String) suspend fun () {})
    foo2(context(s: String) fun () {})
    foo2(context(s: Int) fun () {})
    fooc(context(s: Int) fun () {})
}
`, Options{}, []string{"6:ANONYMOUS_SUSPEND_FUNCTION", "8:ARGUMENT_TYPE_MISMATCH", "9:ARGUMENT_TYPE_MISMATCH"}},
		// Type arguments that are within no candidate's bounds: none of
		// several applies; the one candidate is inapplicable.
		{"type arguments within no overload's bounds", `
fun <T : Number> f(x: T) {}
fun <T : CharSequence> f(x: T) {}
fun <T : Number> g(x: T) {}
fun test() {
    f<Any>(1)
    g<Any>(1)
    f<Int>(1)
}
`, Options{}, []string{"6:NONE_APPLICABLE", "7:INAPPLICABLE_CANDIDATE", "7:UPPER_BOUND_VIOLATED"}},
		// A reference argument that the type the receiver gives the
		// call's variables rules out is K2's inapplicable candidate.
		{"reference ruled out by the call's receiver", `
import kotlin.reflect.KProperty1
interface A { val bla: CharSequence get() = "" }
class B<T>(val x: T)
fun <K, V> B<K>.foo(p: KProperty1<K, V>) {}
fun <K, V> B<K>.baz(p: KProperty1<out K, V>) {}
class C : A
fun <R : A> B<R>.test() {
    foo(C::bla)
    baz(A::bla)
}
`, Options{}, []string{"10:CANNOT_INFER_PARAMETER_TYPE", "10:INAPPLICABLE_CANDIDATE", "9:CANNOT_INFER_PARAMETER_TYPE", "9:INAPPLICABLE_CANDIDATE"}},
		// An inner superclass named without a call, or after another
		// class, still needs an instance of its outer class.
		{"inner superclass without its outer instance", `
open class Outer {
    open inner class Inner
    class N : Inner
    companion object : Any(), Inner()
}
class T : Outer.Inner
`, Options{}, []string{"4:INACCESSIBLE_OUTER_CLASS_RECEIVER", "4:SUPERTYPE_NOT_INITIALIZED",
			"5:INNER_CLASS_CONSTRUCTOR_NO_RECEIVER", "5:MANY_CLASSES_IN_SUPERTYPE_LIST",
			"7:INNER_CLASS_CONSTRUCTOR_NO_RECEIVER", "7:SUPERTYPE_NOT_INITIALIZED"}},
		// Nothing as a value is a class without a companion object, a
		// Unit, as to K2.
		{"Nothing as a value", `
val a: String = Nothing
`, Options{}, []string{"2:INITIALIZER_TYPE_MISMATCH", "2:NO_COMPANION_OBJECT"}},
		// An operator on two nullable values: unsafe, and its argument
		// a mismatch too; ++k, unsafe, is still typed.
		{"operator on two nullable values", `
fun f(i: Long?, j: Long?) {
    var k: Long? = j
    i + i
    k++ + j
    ++k + j
}
`, Options{}, []string{"4:ARGUMENT_TYPE_MISMATCH", "4:UNSAFE_OPERATOR_CALL",
			"5:ARGUMENT_TYPE_MISMATCH", "5:UNSAFE_CALL", "5:UNSAFE_OPERATOR_CALL", "6:ARGUMENT_TYPE_MISMATCH"}},
		// A public inline function's local classes, object expressions
		// and type parameters may not name less visible types.
		{"less visible types of inline declarations", `
private open class P
private interface I
inline fun g() { object : P() {} }
inline fun h() { class L : I }
inline fun <T : I> k() {}
`, Options{}, []string{"4:LESS_VISIBLE_TYPE_ACCESS_IN_INLINE_ERROR", "4:NON_PUBLIC_CALL_FROM_PUBLIC_INLINE",
			"5:LESS_VISIBLE_TYPE_ACCESS_IN_INLINE_ERROR", "5:NOT_YET_SUPPORTED_IN_INLINE",
			"6:EXPOSED_TYPE_PARAMETER_BOUND", "6:LESS_VISIBLE_TYPE_ACCESS_IN_INLINE_ERROR"}},
		// An unresolved type argument makes a call with value arguments
		// inapplicable, but not one without.
		{"unresolved type argument", `
fun <T> foo(s: String) {}
fun <T> bar() {}
fun t() {
    foo<Foo>("")
    bar<Foo>()
}
`, Options{}, []string{"5:INAPPLICABLE_CANDIDATE", "5:UNRESOLVED_REFERENCE", "6:UNRESOLVED_REFERENCE"}},
		// An operator on a class without a companion object, a
		// qualifier, is unresolved, whatever extensions there are.
		{"operator on a class without a companion object", `
class X {
    companion object {
        operator fun plus(a: String) = 1
        operator fun rangeTo(a: String) = 1
        operator fun contains(a: String) = true
    }
}
fun f() {
    class X(y: Int)
    X + ""
    X..""
    "" in X
    X < ""
}
`, Options{}, []string{"11:UNRESOLVED_REFERENCE", "12:UNRESOLVED_REFERENCE", "13:UNRESOLVED_REFERENCE", "14:UNRESOLVED_REFERENCE"}},
		// A generic inner class of a generic Throwable subclass is both.
		{"generic inner throwable", `
class Test1<T, B> : Exception() {
    inner class Test2<S> : Throwable()
}
`, Options{}, []string{"2:GENERIC_THROWABLE_SUBCLASS", "3:GENERIC_THROWABLE_SUBCLASS", "3:INNER_CLASS_OF_GENERIC_THROWABLE_SUBCLASS"}},
		// An enum in a local class captures the type parameters in
		// scope; a sealed class there is a local class too.
		{"enum and sealed classes in local classes", `
fun <T> foo() {
    class L {
        enum class F { A }
        sealed class R
        sealed interface I
    }
}
fun bar() {
    val o = object {
        enum class H { A }
    }
}
`, Options{}, []string{"11:WRONG_MODIFIER_TARGET", "11:WRONG_MODIFIER_TARGET",
			"4:TYPE_PARAMETERS_IN_ENUM", "4:WRONG_MODIFIER_TARGET", "4:WRONG_MODIFIER_TARGET",
			"5:NESTED_CLASS_NOT_ALLOWED", "5:WRONG_MODIFIER_TARGET", "6:NESTED_CLASS_NOT_ALLOWED"}},
		{"typealias to dynamic", `
typealias Dyn = dynamic
typealias L = List<dynamic>
`, Options{}, []string{"2:TYPEALIAS_SHOULD_EXPAND_TO_CLASS", "2:UNSUPPORTED", "3:UNSUPPORTED"}},
		// An implicit super() that can't be called: no visible
		// constructor, or no outer instance for an inner superclass.
		{"implicit delegation that can't be called", `
open class B3 {
    private constructor()
}
class A3 : B3 {
    constructor()
    constructor(x: Int) : super()
}
class A {
    open inner class Inner
    class Nested : Inner {
        constructor()
    }
    class Nested2 : Inner {
        constructor() : super()
    }
}
`, Options{}, []string{"12:EXPLICIT_DELEGATION_CALL_REQUIRED", "15:INACCESSIBLE_OUTER_CLASS_RECEIVER",
			"6:EXPLICIT_DELEGATION_CALL_REQUIRED", "7:INVISIBLE_REFERENCE"}},
		// super.f() picks the supertype whose members implement f in
		// part, though their intersection is abstract.
		{"abstract super call of an intersection", `
abstract class A { abstract fun f(): String }
interface I3 { fun f(): String = "" }
interface I4 { fun f(): String = "" }
interface I2 { fun f(): String }
abstract class E : A(), I3
class G : E(), I4 { override fun f(): String = super.f() }
class H : E(), I2 { override fun f(): String = super.f() }
`, Options{}, []string{"7:AMBIGUOUS_SUPER", "8:ABSTRACT_SUPER_CALL"}},
		// A for loop's calls none of whose candidates is applicable.
		{"for loop calls with no applicable candidate", `
interface I1
interface I2
class C : I1, I2
fun I1.iterator() = C()
fun I2.iterator() = C()
fun I1.hasNext() = true
fun I2.hasNext() = true
fun I1.next() = 1
fun I2.next() = 1
class Coll { operator fun iterator() = C() }
fun t(c: C, d: Coll) {
    for (x in c) {}
    for (x in d) {}
}
`, Options{}, []string{"13:ITERATOR_AMBIGUITY", "14:HAS_NEXT_FUNCTION_NONE_APPLICABLE", "14:NEXT_NONE_APPLICABLE"}},
		// The spread of what doesn't resolve, of an error type.
		{"spread of an unresolved value", `
fun foo(vararg x: Int) {}
fun bar(s: String) = intArrayOf()
fun test() {
    foo(*Unresolved)
    foo(*bar(Unresolved))
}
`, Options{}, []string{"5:SPREAD_OF_NULLABLE", "5:UNRESOLVED_REFERENCE", "6:UNRESOLVED_REFERENCE"}},
		// a && b in a when with a subject that isn't a Boolean is
		// meant as a guard.
		{"when condition that suggests a guard", `
fun f(x: String, y: Boolean, b: Boolean) {
    when (x) {
        "OK" && b -> 1
        else -> 2
    }
    when (y) {
        true && b -> 1
        else -> 2
    }
}
`, Options{}, []string{"4:CONDITION_TYPE_MISMATCH", "4:INCOMPATIBLE_TYPES", "4:WRONG_CONDITION_SUGGEST_GUARD",
			"8:CONFUSING_BRANCH_CONDITION_ERROR"}},
		// A local inline function in an inline function is both; this++
		// in an inline inc() still calls it.
		{"local and recursive inline functions", `
inline fun topLevelInlineFun() {
    inline fun localInlineFun() {}
    localInlineFun()
}
inline operator fun <T, V> Function1<T, V>.inc() : Function1<T, V> {
    return this++
}
`, Options{}, []string{"3:NOT_YET_SUPPORTED_IN_INLINE", "3:NOT_YET_SUPPORTED_LOCAL_INLINE_FUNCTION",
			"7:RECURSION_IN_INLINE", "7:VARIABLE_EXPECTED"}},
		// An anonymous function whose receiver doesn't match takes the
		// expected types for its value parameters: one past them, without
		// a type, has none.
		{"anonymous function parameters past the expected ones", `
val a: (String) -> String = fun String.(y) = ""
val b: String.(Int) -> String = fun(x: String, y, z) = ""
val c: () -> String = fun Int.(y) = ""
`, Options{}, []string{"2:INITIALIZER_TYPE_MISMATCH", "3:CANNOT_INFER_VALUE_PARAMETER_TYPE", "3:INITIALIZER_TYPE_MISMATCH",
			"4:CANNOT_INFER_VALUE_PARAMETER_TYPE", "4:INITIALIZER_TYPE_MISMATCH"}},
		// Each argument too many is reported, and a lambda no parameter
		// takes, there or on a new line, is still checked.
		{"arguments too many", `
fun g() {}
fun h(a: Int) {}
fun t(f: () -> Unit) {
    h(1, 2) { w -> 2 }
    f() { x -> x() }
    f()
    { y -> y() }
}
`, Options{}, []string{"5:CANNOT_INFER_VALUE_PARAMETER_TYPE", "5:TOO_MANY_ARGUMENTS", "5:TOO_MANY_ARGUMENTS",
			"6:CANNOT_INFER_VALUE_PARAMETER_TYPE", "6:TOO_MANY_ARGUMENTS", "6:UNRESOLVED_REFERENCE",
			"8:CANNOT_INFER_VALUE_PARAMETER_TYPE", "8:UNEXPECTED_TRAILING_LAMBDA_ON_A_NEW_LINE", "8:UNRESOLVED_REFERENCE"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := checkErrorNamesWith(t, tc.src, tc.opts); strings.Join(got, " ") != strings.Join(tc.want, " ") {
				t.Errorf("got  %v\nwant %v", got, tc.want)
			}
		})
	}
}
