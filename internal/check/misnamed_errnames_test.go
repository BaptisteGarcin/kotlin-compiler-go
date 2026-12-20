package check

import (
	"strings"
	"testing"

	"github.com/barteo/kotlin-compiler-go/internal/langfeat"
)

// TestMisnamedErrorNames checks code from the diagnostics conformance
// tests where kc reported an expected error under another name, against
// kotlinc 2.5.0's names.
func TestMisnamedErrorNames(t *testing.T) {
	for _, tc := range []struct {
		name, src string
		opts      Options
		want      []string
	}{
		// A property of a type parameter read through a star projection
		// is of K2's captured type, which, as a type parameter's value,
		// takes the default imports' extensions of a name as candidates:
		// none takes it (strictEquals/enabled/inlineValueClasses.kt).
		{"extension call on a captured read", `
class G<T : CharSequence>(val x: T)
fun f(c: G<*>, d: G<out String>, i: G<StringBuilder>) {
    c.x.plus("!")
    d.x.plus("!")
    i.x.plus("!")
}
`, Options{}, []string{"4:NONE_APPLICABLE", "6:UNRESOLVED_REFERENCE"}},
		// A lambda whose expected type is a class type that isn't a
		// function type: the parameters it can't infer are of an error
		// type whose members K2 reports, an operator included, for which
		// it finds the standard library's Comparable<T>.compareTo, which
		// isn't one (samConversions/kotlinSam.kt, whose minimal standard
		// library has none: UNRESOLVED_REFERENCE).
		{"lambda for an interface that isn't a fun interface", `
interface W { val x: Int }
fun foo(m: W) {}
fun main() {
    foo { x -> x > 1 }
    foo { x -> x.bar() }
}
`, Options{}, []string{"5:ARGUMENT_TYPE_MISMATCH", "5:CANNOT_INFER_VALUE_PARAMETER_TYPE", "5:OPERATOR_MODIFIER_REQUIRED", "6:ARGUMENT_TYPE_MISMATCH", "6:CANNOT_INFER_VALUE_PARAMETER_TYPE", "6:UNRESOLVED_REFERENCE"}},
		// Candidates none of which takes the arguments are discriminated
		// as applicable ones: the one that leaves no parameter to its
		// default fails, not the call
		// (resolve/overloadConflicts/varargsInDifferentPositions.kt).
		{"inapplicable candidates by their defaults", `
fun o(arg: String, vararg args: String) = 1
fun o(arg: String, vararg args: String, flag: Boolean = true) = 2
fun f(a: Int) = 1
fun f(a: Int, b: Int = 2) = 2
fun h(a: Int, b: String = "") = 1
fun h(a: Int, c: Int = 2) = 2
val t1 = o("", args = "")
val t2 = f("")
val t3 = h("")
`, Options{}, []string{"10:ARGUMENT_TYPE_MISMATCH", "10:NONE_APPLICABLE", "8:ARGUMENT_TYPE_MISMATCH", "8:ASSIGNING_SINGLE_ELEMENT_TO_VARARG_IN_NAMED_FORM_FUNCTION_ERROR", "9:ARGUMENT_TYPE_MISMATCH"}},
		// NONE_APPLICABLE reports apart the mismatches all its
		// candidates share: the same argument's, of the same expected
		// type (testsWithJava21/hiddenInDeclaringMethods.kt).
		{"mismatches every candidate has", `
fun <T> h(a: T, b: Int, c: String) = 1
fun <T> h(a: T, b: String, c: String) = 2
fun k(a: Char, b: Int, c: Boolean) = 1
fun k(a: String, b: Int, c: Boolean) = 2
fun t() {
    h(1, true, 3)
    k(1, 1, 1)
    k(1, "", 2)
}
`, Options{}, []string{"7:ARGUMENT_TYPE_MISMATCH", "7:NONE_APPLICABLE", "8:ARGUMENT_TYPE_MISMATCH", "8:NONE_APPLICABLE", "9:ARGUMENT_TYPE_MISMATCH", "9:ARGUMENT_TYPE_MISMATCH", "9:NONE_APPLICABLE"}},
		// An integer literal's own operators take another literal: an
		// unsigned one is their argument's mismatch, not Int's
		// overloads' (unsignedTypes/conversions/
		// inferenceForSignedAndUnsignedTypes.kt).
		{"signed literal and unsigned literal", `
fun t(u: UInt) {
    1 + 1u
    -1 - (1u)
    1.rem(1u)
    1 + u
    1 + 1uL
    1L + 1u
    1 < 1u
}
`, Options{}, []string{"3:ARGUMENT_TYPE_MISMATCH", "4:ARGUMENT_TYPE_MISMATCH", "5:ARGUMENT_TYPE_MISMATCH", "6:NONE_APPLICABLE", "7:NONE_APPLICABLE", "8:NONE_APPLICABLE", "9:NONE_APPLICABLE"}},
		// A lambda's declared parameter types choose among the
		// interfaces it converts to, as among function types
		// (samConversions/starProjectedTypesAndExplicitLambdaParameters.kt).
		{"declared lambda parameters of a fun interface", `
fun interface One<R, P> { fun execute(p: P): R }
fun interface Two<R, P1, P2> { fun execute(p1: P1, p2: P2): R }
fun foo(h: One<*, *>) {}
fun foo(h: Two<*, *, *>) {}
fun bar(h: One<Int, String>) {}
fun bar(h: One<Int, Int>) {}
fun t() {
    foo { i: Int -> i }
    bar { s: String -> 1 }
}
`, Options{}, []string{"9:NONE_APPLICABLE"}},
		// A reference whose receiver the expected type's doesn't take:
		// its one candidate's inapplicability, or outside a call its
		// mismatch, and of several, none applicable
		// (callableReference/function/extensionToSupertype.kt).
		{"reference of a narrower receiver", `
interface A
interface B : A { fun mem() {} }
fun A.foo() {}
fun A.ov() {}
fun A.ov(i: Int) {}
fun one(f: (A) -> Unit) {}
fun take(f: (A) -> Unit) {}
fun take(f: () -> Unit) {}
fun t() {
    one(B::foo)
    one(B::ov)
    one(B::mem)
    take(B::foo)
    val v: (A) -> Unit = B::foo
}
`, Options{}, []string{"11:INAPPLICABLE_CANDIDATE", "12:NONE_APPLICABLE", "13:INAPPLICABLE_CANDIDATE", "14:INAPPLICABLE_CANDIDATE", "15:INITIALIZER_TYPE_MISMATCH"}},
		// A reference none of the candidates takes is its own error, not
		// the call's, where they differ only in its parameter.
		{"reference that fits no candidate", `
fun two(a: Int, b: Int) {}
fun n(f: () -> Unit) {}
fun n(f: (Int) -> Unit) {}
fun p(f: () -> Unit) {}
fun p(i: Int) {}
fun m(a: Int, f: () -> Unit) {}
fun m(a: String, f: () -> Unit) {}
fun o(a: Int) {}
fun o(a: String) {}
fun t() {
    n(::two)
    n(::bad)
    p(::bad)
    m(1, ::bad)
    o(::bad)
}
`, Options{}, []string{"12:INAPPLICABLE_CANDIDATE", "13:UNRESOLVED_REFERENCE", "14:UNRESOLVED_REFERENCE", "15:NONE_APPLICABLE", "15:UNRESOLVED_REFERENCE", "16:NONE_APPLICABLE", "16:UNRESOLVED_REFERENCE"}},
		// A reference whose receiver's projection makes its parameter
		// Nothing doesn't fit the expected type: its mismatch, not the
		// projection's (innerClasses/inCallableReferenceLHS/withProjections.kt).
		{"reference of a projected-out member", `
class Box<T>(var t: T) { fun put(x: T) {} }
fun take(f: (Box<out CharSequence>, CharSequence) -> Unit) {}
fun t() {
    val r: (Box<out CharSequence>, CharSequence) -> Unit = Box<out CharSequence>::put
    take(Box<out CharSequence>::put)
}
`, Options{}, []string{"5:INITIALIZER_TYPE_MISMATCH", "6:INAPPLICABLE_CANDIDATE"}},
		// Only the unstable smart cast's functions of the name take the
		// arguments (smartCasts/intersectionScope/unstableSmartCast.kt).
		{"overload only an unstable smart cast has", `
interface A { fun baz(x: Any) {} }
interface B { fun baz(x: Int, y: Int) {} }
var x: A = null!!
fun t() {
    if (x is B) {
        x.baz("")
        x.baz(1, 2)
    }
}
`, Options{}, []string{"8:SMARTCAST_IMPOSSIBLE"}},
		// A trailing lambda goes to the last parameter, of a constructor
		// with type arguments as well.
		{"trailing lambda of a call missing a parameter", `
class X<V>(provider: () -> V, trackValue: Boolean)
val c = X<String> { "e" }
`, Options{}, []string{"3:ARGUMENT_TYPE_MISMATCH", "3:NO_VALUE_FOR_PARAMETER"}},
		{"implicit receiver of a type parameter of a nullable bound", `
fun <T : String?> T.foo() {
    length
}
`, Options{}, []string{"3:UNSAFE_CALL"}},
		{"receiver passed to a property's reference", `
val <T> T.x get(): Int = 10
fun rain() {
    5.(Int::x)()
}
`, Options{}, []string{"4:NO_RECEIVER_ALLOWED"}},
		{"nullable receiver of a primitive without the property", `
fun v(x: Int?, c: Char?) {
    x.length
    c.code
}
`, Options{}, []string{"3:UNRESOLVED_REFERENCE", "4:UNSAFE_CALL"}},
		{"array class literal of another type", `
import kotlin.reflect.KClass
fun f5(): KClass<Array<Any>> = Array<*>::class
`, Options{}, []string{"3:CLASS_LITERAL_LHS_NOT_A_CLASS", "3:RETURN_TYPE_MISMATCH"}},
		// A smart cast in a lambda of a var that the code after it
		// assigns, or of its property.
		{"smart cast in a lambda of a var assigned after it", `
class Stable(val x: String? = "")
fun invokeLater(body: () -> Unit) {}
fun f() {
    var s: String? = ""
    var b = Stable()
    invokeLater {
        s as String
        s.length
        b.x as String
        b.x.length
    }
    s = null
    b = Stable()
}
`, Options{}, []string{"11:SMARTCAST_IMPOSSIBLE", "9:SMARTCAST_IMPOSSIBLE"}},
		// An extension's explicit type argument that is an error: K2
		// checks the receiver first.
		{"error type argument of an extension", `
class Out<out T>
fun <T> Out<T>.o() {}
class Inv<T>
fun <T, K> Inv<T>.j(k: K) {}
fun bar(a: Out<Int>, b: Inv<Int>) {
    a.o<Unresolved>()
    b.j<Int, Unresolved>(1)
    b.j<Unresolved, Int>(1)
}
`, Options{}, []string{"7:UNRESOLVED_REFERENCE", "7:UNRESOLVED_REFERENCE_WRONG_RECEIVER", "8:UNRESOLVED_REFERENCE", "8:UNRESOLVED_REFERENCE_WRONG_RECEIVER",
			"9:UNRESOLVED_REFERENCE", "9:UNRESOLVED_REFERENCE_WRONG_RECEIVER"}},
		{"reference of a class's member for a companion's type", `
class C {
    fun bar(x: CharSequence): Int = 1
    companion object { fun baz(x: String): Int = 1 }
}
fun foo1(x: (String) -> Int) {}
fun main() { foo1(C::bar) }
`, Options{}, []string{"7:INAPPLICABLE_CANDIDATE"}},
		{"extension's type argument out of its bounds", `
fun <T : Number> Int.buzz() : Unit {}
fun <T : Number> String.buzz2(t: T) : Unit {}
class K { fun <T : Number> m() {} }
fun test(k: K) {
    1.buzz<String>()
    "".buzz2<String>("")
    k.m<String>()
    with(1) { buzz<String>() }
}
`, Options{}, []string{"6:UNRESOLVED_REFERENCE_WRONG_RECEIVER", "7:UNRESOLVED_REFERENCE_WRONG_RECEIVER", "8:UPPER_BOUND_VIOLATED", "9:UNRESOLVED_REFERENCE_WRONG_RECEIVER"}},
		// K2's declaration checkers' names.
		{"abstract function in a class that isn't abstract", `
class C {
    abstract fun f()
    abstract val p: Int
}
`, Options{}, []string{"3:ABSTRACT_FUNCTION_IN_NON_ABSTRACT_CLASS", "4:ABSTRACT_PROPERTY_IN_NON_ABSTRACT_CLASS"}},
		{"const val with a delegate", `
import kotlin.reflect.KProperty
class D { operator fun getValue(t: Any?, p: KProperty<*>): Int = 1 }
const val x: Int by D()
`, Options{}, []string{"4:CONST_VAL_WITH_DELEGATE"}},
		{"enum entry body that doesn't implement", `
enum class E {
    A { override fun f() = 1 },
    B { };
    abstract fun f(): Int
}
`, Options{}, []string{"4:ABSTRACT_MEMBER_NOT_IMPLEMENTED_BY_ENUM_ENTRY"}},
		{"override of an enum's name", `
enum class E {
    A;
    override val name: String = ""
    override val ordinal: Int = 0
}
`, Options{}, []string{"4:OVERRIDING_FINAL_MEMBER", "5:OVERRIDING_FINAL_MEMBER"}},
		{"extension property initializer", `
val String.a: Int = 1
val String.b: Int = 2
    get() = 3
`, Options{}, []string{"2:EXTENSION_PROPERTY_WITH_BACKING_FIELD", "3:PROPERTY_INITIALIZER_NO_BACKING_FIELD"}},
		// A for loop's iterator: each of hasNext and next it lacks,
		// missing or none applicable (a nullable iterator's members, an
		// extension of another receiver).
		{"for loop iterator operators", `
class It { operator fun hasNext() = false; operator fun next() = 1 }
class C1 { operator fun iterator(): It? = null }
class It2 { operator fun hasNext() = false }
class C2 { operator fun iterator(): It2 = It2() }
class It3
class C3 { operator fun iterator(): It3 = It3() }
interface Doo
operator fun Doo.next() {}
class X
operator fun <T> X.iterator(): Iterable<T> = TODO()
fun f() {
    for (x in C1()) {}
    for (x in C2()) {}
    for (x in C3()) {}
    for (x in X()) {}
}
`, Options{}, []string{"13:HAS_NEXT_FUNCTION_NONE_APPLICABLE", "13:NEXT_NONE_APPLICABLE", "14:NEXT_NONE_APPLICABLE",
			"15:HAS_NEXT_MISSING", "15:NEXT_NONE_APPLICABLE", "16:CANNOT_INFER_PARAMETER_TYPE", "16:ITERATOR_MISSING"}},
		// A local generic class's inner class written bare in a cast,
		// whose arguments K2 doesn't infer.
		{"bare inner class of a local class", `
fun f(y: Any?) {
    class Outer<F> { inner class Inner }
    y as Outer.Inner
}
`, Options{}, []string{"4:NO_TYPE_ARGUMENTS_ON_RHS"}},
		// A deferred val of the class assigned in the code of an object
		// or a local class declared in its constructor's code: the
		// object's runs there, once, but isn't inlined; the local
		// class's may run again. In a function, it's reassigned.
		{"captured member val initialization", `
class Test {
    val h: String
    val i: String
    init {
        object {
            init { h = "x" }
            fun f() { h = "z" }
        }
        class Local {
            init { i = "y" }
        }
    }
}
`, Options{}, []string{"11:CAPTURED_MEMBER_VAL_INITIALIZATION", "4:MUST_BE_INITIALIZED_OR_BE_ABSTRACT", "7:NON_INLINE_MEMBER_VAL_INITIALIZATION", "8:VAL_REASSIGNMENT"}},
		// An infix call on a nullable receiver of a member that isn't
		// infix: both errors, the unsafe call an infix one of an
		// operator K2 resolves on the non-null type.
		{"infix call of a non-infix member on a nullable receiver", `
class B { fun foo(i: Int) = i; infix fun bar(i: Int) = i }
fun g(y: Int?, b: B?) {
    y plus 1
    b foo 1
    b bar 1
}
`, Options{}, []string{"4:INFIX_MODIFIER_REQUIRED", "4:UNSAFE_INFIX_CALL", "5:INFIX_MODIFIER_REQUIRED", "5:UNSAFE_CALL", "6:UNSAFE_INFIX_CALL"}},
		{"abstract super call with default arguments", `
abstract class A { abstract fun foo(a: String = "") }
abstract class B : A() { fun test() { super.foo() } }
`, Options{}, []string{"3:ABSTRACT_SUPER_CALL", "3:SUPER_CALL_WITH_DEFAULT_PARAMETERS"}},
		{"sealed class constructor call in its code", `
sealed class Base {
    fun foo() = Base()
}
`, Options{}, []string{"3:SEALED_CLASS_CONSTRUCTOR_CALL"}},
		{"lateinit property without a type", `
class A { lateinit var x }
`, Options{}, []string{"2:LATEINIT_PROPERTY_WITHOUT_TYPE"}},
		{"JvmStatic accessor of an override in an object", `
interface I { val p: Int }
object O : I {
    override val p: Int = 0
        @JvmStatic get
}
`, Options{}, []string{"5:OVERRIDE_CANNOT_BE_STATIC"}},
		// A property and classifiers of one name: the classifiers are
		// classifier redeclarations of each other.
		{"property and classifiers of one name", `
val Test4 = null
class Test4
interface Test4
`, Options{}, []string{"2:REDECLARATION", "3:CLASSIFIER_REDECLARATION", "4:CLASSIFIER_REDECLARATION"}},
		{"star import of an enum entry", `
package a
import a.E.E2.*
enum class E { E1, E2 }
`, Options{}, []string{"3:CANNOT_ALL_UNDER_IMPORT_FROM_SINGLETON"}},
		{"reified type parameter of a type alias", `
class Foo<T>
typealias Alias<reified R> = Foo<R>
`, Options{}, []string{"3:REIFIED_TYPE_PARAMETER_ON_ALIAS_ERROR"}},
		// A const val's initializer that is a call with errors is no
		// constant; an unresolved property read is only unresolved.
		{"const val initializer with errors", `
const val a: Int = undeclared
const val b: Int = 60 * undeclared
const val c: String = "abc".foo()
const val d: Int = -undeclared
`, Options{}, []string{"2:UNRESOLVED_REFERENCE", "3:CONST_VAL_WITH_NON_CONST_INITIALIZER", "3:UNRESOLVED_REFERENCE",
			"4:CONST_VAL_WITH_NON_CONST_INITIALIZER", "4:UNRESOLVED_REFERENCE", "5:CONST_VAL_WITH_NON_CONST_INITIALIZER", "5:UNRESOLVED_REFERENCE"}},
		// Modifiers none of which applies to a package directive: one
		// incompatible with one before it is reported so.
		{"incompatible modifiers on a package directive", `
override const package p
`, Options{}, []string{"2:INCOMPATIBLE_MODIFIERS", "2:WRONG_MODIFIER_TARGET"}},
		{"inline member property with a backing field", `
class A {
    inline val z1 = 1
    inline lateinit var z2: String
}
inline val t = 1
`, Options{}, []string{"3:INLINE_PROPERTY_WITH_BACKING_FIELD", "3:WRONG_MODIFIER_TARGET", "4:INLINE_PROPERTY_WITH_BACKING_FIELD", "4:WRONG_MODIFIER_TARGET", "6:INLINE_PROPERTY_WITH_BACKING_FIELD"}},
		// Out of bounds in a cast's or an is check's type, or a
		// function's type parameter's bound, but not a class's.
		{"upper bound violated in a type operator or a parameter bound", `
interface Consumer<T : Consumer<T>>
class Impl : Consumer<Impl>
fun main() { val e = Impl() as Consumer<Any> }
interface MyI
fun <T : Enum<out MyI>> f(arg: T) {}
class C<T : Enum<out MyI>>(val arg: T)
`, Options{}, []string{"4:UPPER_BOUND_VIOLATED_IN_TYPE_OPERATOR_OR_PARAMETER_BOUNDS_ERROR",
			"6:UPPER_BOUND_VIOLATED_IN_TYPE_OPERATOR_OR_PARAMETER_BOUNDS_ERROR", "7:UPPER_BOUND_VIOLATED"}},
		// A read of a top-level property declared twice is ambiguous,
		// as K2 resolves it (contextParameters/declarationAndUsages/
		// valVarOnContextParameter.kt, whose context(val a: String)
		// declares a twice).
		{"read of a redeclared property", `
val a: String = ""
val a: String = ""
fun f() = a
`, Options{}, []string{"2:REDECLARATION", "3:REDECLARATION", "4:OVERLOAD_RESOLUTION_AMBIGUITY"}},
		// An object's member referenced through a generic call is bound
		// to the object whatever type the call is expected to have: the
		// mismatch is the call's (typealias/
		// callableReferenceWithTypeAliasToObjectLHS.kt).
		{"object reference through a generic call", `
object O { fun compute() {} }
typealias TO = O
fun <I> id(x: I): I = x
fun baz(x: (O) -> Unit) {}
fun main() {
    baz(O::compute)
    baz(id(O::compute))
    baz(id(TO::compute))
}
`, Options{}, []string{"7:INAPPLICABLE_CANDIDATE", "8:ARGUMENT_TYPE_MISMATCH", "9:ARGUMENT_TYPE_MISMATCH"}},
		// A suspend function referenced for a function type that isn't
		// suspend: no conversion takes it, in a coroutine or not
		// (coroutines/callableReference/
		// suspendConversionForCallableReferences.kt).
		{"suspend reference for a function type that isn't suspend", `
inline fun go1(f: () -> String) = f()
fun builder(c: suspend () -> Unit) {}
suspend fun String.id(): String = this
suspend fun top(): String = ""
fun plain(x: String) {
    go1(x::id)
    val g: () -> String = ::top
    val h = ::top
    builder { go1(x::id) }
}
`, Options{}, []string{"10:INAPPLICABLE_CANDIDATE", "7:INAPPLICABLE_CANDIDATE", "8:INITIALIZER_TYPE_MISMATCH"}},
		// arrayOf(1, "b") spread into an annotation's vararg of Strings,
		// which K2 infers from the elements: with collection literals
		// in annotations, its reified T is an intersection
		// (annotationWithVarargParameter/kotlinAnnotationWithVarargArgument.kt).
		{"arrayOf of mismatched elements in an annotation", `
annotation class B(vararg val args: String)
@B(*arrayOf(1, "b")) fun t1() {}
@B(*arrayOf("a")) fun t2() {}
`, Options{Features: langfeat.Set(0).With(langfeat.CollectionLiteralsBasedAnnotationResolution, true)},
			[]string{"3:ARGUMENT_TYPE_MISMATCH", "3:TYPE_INTERSECTION_AS_REIFIED_ERROR"}},
		{"arrayOf of mismatched elements in an annotation, without collection literals", `
annotation class B(vararg val args: String)
@B(*arrayOf(1, "b")) fun t1() {}
`, Options{}, []string{"3:ARGUMENT_TYPE_MISMATCH"}},
		// A constructor call with a placeholder type argument whose
		// bounds don't hold fails the candidate of the call it is passed
		// to, which infers nothing from it
		// (falseNegativeUpperBoundViolated_WithPlaceholderAndOuterFunction.kt).
		{"placeholder call out of bounds as an argument", `
interface Key
class BetaKey : Key
interface Element<K : Key>
class Alpha : Element<Key>
class Container<T : Element<K>, K : Key, U : T>
fun someFunc(it: Any?) {}
fun <Q> gen(it: Q) {}
fun main() {
    someFunc(Container<Alpha, BetaKey, _>())
    gen(Container<Alpha, BetaKey, _>())
    someFunc(Container<Alpha, BetaKey, Alpha>())
    val x: Any = Container<Alpha, BetaKey, _>()
}
`, Options{}, []string{"10:INAPPLICABLE_CANDIDATE", "10:UPPER_BOUND_VIOLATED", "11:CANNOT_INFER_PARAMETER_TYPE", "11:INAPPLICABLE_CANDIDATE",
			"11:UPPER_BOUND_VIOLATED", "12:UPPER_BOUND_VIOLATED", "13:UPPER_BOUND_VIOLATED"}},
		// A property set through a star projection takes only null: a
		// value whose type arguments aren't inferred is a mismatch too
		// (properties/assignToStarProjectedType.kt).
		{"uninferred value set through a star projection", `
class Inv<T>
fun <T> invOf(): Inv<T> = Inv()
abstract class Base<T> { var foo: Inv<T>? = null }
fun test(x: Base<*>) {
    x.foo = invOf()
    x.foo = null
}
`, Options{}, []string{"6:ASSIGNMENT_TYPE_MISMATCH", "6:CANNOT_INFER_PARAMETER_TYPE"}},
		{"expect written on an expect class's members", `
expect class E {
    expect fun f()
    expect val x: Int
}
`, Options{NotMultiplatform: true}, []string{"2:NOT_A_MULTIPLATFORM_COMPILATION", "3:NOT_A_MULTIPLATFORM_COMPILATION", "3:WRONG_MODIFIER_TARGET",
			"4:NOT_A_MULTIPLATFORM_COMPILATION", "4:WRONG_MODIFIER_TARGET"}},
		// An extension on the builder's receiver whose invariant type
		// argument contradicts the other calls': the call is reported,
		// and the builder's call is inferred with the receiver's type,
		// as in K2 (pcla/issues/kt59426.kt), also through this; the
		// call before it keeps its own.
		{"builder variable tied by the receiver of an extension", `
fun test() {
    val buildee = build {
        setTypeVariable(DifferentType())
        consumeBuildeeReceiver()
    }
    val exact: Buildee<TargetType> = buildee
    val other = build {
        setTypeVariable(DifferentType())
        this.consumeBuildeeReceiver()
    }
    val exact2: Buildee<TargetType> = other
}
class TargetType
class DifferentType
class Buildee<TV> {
    fun setTypeVariable(value: TV) {}
}
fun Buildee<TargetType>.consumeBuildeeReceiver() {}
fun <PTV> build(instructions: Buildee<PTV>.() -> Unit): Buildee<PTV> = Buildee<PTV>().apply(instructions)
`, Options{}, []string{"10:ARGUMENT_TYPE_MISMATCH", "10:UNRESOLVED_REFERENCE_WRONG_RECEIVER", "5:ARGUMENT_TYPE_MISMATCH", "5:UNRESOLVED_REFERENCE_WRONG_RECEIVER"}},
		// A call's result that is the receiver of another call keeps
		// the captures of its own receiver's projections, as in K2
		// (tests/renderingOfTypesWithSameName.kt); stored in a val, or
		// read from the same receiver, it fits.
		{"captures of a call's result as a receiver", `
fun test(mapper: Mapper.Impl<*, *>, out: Out<*>, o2: Out<String>, m2: Mapper.Impl<out String, *>, m3: Mapper.Impl<String, Foo<Out<String>>>) {
    mapper.get().bar(out)
    mapper.get().bar(o2)
    m2.get().bar(o2)
    m3.get().bar(o2)
    val g = mapper.get()
    g.bar(out)
    mapper.get().bar(mapper.get().arg2)
}
interface Out<out T> { val arg: T }
abstract class Foo<out R> {
    fun bar(arg: @UnsafeVariance R) {}
    val arg2: R get() = TODO()
}
sealed interface Mapper<out E> {
    sealed interface Impl<out I, F : Foo<Out<I>>> : Mapper<F>
    fun get(): E
}
`, Options{}, []string{"3:ARGUMENT_TYPE_MISMATCH", "4:ARGUMENT_TYPE_MISMATCH", "5:ARGUMENT_TYPE_MISMATCH"}},
		// A reference to a built-in primitive type's name names the
		// functions of its name, not its companion as a property:
		// ::Char is Char(code: Int), and ::Int, of no function, the
		// class's private constructor
		// (evaluate/constantsWithCallableReferences.kt).
		{"reference to a primitive type's name", `
val f: Int = ::Char
const val c = ::Char.invoke(42)
val g = ::Int
`, Options{}, []string{"2:INITIALIZER_TYPE_MISMATCH", "3:CONST_VAL_WITH_NON_CONST_INITIALIZER", "4:INVISIBLE_REFERENCE"}},
		// A call on an unresolved name among the extensions of the name:
		// as K2 compares their receivers as parameters, the standard
		// library's String?.plus(Any?) and IntArray.plus(Int) are
		// ambiguous, which it doesn't report, of an error type.
		{"extensions on an unresolved receiver", `
fun t1(): Int = zz.plus(1)
fun t2(): Int = zz + 1
fun t3(): Int = zz.to(1)
`, Options{}, []string{"2:UNRESOLVED_REFERENCE", "3:UNRESOLVED_REFERENCE", "4:CANNOT_INFER_PARAMETER_TYPE", "4:CANNOT_INFER_PARAMETER_TYPE", "4:RETURN_TYPE_MISMATCH", "4:UNRESOLVED_REFERENCE"}},
		// The parameters without types of a lambda passed to an
		// unresolved call have K2's error type, whose members it
		// reports (regressions/kt10843.kt): >, the standard library's
		// Comparable<T>.compareTo, which isn't an operator.
		{"lambda of an unresolved call", `
fun f() {
    l { y -> y > 0 }
}
`, Options{}, []string{"3:CANNOT_INFER_VALUE_PARAMETER_TYPE", "3:OPERATOR_MODIFIER_REQUIRED", "3:UNRESOLVED_REFERENCE"}},
		// A reference of the wrong receiver type to a generic function
		// leaves the function's own type parameter uninferred, as K2
		// reports next to the mismatch
		// (innerClasses/inCallableReferenceLHS/genericFunction.kt).
		{"generic function referenced on the wrong receiver", `
class Outer<A> {
    inner class Inner<C> {
        fun <T> id(x: T): T = x
    }
}
fun test() {
    val d: Outer<Int>.Inner<Int>.(String) -> String = Outer<Int>.Inner<String>::id
}
`, Options{}, []string{"8:CANNOT_INFER_PARAMETER_TYPE", "8:INITIALIZER_TYPE_MISMATCH"}},
		// With the wrong number of the outer class's arguments, K2 goes
		// on with them as errors (the same test).
		{"generic function referenced on an inner class of a wrong outer", `
class Outer<A> {
    inner class Inner<C> {
        fun <T> id(x: T): T = x
    }
}
fun test() {
    val d: Outer<Int>.Inner<Int>.(String) -> String = Outer<Int, Int>.Inner<String>::id
}
`, Options{}, []string{"8:CANNOT_INFER_PARAMETER_TYPE", "8:INITIALIZER_TYPE_MISMATCH", "8:WRONG_NUMBER_OF_TYPE_ARGUMENTS"}},
		// An infix call of a name whose standard library extension hides
		// members, Iterable's forEach, of which K2 leaves the extension
		// out inapplicable: the Java member lacks the modifier
		// (coroutines/inference/expectedSomeTypesOnIllegalSelector.kt). A
		// member and an extension otherwise are none applicable.
		{"infix call of a member hidden by an extension", `
class A { fun div(x: Int) = 1 }
fun A.div(x: Int) = 2
fun t(a: A, l: List<Int>) {
    l forEach { }
    a div 1
}
`, Options{}, []string{"5:INFIX_MODIFIER_REQUIRED", "6:NONE_APPLICABLE"}},
		// Unresolved::class.java: K2's KClass of the error type isn't the
		// KClass<T & Any> that java extends (richErrorsDisabled.kt).
		{"Java class of an unresolved class literal", `
fun f() {
    Unresolved::class.java
}
`, Options{}, []string{"3:CANNOT_INFER_PARAMETER_TYPE", "3:UNRESOLVED_REFERENCE", "3:UNRESOLVED_REFERENCE_WRONG_RECEIVER"}},
		// A lambda of no expected type whose result is a lambda that
		// needs parameters: K2 can't infer the outer one's implicit it,
		// and the inner one's are a call's
		// (inference/underscoredTypeInForbiddenPositions.kt).
		{"lambda resulting in a lambda that needs parameters", `
fun t() {
    val a = { it }
    val b = { { it } }
    val c = { { 1 } }
    val d = { { x -> x } }
    val f = { { { it } } }
}
`, Options{}, []string{"3:UNRESOLVED_REFERENCE", "4:CANNOT_INFER_IT_PARAMETER_TYPE", "4:UNRESOLVED_REFERENCE", "6:CANNOT_INFER_IT_PARAMETER_TYPE", "6:CANNOT_INFER_VALUE_PARAMETER_TYPE", "7:CANNOT_INFER_IT_PARAMETER_TYPE", "7:UNRESOLVED_REFERENCE"}},
		// Named arguments of the built-in types' members, which kc
		// checks itself: by the names of the declarations K2 resolves,
		// NONE_APPLICABLE first of those with overloads, but an integer
		// literal's arithmetic, and no NO_VALUE_FOR_PARAMETER of
		// String.substring's two.
		{"named arguments of built-in members", `
fun t(x: Int) {
    "abc".substring(zzz = 1)
    "abc".substring(endIndex = 1)
    "abc".get(zz = 1)
    1.plus(zz = 1)
    x.plus(zz = 1)
    1.shl(zz = 1)
    true.and(zz = false)
    "a".plus(zz = 1)
    'a'.compareTo(zz = 'b')
    "abc".substring(endIndex = 2, startIndex = 1)
}
`, Options{}, []string{"10:NAMED_PARAMETER_NOT_FOUND", "10:NONE_APPLICABLE", "10:NO_VALUE_FOR_PARAMETER", "11:NAMED_PARAMETER_NOT_FOUND", "11:NO_VALUE_FOR_PARAMETER", "3:NAMED_PARAMETER_NOT_FOUND", "3:NONE_APPLICABLE", "4:NONE_APPLICABLE", "5:NAMED_PARAMETER_NOT_FOUND", "5:NO_VALUE_FOR_PARAMETER", "6:NAMED_PARAMETER_NOT_FOUND", "6:NO_VALUE_FOR_PARAMETER", "7:NAMED_PARAMETER_NOT_FOUND", "7:NONE_APPLICABLE", "7:NO_VALUE_FOR_PARAMETER", "8:NAMED_PARAMETER_NOT_FOUND", "8:NO_VALUE_FOR_PARAMETER", "9:NAMED_PARAMETER_NOT_FOUND", "9:NO_VALUE_FOR_PARAMETER"}},
		// A member's type parameter bounded by a class's parameter that
		// the receiver projects takes only Nothing: K2 can't infer it
		// from an argument, a literal too, which then mismatches
		// Nothing, and a class parameter bounded over itself makes the
		// member unusable, MEMBER_PROJECTED_OUT at its argument
		// (inference/recursiveTypes/kt61717.kt).
		{"member of a projected receiver bounded by its capture", `
interface Foo<B : Foo<B>> { fun <T : B> bar(t: T) }
interface Box<X> { fun <T : X> put(t: T) }
fun t(f1: Foo<*>, f2: Foo<*>, b: Box<out Number>, n: Int, s: Box<*>) {
    f1.bar(f2)
    b.put(n)
    b.put(1)
    s.put("")
    b.put(null)
}
`, Options{}, []string{"5:MEMBER_PROJECTED_OUT", "6:ARGUMENT_TYPE_MISMATCH", "6:CANNOT_INFER_PARAMETER_TYPE", "7:ARGUMENT_TYPE_MISMATCH", "7:CANNOT_INFER_PARAMETER_TYPE", "8:ARGUMENT_TYPE_MISMATCH", "8:CANNOT_INFER_PARAMETER_TYPE", "9:CANNOT_INFER_PARAMETER_TYPE", "9:NULL_FOR_NONNULL_TYPE"}},
		// A lambda whose result is of an error type fits each of the
		// standard library's overloads that a lambda's result chooses
		// between: K2 takes the one not marked, its variable uninferred
		// (resolve/redCodeInOverloadByLambdaReturnTypeLambda.kt).
		{"lambda of an error result among overloads by its result", `
fun f(seq: Sequence<String>) {
    val x = seq.flatMap { it.length2 }
}
`, Options{}, []string{"3:CANNOT_INFER_PARAMETER_TYPE", "3:UNRESOLVED_REFERENCE"}},
		{"reference of uninferred type arguments as an only-input argument", `
class Foo7<T>
fun foo7() = null as Foo7<Int>
fun f() {
    val a = ::Foo7 in setOf(foo7())
    val b = setOf(foo7()).contains(::Foo7)
}
`, Options{}, []string{"5:CANNOT_INFER_PARAMETER_TYPE", "5:TYPE_INFERENCE_ONLY_INPUT_TYPES_ERROR", "6:CANNOT_INFER_PARAMETER_TYPE", "6:TYPE_INFERENCE_ONLY_INPUT_TYPES_ERROR"}},
		{"calls on a parameter of a lambda of an uninferred receiver", `
fun <R> b(lambda: R.(List<R>) -> Unit) {}
fun <T> T.extension() {}
fun <T> id(t: T): T = t
val <T> T.genericLambda: T.((T) -> Unit) -> Unit get() = {}
fun f() {
    b {
        id(it)
        it.extension()
        genericLambda { it.extension() }
    }
}
`, Options{}, []string{"10:CANNOT_INFER_PARAMETER_TYPE", "10:UNRESOLVED_REFERENCE_WRONG_RECEIVER", "7:CANNOT_INFER_PARAMETER_TYPE", "7:CANNOT_INFER_RECEIVER_PARAMETER_TYPE", "8:CANNOT_INFER_PARAMETER_TYPE", "9:CANNOT_INFER_PARAMETER_TYPE"}},
		{"lambda of an unresolved infix call", `
class A
fun f(x: Int?, a: A) {
    1 l { y -> y > 0 }
    a l { y -> y > 0 }
    x?.let l { y -> y > 0 }
}
fun g(x : Int?) = x?.let l {
    y ->
    if (y > 0) return@l x
    y
}!!
`, Options{}, []string{"10:OPERATOR_MODIFIER_REQUIRED", "4:CANNOT_INFER_VALUE_PARAMETER_TYPE", "4:OPERATOR_MODIFIER_REQUIRED", "4:UNRESOLVED_REFERENCE", "5:CANNOT_INFER_VALUE_PARAMETER_TYPE", "5:OPERATOR_MODIFIER_REQUIRED", "5:UNRESOLVED_REFERENCE",
			"6:CANNOT_INFER_PARAMETER_TYPE", "6:CANNOT_INFER_VALUE_PARAMETER_TYPE", "6:FUNCTION_CALL_EXPECTED", "6:NO_VALUE_FOR_PARAMETER", "6:OPERATOR_MODIFIER_REQUIRED", "6:UNRESOLVED_REFERENCE",
			"8:CANNOT_INFER_PARAMETER_TYPE", "8:FUNCTION_CALL_EXPECTED", "8:NO_VALUE_FOR_PARAMETER", "8:UNRESOLVED_REFERENCE", "9:CANNOT_INFER_VALUE_PARAMETER_TYPE"}},
		// A type argument that is an error fails the call's lambdas, of
		// a call with no other arguments too: a mismatch, or, where a
		// lambda's parameter is of its type parameter, that parameter
		// uninferred; a callable reference is inapplicable, as the call
		// is. A supertype's call reports the unresolved type once
		// (classObjects/classObjectHeader.kt).
		{"lambdas of a call with an erroneous type argument", `
open class G<X>(f: (Int) -> Int)
fun <X> k(f: (X) -> Int) {}
fun testFun(a: Int) = 12
fun use() {
    G<Unresolved> { testFun(it) }
    run<Unresolved> { 1 }
    k<List> { 1 }
    G<Unresolved>(::testFun)
    G<List<Unresolved>> { it }
}
class C : G<Unresolved>({ testFun(it) })
`, Options{}, []string{"10:UNRESOLVED_REFERENCE", "12:ARGUMENT_TYPE_MISMATCH", "12:UNRESOLVED_REFERENCE",
			"6:ARGUMENT_TYPE_MISMATCH", "6:UNRESOLVED_REFERENCE", "7:ARGUMENT_TYPE_MISMATCH", "7:UNRESOLVED_REFERENCE", "8:CANNOT_INFER_PARAMETER_TYPE", "8:EXPECTED_PARAMETER_TYPE_MISMATCH", "8:WRONG_NUMBER_OF_TYPE_ARGUMENTS",
			"9:INAPPLICABLE_CANDIDATE", "9:INAPPLICABLE_CANDIDATE", "9:UNRESOLVED_REFERENCE"}},
		// A local class's member whose types name the enclosing
		// function's type parameter overrides it to K2's frontend, which
		// takes the member's type parameters for the function's; its
		// JVM backend, the other way, finds the same JVM signature
		// (jvm/signatureConflictHiddenByTypeParameter.kt).
		{"override through the enclosing function's type parameter", `
abstract class A {
    open fun <T> f(x: T): T {
        abstract class B : A() {
            abstract override fun <S> f(x: T): S
        }
        abstract class C : A() {
            abstract override fun <S> f(x: S): S
        }
        null!!
    }
}
`, Options{}, []string{"5:ACCIDENTAL_OVERRIDE"}},
		// A return to a lambda that can't leave the one it is in is
		// checked against the lambda's return type too: the expected
		// one, which a bare return must be Unit for, or, of a bare
		// return from the lambda that is its result, analyzed once its
		// type is inferred, that type
		// (coroutines/returnLabelForBuiltInSuspendAfter.kt).
		{"disallowed return to a lambda", `
fun <T> noinl(f: () -> T): T = f()
fun bar(s: String) {
    val a = l@{ { return@l } }
    val b = l@{ { return@l s } }
    val c = l@{ if (true) { -> return@l } else { -> } }
    val d = l@{ noinl { return@l } }
    val e: () -> String = l@{ noinl { return@l 1 } }
    val f: () -> Any = l@{ { return@l } }
    val g: () -> Unit = l@{ noinl { return@l } }
}
`, Options{}, []string{"10:RETURN_NOT_ALLOWED", "4:RETURN_NOT_ALLOWED", "4:RETURN_TYPE_MISMATCH", "5:RETURN_NOT_ALLOWED", "6:RETURN_NOT_ALLOWED", "6:RETURN_TYPE_MISMATCH",
			"7:RETURN_NOT_ALLOWED", "8:RETURN_NOT_ALLOWED", "8:RETURN_TYPE_MISMATCH", "9:RETURN_NOT_ALLOWED", "9:RETURN_TYPE_MISMATCH"}},
		// Of overloads given type arguments that only the generic ones
		// take, none applying to the arguments, the one without type
		// parameters is called: WRONG_NUMBER_OF_TYPE_ARGUMENTS
		// (inference/annotationsForResolve/noInferAnnotation.kt).
		{"a call's type arguments only inapplicable candidates take", `
@Suppress("INVISIBLE_MEMBER", "INVISIBLE_REFERENCE")
fun <T> foo(x: @kotlin.internal.NoInfer T) {}
fun foo(a: Any) {}
fun <T> bar(x: T) {}
fun bar(a: Any) {}
fun <T> baz(x: @kotlin.internal.NoInfer T) {}
fun baz(a: Int) {}
fun test() {
    foo<String>("")
    foo<Int>("")
    bar<Int>("")
    baz<Int>("")
    baz<String>(1)
}
`, Options{}, []string{"11:WRONG_NUMBER_OF_TYPE_ARGUMENTS", "12:WRONG_NUMBER_OF_TYPE_ARGUMENTS", "13:ARGUMENT_TYPE_MISMATCH", "13:WRONG_NUMBER_OF_TYPE_ARGUMENTS", "14:WRONG_NUMBER_OF_TYPE_ARGUMENTS"}},
		// this() in a lambda whose receiver its call can't infer: K2's
		// receiver is a type variable, which an extension on a type
		// parameter can't take, so the standard library's
		// DeepRecursiveFunction<T, R>.invoke(value: T) is called, without
		// its argument (pcla/stubTypes/stubTypeReceiverRestriction.kt).
		{"this() of a receiver its call can't infer", `
fun <T> T.extension() {}
fun <R> b(lambda: R.(List<R>) -> Unit) {}
fun test5() {
    operator fun <T> T.invoke(): T = this
    b {
        this().extension()
    }
    b {
        this()
    }
}
`, Options{}, []string{"10:CANNOT_INFER_PARAMETER_TYPE", "10:CANNOT_INFER_RECEIVER_PARAMETER_TYPE", "10:NO_VALUE_FOR_PARAMETER", "6:CANNOT_INFER_PARAMETER_TYPE", "6:CANNOT_INFER_RECEIVER_PARAMETER_TYPE",
			"7:CANNOT_INFER_PARAMETER_TYPE", "7:CANNOT_INFER_PARAMETER_TYPE", "7:CANNOT_INFER_RECEIVER_PARAMETER_TYPE", "7:NO_VALUE_FOR_PARAMETER", "9:CANNOT_INFER_PARAMETER_TYPE", "9:CANNOT_INFER_RECEIVER_PARAMETER_TYPE"}},
		// A lambda checked after one that ends with a builder's call, of
		// a parameter whose type has the variable that call's result
		// gives: K2 checks it with the variable open, so an extension's
		// receiver that contradicts it doesn't fit, as well as the
		// extension, but not after a lambda whose result is proper
		// (pcla/multiLambdaRestriction.kt).
		{"wrong receiver of a lambda's parameter after a builder's lambda", `
fun List<Int>.myExt() {}
fun <R> b(first: () -> List<R>, second: (List<R>) -> Unit) {}
fun test() {
    b(
        first = { buildList { add("") } },
        second = { it.myExt() }
    )
    b(first = { buildList { add("") } }) { l -> l.myExt() }
    b(first = { listOf("") }, second = { it.myExt() })
}
`, Options{}, []string{"10:UNRESOLVED_REFERENCE_WRONG_RECEIVER", "7:ARGUMENT_TYPE_MISMATCH", "7:UNRESOLVED_REFERENCE_WRONG_RECEIVER", "9:ARGUMENT_TYPE_MISMATCH", "9:UNRESOLVED_REFERENCE_WRONG_RECEIVER"}},
		// A lambda for a variable whose function-typed bounds are one
		// shape, one of them suspend, is suspend: it takes the Int as
		// it, which isn't unresolved
		// (postponedArgumentsAnalysis/suspendFunctionsAfter.kt).
		//
		// The variable is then fixed to the lambdas' suspend type, out of
		// a declared bound that isn't suspend, UPPER_BOUND_VIOLATED, but
		// within the expected type.
		{"lambda for suspend and plain function-typed bounds", `
fun <K> id(x: K): K = x
fun <T : suspend (Int) -> Unit, K : T> takeSuspend(x: T, y: K) = x
fun <T : (Int) -> Unit, K : T> takeSimpleFunction(x: T, y: K) = x
fun main() {
    val x1: suspend (Int) -> Unit = takeSuspend(id { it }, { x -> x })
    val x2: (Int) -> Unit = takeSuspend(id { it }, { x -> x })
    val x3: suspend (Int) -> Unit = takeSimpleFunction(id { it }, { x -> x })
}
`, Options{}, []string{"7:ARGUMENT_TYPE_MISMATCH", "7:INITIALIZER_TYPE_MISMATCH", "8:ARGUMENT_TYPE_MISMATCH", "8:ARGUMENT_TYPE_MISMATCH", "8:UPPER_BOUND_VIOLATED"}},
		// A generic extension's call whose receiver it can't take, the
		// result of a lambda inferred with the call it is passed to: K2
		// reports the receiver as that call's argument too, but not of
		// a lambda whose result type is known, nor of a call with type
		// arguments (inference/ComplexGenericTypeMismatchInGenericLambdaReturnPosition.kt,
		// KT-73051).
		{"wrong receiver of a lambda's result", `
interface Owner<O>
interface Box<B>
interface Pack<P>
fun <C> create(lambda: () -> C): C = null!!
fun plain(lambda: () -> Any) {}
fun <U> Owner<Pack<U>>.unpack(): U = null!!
fun test(o: Owner<Box<Any>>, b: Boolean) {
    create<Any> { o.unpack() }
    run { o.unpack() }
    create<Any> { if (b) o.unpack() else null!! }
    create<Any> { return@create o.unpack() }
    plain { o.unpack() }
    create<Any> { o.unpack<Any>() }
    o.unpack()
}
`, Options{}, []string{"10:ARGUMENT_TYPE_MISMATCH", "10:CANNOT_INFER_PARAMETER_TYPE", "10:CANNOT_INFER_PARAMETER_TYPE", "10:UNRESOLVED_REFERENCE_WRONG_RECEIVER",
			"11:ARGUMENT_TYPE_MISMATCH", "11:CANNOT_INFER_PARAMETER_TYPE", "11:UNRESOLVED_REFERENCE_WRONG_RECEIVER",
			"12:ARGUMENT_TYPE_MISMATCH", "12:CANNOT_INFER_PARAMETER_TYPE", "12:UNRESOLVED_REFERENCE_WRONG_RECEIVER",
			"13:CANNOT_INFER_PARAMETER_TYPE", "13:UNRESOLVED_REFERENCE_WRONG_RECEIVER",
			"14:UNRESOLVED_REFERENCE_WRONG_RECEIVER", "15:CANNOT_INFER_PARAMETER_TYPE", "15:UNRESOLVED_REFERENCE_WRONG_RECEIVER",
			"9:ARGUMENT_TYPE_MISMATCH", "9:CANNOT_INFER_PARAMETER_TYPE", "9:UNRESOLVED_REFERENCE_WRONG_RECEIVER"}},
		// An ambiguous call's generic argument whose variables only its
		// lambda's result would infer: K2 completes it on its own, its
		// variables uninferred, and reports no ambiguity, as the
		// argument's type is an error; a collection literal is
		// ambiguous all the same, and its lambda, whose return type's
		// variable isn't inferred, is CANNOT_INFER_IT_PARAMETER_TYPE
		// (collectionLiterals/multipleOverloads/lambdaInCL.kt).
		{"ambiguous call of a lambda's uninferred argument", `
class LambdaCollection<T> {
    companion object {
        operator fun <T> of(vararg block: () -> LambdaCollection<T>) = LambdaCollection<T>()
    }
}
fun f1(x: LambdaCollection<Int>) { }
fun f1(x: LambdaCollection<String>) { }
fun <T> g(vararg block: () -> LambdaCollection<T>) = LambdaCollection<T>()

fun test() {
    f1(LambdaCollection.of({ LambdaCollection() }))
    f1([{ LambdaCollection() }])
    f1(g({ LambdaCollection() }))
    f1(g({ LambdaCollection<Int>() }))
}
`, Options{Features: langfeat.Set(0).With(langfeat.CollectionLiterals, true)}, []string{
			"12:CANNOT_INFER_PARAMETER_TYPE", "12:CANNOT_INFER_PARAMETER_TYPE", "13:CANNOT_INFER_IT_PARAMETER_TYPE",
			"13:CANNOT_INFER_PARAMETER_TYPE", "13:CANNOT_INFER_PARAMETER_TYPE", "13:OVERLOAD_RESOLUTION_AMBIGUITY",
			"14:CANNOT_INFER_PARAMETER_TYPE", "14:CANNOT_INFER_PARAMETER_TYPE"}},
		// A lambda passed for a type parameter whose result has a
		// variable that isn't inferred: K2's variable of the lambda's
		// return type isn't inferred either, and is reported at the
		// lambda, CANNOT_INFER_IT_PARAMETER_TYPE, also where an expected
		// type infers the type parameter.
		{"lambda whose result's variable isn't inferred", `
class LambdaCollection<T>
fun <T> id(t: T): T = t
fun <T> idv(vararg t: T): T = t[0]
fun test() {
    id { undefined() }
    id { LambdaCollection() }
    id { emptyList() }
    idv({ emptyList() })
    id { x: Int -> emptyList() }
    id(fun() = emptyList())
    id { 1; emptyList() }
    val q: Any = id { emptyList() }
    id({ emptyList() }).toString()
}
`, Options{}, []string{
			"10:CANNOT_INFER_IT_PARAMETER_TYPE", "10:CANNOT_INFER_PARAMETER_TYPE", "10:CANNOT_INFER_PARAMETER_TYPE",
			"11:CANNOT_INFER_IT_PARAMETER_TYPE", "11:CANNOT_INFER_PARAMETER_TYPE", "11:CANNOT_INFER_PARAMETER_TYPE",
			"12:CANNOT_INFER_IT_PARAMETER_TYPE", "12:CANNOT_INFER_PARAMETER_TYPE", "12:CANNOT_INFER_PARAMETER_TYPE",
			"13:CANNOT_INFER_IT_PARAMETER_TYPE", "13:CANNOT_INFER_PARAMETER_TYPE", "14:CANNOT_INFER_IT_PARAMETER_TYPE",
			"14:CANNOT_INFER_PARAMETER_TYPE", "14:CANNOT_INFER_PARAMETER_TYPE", "6:CANNOT_INFER_PARAMETER_TYPE",
			"6:UNRESOLVED_REFERENCE", "7:CANNOT_INFER_IT_PARAMETER_TYPE", "7:CANNOT_INFER_PARAMETER_TYPE",
			"7:CANNOT_INFER_PARAMETER_TYPE", "8:CANNOT_INFER_IT_PARAMETER_TYPE", "8:CANNOT_INFER_PARAMETER_TYPE",
			"8:CANNOT_INFER_PARAMETER_TYPE", "9:CANNOT_INFER_IT_PARAMETER_TYPE", "9:CANNOT_INFER_PARAMETER_TYPE",
			"9:CANNOT_INFER_PARAMETER_TYPE"}},
		// x += v for a val MutableList<Set<E>> x, whose plusAssign of an
		// element and of a collection both take v's Set, an ambiguity K2
		// doesn't report where v's type is an error: it takes
		// x = x + v, whose plus of a collection is more specific, and
		// reports the reassignment and its mismatch
		// (contextSensitiveResolutionUsingExpectedType/
		// alignmentWithCollectionLiterals/kt83304mutableCollectionOperators.kt).
		{"+= whose plusAssign is ambiguous through an error argument", `
enum class Something { A, B }
fun test() {
    val l = mutableListOf<Set<Something>>()
    l += setOf(A)
    var m = mutableListOf<Set<Something>>()
    m += setOf(A)
    l += setOf(undefined)
    l += emptySet()
    l += setOf()
    val n = mutableListOf<Something>()
    n += listOf(A)
}
`, Options{Features: langfeat.Set(0).With(langfeat.ContextSensitiveResolutionUsingExpectedType, true)}, []string{
			"10:ASSIGNMENT_TYPE_MISMATCH", "10:VAL_REASSIGNMENT", "5:ASSIGNMENT_TYPE_MISMATCH", "5:UNRESOLVED_REFERENCE",
			"5:VAL_REASSIGNMENT", "7:ASSIGNMENT_TYPE_MISMATCH", "7:UNRESOLVED_REFERENCE", "8:ASSIGNMENT_TYPE_MISMATCH",
			"8:UNRESOLVED_REFERENCE", "8:VAL_REASSIGNMENT", "9:ASSIGNMENT_TYPE_MISMATCH", "9:VAL_REASSIGNMENT"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := checkErrorNamesWith(t, tc.src, tc.opts); strings.Join(got, " ") != strings.Join(tc.want, " ") {
				t.Errorf("got  %v\nwant %v", got, tc.want)
			}
		})
	}
}
