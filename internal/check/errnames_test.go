package check

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/barteo/kotlin-compiler-go/internal/classpath"
	"github.com/barteo/kotlin-compiler-go/internal/syntax"
)

// checkErrorNames checks src against the standard library and returns its
// errors, one "line:NAME" each, sorted.
func checkErrorNames(t *testing.T, src string) []string {
	t.Helper()
	return checkErrors(t, src, false)
}

// checkErrors is checkErrorNames, with each error's column too if cols
// is set: line:col:NAME.
func checkErrors(t *testing.T, src string, cols bool) []string {
	t.Helper()
	lib, err := classpath.FindStdlib()
	if err != nil {
		t.Skip(err)
	}
	jdk, err := classpath.FindJDK()
	if err != nil {
		t.Skip(err)
	}
	cp, err := classpath.Open(jdk, []string{lib})
	if err != nil {
		t.Fatal(err)
	}
	f, errs := syntax.Parse("t.kt", src)
	if len(errs) > 0 {
		t.Fatal(errs[0])
	}
	ds, err := CheckOptions(context.Background(), []*syntax.File{f}, NewLibrary(cp), 1, nil, Options{})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, d := range ds {
		switch {
		case d.IsWarning():
		case cols:
			got = append(got, fmt.Sprintf("%d:%d:%s", d.Pos.Line, d.Pos.Col, d.Name))
		default:
			got = append(got, fmt.Sprintf("%d:%s", d.Pos.Line, d.Name))
		}
	}
	sort.Strings(got)
	return got
}

// TestErrorNames checks that errors carry the names kotlinc reports them
// by, where kc once named them otherwise.
func TestErrorNames(t *testing.T) {
	for _, tc := range []struct {
		name, src string
		want      []string
	}{
		// An annotation as an annotation's argument, which kotlinc's
		// grammar takes for an annotated expression without its
		// expression: a syntax error after it, and
		// ANNOTATION_USED_AS_ANNOTATION_ARGUMENT on it, as an argument,
		// an array literal's element or an arrayOf argument.
		{"annotations as annotation arguments", `
annotation class X(val value: Y, val y: Y)
annotation class W(val value: Array<Y>)
annotation class Y()
@X(@Y(), y = Y())
fun f1() {}
@W([@Y])
fun f2() {}
@W(arrayOf(@Y()))
fun f3() {}
@W(arrayOf(Y()))
fun f4() {}
`, []string{"5:ANNOTATION_USED_AS_ANNOTATION_ARGUMENT", "5:SYNTAX", "7:ANNOTATION_USED_AS_ANNOTATION_ARGUMENT", "7:SYNTAX", "9:ANNOTATION_USED_AS_ANNOTATION_ARGUMENT", "9:SYNTAX"}},
		// A call no candidate of several takes as many arguments, one of
		// them of the error type: as K2, only the argument is reported,
		// but with one candidate the missing argument is too.
		{"overloads with an argument of the error type", `
fun g(x: Int, y: Int) = 1
fun g(x: String, y: Int) = 1
fun h(x: Int, y: Int) = 1
val a = g(c)
val b = g(c, 1, 2)
val d = g(1)
val e = h(c)
`, []string{"5:UNRESOLVED_REFERENCE", "6:UNRESOLVED_REFERENCE", "7:NONE_APPLICABLE", "7:NO_VALUE_FOR_PARAMETER", "8:NO_VALUE_FOR_PARAMETER", "8:UNRESOLVED_REFERENCE"}},
		// A class type with an unresolved argument keeps its class, as
		// in K2: the members of its values resolve, or are unresolved,
		// and a call it's passed to infers the type.
		{"class types with unresolved arguments", `
class Bar<S>
fun <T> id(x: T) = x
fun t(q: Bar<Err>, r: List<Err>) {
    val a = id(q)
    val b = id(r)
    q.foo()
    r.size
}
`, []string{"4:UNRESOLVED_REFERENCE", "4:UNRESOLVED_REFERENCE", "7:UNRESOLVED_REFERENCE"}},
		// A property whose type is being inferred, called in its own
		// initializer: as K2, for which it's an error type, without an
		// invoke, not the recursion.
		{"properties called in their own initializers", `
class C {
    val h = C().h()
    val i = i()
}
`, []string{"3:FUNCTION_EXPECTED", "4:UNRESOLVED_REFERENCE"}},
		// A call on an unresolved receiver of an extension whose
		// receiver's type is a class's: as K2, it resolves, without its
		// own errors, to a value of its type.
		{"extension calls on unresolved receivers", `
fun Any.foo1(): (i: Int) -> Unit = {}
fun Any.foo2(x: Int): String = ""
fun t() {
    a.foo1()("1")
    a.foo2("")
    a.foo2(1).zzz
}
`, []string{"5:ARGUMENT_TYPE_MISMATCH", "5:UNRESOLVED_REFERENCE", "6:UNRESOLVED_REFERENCE", "7:UNRESOLVED_REFERENCE", "7:UNRESOLVED_REFERENCE"}},
		// Such a call made safe: as K2's, it is nullable whatever its
		// receiver, Boolean? here.
		{"safe extension calls on unresolved receivers", `
fun Any.ab(): Boolean = true
fun t() {
    val z: Boolean = aaa?.ab()
}
`, []string{"4:UNRESOLVED_REFERENCE", "4:INITIALIZER_TYPE_MISMATCH"}},
		// A lambda for a parameter of a class type with the call's
		// variables, which no function type is a subtype of: as K2,
		// the lambda's mismatch, and the variables it leaves uninferred.
		{"lambdas for generic class types", `
class A<T, R>
fun <T, R> foo(a: A<T, R>) = a
fun <T> f(a: List<T>) = a
fun t() {
    foo { 1 }
    f({ 1 })
    val x: A<Int, Int> = foo { 1 }
}
`, []string{"6:ARGUMENT_TYPE_MISMATCH", "6:CANNOT_INFER_PARAMETER_TYPE", "6:CANNOT_INFER_PARAMETER_TYPE", "7:ARGUMENT_TYPE_MISMATCH", "7:CANNOT_INFER_PARAMETER_TYPE", "8:ARGUMENT_TYPE_MISMATCH"}},
		// An implicit invoke of overloads that take the arguments
		// equally, none an operator: as K2, none is applicable.
		{"invoke of overloads that aren't operators", `
fun Int.invoke(i: Int, a: Any) {}
fun Int.invoke(a: Any, i: Int) {}
fun foo(i: Int) {
    i(1, 1)
}
`, []string{"5:NONE_APPLICABLE"}},
		// A destructuring declaration whose componentN doesn't resolve
		// to an operator call that infers: K2's COMPONENT_FUNCTION_MISSING,
		// of another receiver, with a type parameter only its result
		// would infer, or of conflicting overloads that aren't operators.
		{"component functions that don't resolve", `
class MyClass
class SomeClass
class X
class MyClass2
operator fun SomeClass.component1() {}
operator fun SomeClass.component2() {}
operator fun <T> X.component1(): T = TODO()
fun MyClass2.component1() = 1.2
fun MyClass2.component1() = 1.3
fun test(mc2: MyClass2) {
    val (o3, o4) = MyClass()
    val (y) = X()
    val (c) = mc2
}
`, []string{"10:CONFLICTING_OVERLOADS", "12:COMPONENT_FUNCTION_MISSING", "12:COMPONENT_FUNCTION_MISSING", "13:COMPONENT_FUNCTION_MISSING", "14:COMPONENT_FUNCTION_MISSING", "9:CONFLICTING_OVERLOADS"}},
		// A return that can't leave the function it names, from a local
		// function or an object: as K2, its value is checked against
		// the function's return type, the inferred one too.
		{"returns that aren't allowed", `
interface ClassData
fun f(): String {
    val o = object { init { if (true) return 0 } }
    fun g() { return@f }
    fun h() { return@f "" }
    return ""
}
fun g() = object : ClassData {
    init { if (true) return 0 }
}
fun <T> run(f: () -> T) = f()
fun h() = run {
    fun k() { return@h }
    1
}
fun n() = run {
    fun k() { return@n 1 }
    1
}
`, []string{"10:RETURN_NOT_ALLOWED", "10:RETURN_TYPE_MISMATCH", "14:RETURN_NOT_ALLOWED", "14:RETURN_TYPE_MISMATCH", "18:RETURN_NOT_ALLOWED", "4:RETURN_NOT_ALLOWED", "4:RETURN_TYPE_MISMATCH", "5:RETURN_NOT_ALLOWED", "5:RETURN_TYPE_MISMATCH", "6:RETURN_NOT_ALLOWED"}},
		// A lambda's parameter whose type nothing infers, called: as K2,
		// for which it's an error type without an invoke, unresolved.
		{"lambda parameters of uninferred types called", `
fun callAny(arg: Any?) {}
fun t() {
    callAny { e -> e() }
}
`, []string{"4:CANNOT_INFER_VALUE_PARAMETER_TYPE", "4:UNRESOLVED_REFERENCE"}},
		// A generic call that only an unresolved receiver or argument
		// would infer: K2 reports the type parameters it can't infer,
		// all of them for the receiver, on a receiver as written or
		// infix, and of listOf(T) and listOf(vararg T), the first, the
		// most specific.
		{"calls on unresolved receivers and arguments", `
class Foo
fun <A, B> A.ext(b: B) = b
fun t(foo: Foo) {
    zz.ext(1)
    foo.bar() to foo
    val d = listOf(foo.bar())
    val e = setOf(zz)
}
`, []string{"5:CANNOT_INFER_PARAMETER_TYPE", "5:CANNOT_INFER_PARAMETER_TYPE", "5:UNRESOLVED_REFERENCE", "6:CANNOT_INFER_PARAMETER_TYPE", "6:CANNOT_INFER_PARAMETER_TYPE", "6:UNRESOLVED_REFERENCE", "7:CANNOT_INFER_PARAMETER_TYPE", "7:UNRESOLVED_REFERENCE", "8:CANNOT_INFER_PARAMETER_TYPE", "8:UNRESOLVED_REFERENCE"}},
		// A member that isn't found on a receiver of an intersection
		// type: K2 counts the default imports' extensions of that name
		// as candidates that don't take the receiver, NONE_APPLICABLE,
		// where for other types it reports the name unresolved.
		{"intersection receivers", `
interface A
interface B
class C1 : A, B
class C2 : A, B
fun f(x: Any, y: Boolean) {
    val z = if (y) "" else 1
    z.lastIndex
    if (x is Comparable<*> && x is java.io.Serializable) {
        x.uppercase()
    }
    var w = if (y) C1() else C2()
    w.count()
    w += 1
    w++
    x.uppercase()
}
`, []string{"10:NONE_APPLICABLE", "13:NONE_APPLICABLE", "14:NONE_APPLICABLE", "15:NONE_APPLICABLE", "16:UNRESOLVED_REFERENCE", "8:NONE_APPLICABLE"}},
		// lateinit on an extension property, which has no field, is
		// INAPPLICABLE_LATEINIT_MODIFIER, not a lack of accessors.
		{"lateinit extension properties", `
lateinit var Any.x: String
class B { lateinit var Any.y: String }
lateinit val Any.z: String
lateinit var Any.w: String
    get() = ""
    set(v) {}
`, []string{"2:INAPPLICABLE_LATEINIT_MODIFIER", "3:INAPPLICABLE_LATEINIT_MODIFIER", "4:INAPPLICABLE_LATEINIT_MODIFIER", "4:INAPPLICABLE_LATEINIT_MODIFIER", "5:INAPPLICABLE_LATEINIT_MODIFIER", "5:INAPPLICABLE_LATEINIT_MODIFIER"}},
		// A local class's member whose type is inferred from its body,
		// used in its own header's annotations, runs into its type's
		// resolution in K2; a top-level one, or one typed by its
		// initializer, doesn't.
		{"recursive annotation arguments in local classes", `
annotation class Anno(val number: Int)
fun local() {
    class L {
        @Anno(f(1))
        fun f(@Anno(f(2)) p: Int = 0) = 1
        @Anno(p)
        val p get() = 2
        @Anno(q)
        val q = 3
        val @receiver:Anno(4.r) Int.r get() = 4
    }
}
@Anno(g(1))
fun g(x: Int) = x
`, []string{"11:ANNOTATION_ARGUMENT_MUST_BE_CONST", "11:TYPECHECKER_HAS_RUN_INTO_RECURSIVE_PROBLEM",
			"14:ANNOTATION_ARGUMENT_MUST_BE_CONST", "5:ANNOTATION_ARGUMENT_MUST_BE_CONST", "5:TYPECHECKER_HAS_RUN_INTO_RECURSIVE_PROBLEM",
			"6:ANNOTATION_ARGUMENT_MUST_BE_CONST", "6:TYPECHECKER_HAS_RUN_INTO_RECURSIVE_PROBLEM",
			"7:ANNOTATION_ARGUMENT_MUST_BE_CONST", "7:TYPECHECKER_HAS_RUN_INTO_RECURSIVE_PROBLEM", "9:NON_CONST_VAL_USED_IN_CONSTANT_EXPRESSION"}},
		// A lambda whose extension receiver is a type parameter that
		// isn't inferred can't have its receiver inferred; in a builder's
		// lambda, neither can a lambda whose result is its untyped
		// parameter's.
		{"lambda cannot-infer names", `
class Controller<K>
fun <T1> generate1(lambda: T1.(Controller<T1>) -> Unit): T1 = TODO()
fun consume(f: Controller<String>) {}
fun <R> b(lambda: R.(List<R>) -> Unit) {}
class Box<T> { fun put(t: T) {} }
fun <T> buildBox(f: Box<T>.() -> Unit): Box<T> = Box()
fun main() {
    generate1 { consume(it) }
    b { }
    buildBox {
        { p -> 42 }
        { p -> p }
        { p -> p.length }
        put(1)
    }
    val top = { p -> p }
}
`, []string{"10:CANNOT_INFER_PARAMETER_TYPE", "10:CANNOT_INFER_RECEIVER_PARAMETER_TYPE",
			"12:VALUE_PARAMETER_WITHOUT_EXPLICIT_TYPE", "13:CANNOT_INFER_IT_PARAMETER_TYPE", "13:VALUE_PARAMETER_WITHOUT_EXPLICIT_TYPE",
			"14:CANNOT_INFER_IT_PARAMETER_TYPE", "14:VALUE_PARAMETER_WITHOUT_EXPLICIT_TYPE", "17:VALUE_PARAMETER_WITHOUT_EXPLICIT_TYPE",
			"9:CANNOT_INFER_PARAMETER_TYPE", "9:CANNOT_INFER_RECEIVER_PARAMETER_TYPE"}},
		// The invoke of a reference on a star-projected receiver type
		// takes the projection's capture, which nothing can be passed for.
		{"projected reference invoke", `
class Foo<T : Number>(var x: T) { fun set(y: T) {} }
fun <T : Number> Foo<T>.setX(y: T): T = y
fun <K> id(x: K) = x
fun test(foo: Foo<Float>, f: (Foo<Float>, Int) -> Unit) {
    val r = Foo<*>::setX
    r.invoke(foo, 1)
    id(Foo<*>::set).invoke(foo, 1)
    f.invoke(foo, "")
}
`, []string{"7:MEMBER_PROJECTED_OUT", "8:MEMBER_PROJECTED_OUT", "9:ARGUMENT_TYPE_MISMATCH"}},
		// Declaration checks kotlinc reports apart: an abstract
		// property's initializer and accessor, each bound in a cycle, a
		// contract's read of a property of an inferred type, and the
		// iterator of a range that doesn't resolve.
		{"declaration check names", `
import kotlin.contracts.*
abstract class A {
    abstract val e3: Int = 0; get() = 1
    abstract var c3: Int = 0; set(v) {}
}
class B<T, F, E, K> where T : F?, F : E, E : F, E : K, K : E
@OptIn(ExperimentalContracts::class)
object O { val kind = InvocationKind.EXACTLY_ONCE }
@OptIn(ExperimentalContracts::class)
inline fun f(block: () -> Unit) {
    contract { callsInPlace(block, O.kind) }
    block()
}
fun g() {
    for (j in collection) {}
    for (j in unknown(1)) {}
}
`, []string{"12:ERROR_IN_CONTRACT_DESCRIPTION", "12:INFERENCE_ERROR", "16:ITERATOR_AMBIGUITY", "16:UNRESOLVED_REFERENCE",
			"17:ITERATOR_AMBIGUITY", "17:UNRESOLVED_REFERENCE", // the standard library's iterator()s all take an error type
			"4:ABSTRACT_PROPERTY_WITH_GETTER", "4:ABSTRACT_PROPERTY_WITH_INITIALIZER", "5:ABSTRACT_PROPERTY_WITH_INITIALIZER", "5:ABSTRACT_PROPERTY_WITH_SETTER",
			"7:CYCLIC_GENERIC_UPPER_BOUND", "7:CYCLIC_GENERIC_UPPER_BOUND", "7:CYCLIC_GENERIC_UPPER_BOUND", "7:CYCLIC_GENERIC_UPPER_BOUND"}},
		// K2's common supertype of an if's, a when's, a try's or an
		// elvis's sides leaves out an error type where another is known.
		{"joins with unresolved sides", `
fun a(b: Boolean): String? = if (b) arrayOf(1) else XYZ
fun c(s: String): String? = when (s) { "a" -> XYZ; "b" -> 1; else -> ABC }
fun d(): String? = try { 1 } catch (e: Exception) { XYZ }
fun e(n: Int?): String? = n ?: XYZ
fun f(): String = XYZ ?: 1
fun g(b: Boolean) = if (b) throw Exception() else XYZ
fun h(s: String) = when (s) { "a" -> XYZ; else -> ABC }
fun i(): Int? { val w = XYZ.value ?: return null; return w.get() }
`, []string{"2:RETURN_TYPE_MISMATCH", "2:UNRESOLVED_REFERENCE", "3:RETURN_TYPE_MISMATCH", "3:UNRESOLVED_REFERENCE", "3:UNRESOLVED_REFERENCE",
			"4:RETURN_TYPE_MISMATCH", "4:UNRESOLVED_REFERENCE", "5:RETURN_TYPE_MISMATCH", "5:UNRESOLVED_REFERENCE",
			"6:UNRESOLVED_REFERENCE", "6:RETURN_TYPE_MISMATCH", "7:IMPLICIT_NOTHING_RETURN_TYPE", "7:UNRESOLVED_REFERENCE",
			"8:UNRESOLVED_REFERENCE", "8:UNRESOLVED_REFERENCE", "9:UNRESOLVED_REFERENCE"}},
		// A lambda a function returns whose results are Unit, where the
		// expected result isn't, mismatches as a whole too: K2 gives it a
		// function type that returns Unit.
		{"lambdas returned with Unit results", `
fun a(): () -> Int { return { println() } }
fun b(): (() -> Unit) -> Int = { l1 -> l1() }
fun c(): () -> Int { return l@{ return@l println() } }
fun d(): () -> Int { return { "" } }
fun e(): () -> Int { return l@{ if (true) return@l 1; println() } }
fun f() { val x: () -> Int = { println() } }
fun g(): () -> Any { return { println() } }
`, []string{"2:RETURN_TYPE_MISMATCH", "2:RETURN_TYPE_MISMATCH", "3:RETURN_TYPE_MISMATCH", "3:RETURN_TYPE_MISMATCH",
			"4:RETURN_TYPE_MISMATCH", "4:RETURN_TYPE_MISMATCH", "5:RETURN_TYPE_MISMATCH", "6:RETURN_TYPE_MISMATCH", "7:RETURN_TYPE_MISMATCH"}},
		// K2 expects of an anonymous function that ends a lambda whose
		// result is a variable a non-suspend function type, () -> ???
		// (KT-58055), unless the variable's bound is a function type.
		{"anonymous suspend functions as lambdas' results", `
fun <T> produce(arg: () -> T): T = arg()
fun a() = produce {
    suspend fun() {}
}
fun b() { val y: Any = produce { suspend fun(): Int = 1 } }
fun c() { val x: suspend () -> Unit = produce { suspend fun() {} } }
fun d() { produce<suspend () -> Unit> { suspend fun() {} } }
fun e() { produce { fun() {} } }
`, []string{"3:CANNOT_INFER_PARAMETER_TYPE", "4:ANONYMOUS_SUSPEND_FUNCTION", "4:RETURN_TYPE_MISMATCH",
			"6:ANONYMOUS_SUSPEND_FUNCTION", "6:RETURN_TYPE_MISMATCH", "7:ANONYMOUS_SUSPEND_FUNCTION", "8:ANONYMOUS_SUSPEND_FUNCTION"}},
		// Any's members are Kotlin's, whose parameters calls may name.
		{"named arguments of Any's members", `
fun f(a: Any, s: String) = a.equals(other = s) && a.toString(x = 1) == "" && s.hashCode(y = 2) == 0
`, []string{"2:NAMED_PARAMETER_NOT_FOUND", "2:NAMED_PARAMETER_NOT_FOUND"}},
		// Kotlin/JS's dynamic, Nothing..Any? to K2: a when over it must
		// cover null, and a type argument inferred as it is unsupported.
		{"dynamic subjects and inferred type arguments", `
fun subject(): dynamic = null
fun <T> parse(s: String): T = TODO()
fun f(b: Boolean, s: String): dynamic {
    val a = when (subject()) { is Any -> "" }
    val n = when (subject()) { is Any? -> "" }
    val m = when (subject()) { is Any -> ""; null -> "" }
    return if (b) throw IllegalStateException() else parse(s)
}
fun g(s: String): String = parse(s)
`, []string{"2:UNSUPPORTED", "4:UNSUPPORTED", "5:NO_ELSE_IN_WHEN", "8:UNSUPPORTED"}},
		// As kotlinc (until KT-66754), only an object whose superclass is
		// the class it is nested in can't name itself in that
		// superclass's constructor call; any other can't use its this.
		{"objects that use themselves in their superclass's constructor calls", `
open class K(val o: Any)
open class Outer(val p: Int) {
    companion object : Outer(p)
    object Nested : Outer(Nested.p)
}
class A { companion object : K(A) }
class B { companion object Key : K(Key.o) }
object O : K(O.o)
class G { companion object : K(this) }
class H { companion object : K(o) }
object P : K(this.o)
`, []string{"4:SELF_CALL_IN_NESTED_OBJECT_CONSTRUCTOR_ERROR", "5:SELF_CALL_IN_NESTED_OBJECT_CONSTRUCTOR_ERROR",
			"10:INSTANCE_ACCESS_BEFORE_SUPER_CALL", "11:INSTANCE_ACCESS_BEFORE_SUPER_CALL", "12:INSTANCE_ACCESS_BEFORE_SUPER_CALL"}},
		{"lambdas and anonymous functions that don't fit their expected types", `
fun produceSuspend(f: () -> suspend () -> Unit) {}
fun produce(): suspend () -> Unit = fun () {}
fun foo1(f: (Int) -> String) {}
var f14: Function<Int> = { "" }
var v: (Int) -> Unit = {}
val a0: () -> Int = fun(): String = "1"
val a1: () -> Int = fun(): String { return "1" }
val f6: () -> Int = { it: Any -> "" }
fun r1(): (Int) -> Unit = { -> }
fun t() {
    produceSuspend { fun() {} }
    f14 = { "" }
    v = { -> }
    foo1 { x, y -> 42 }
    foo1(fun(): String = "1")
}
`, []string{"3:RETURN_TYPE_MISMATCH", "5:RETURN_TYPE_MISMATCH", "7:RETURN_TYPE_MISMATCH", "8:RETURN_TYPE_MISMATCH", "9:INITIALIZER_TYPE_MISMATCH", "10:RETURN_TYPE_MISMATCH",
			"12:RETURN_TYPE_MISMATCH", "13:RETURN_TYPE_MISMATCH", "14:ASSIGNMENT_TYPE_MISMATCH",
			"15:ARGUMENT_TYPE_MISMATCH", "15:CANNOT_INFER_VALUE_PARAMETER_TYPE", "15:RETURN_TYPE_MISMATCH", "16:ARGUMENT_TYPE_MISMATCH"}},
		// The visibility of an intersection override: of abstract
		// interface members, the most visible of theirs, which protected
		// and internal lack; of one implementation, its own, which can't
		// be protected for an internal abstract member.
		{"intersection overrides' visibilities", `
interface J1 { internal val x: Int }
interface J2 { protected val x: Int }
abstract class C1 : J1, J2
open class A2 { protected val v: Int = 1 }
interface I22 { internal val v: Int }
abstract class B22 : A2(), I22
interface J3 { val x: Int }
abstract class C3 : J1, J2, J3
`, []string{"2:WRONG_MODIFIER_CONTAINING_DECLARATION", "3:WRONG_MODIFIER_CONTAINING_DECLARATION", "4:CANNOT_INFER_VISIBILITY",
			"6:WRONG_MODIFIER_CONTAINING_DECLARATION", "7:CANNOT_CHANGE_ACCESS_PRIVILEGE"}},
		// As K2, an unsafe call of a number's operator function has its
		// result's type, which a lambda that ends with it returns: no
		// CANNOT_INFER_PARAMETER_TYPE for with's R.
		{"unsafe calls of numbers' operators", `
fun t(x: Int?, s: String, b: Byte?) {
    with(s) { x.inc() }
    with(s) { x.plus(1) }
    with(s) { x + 1 }
    with(s) { -x }
    val i: Int = x.dec()
    val j: Int = -b
}
`, []string{"3:UNSAFE_CALL", "4:UNSAFE_CALL", "5:UNSAFE_OPERATOR_CALL", "6:UNSAFE_CALL", "7:UNSAFE_CALL", "8:UNSAFE_CALL"}},
		{"lambda parameters past a function type's receiver", `
fun takeLambda1(f: String.() -> String) {}
fun takeLambda2(f: String.(String) -> String) {}
val x1: String.(String) -> String = { str, str2 -> "this" }
val w4: String.() -> String = { x: String, y -> "" }
fun foo(f: (Int) -> Int) {}
fun t() {
    takeLambda2 { str, str2 -> "this" }
    takeLambda1 { x -> "x" }
    foo { x, y -> y.length }
}
`, []string{"5:CANNOT_INFER_VALUE_PARAMETER_TYPE", "5:INITIALIZER_TYPE_MISMATCH", "8:ARGUMENT_TYPE_MISMATCH", "8:CANNOT_INFER_VALUE_PARAMETER_TYPE",
			"9:ARGUMENT_TYPE_MISMATCH", "9:CANNOT_INFER_VALUE_PARAMETER_TYPE",
			"10:ARGUMENT_TYPE_MISMATCH", "10:CANNOT_INFER_VALUE_PARAMETER_TYPE", "10:UNRESOLVED_REFERENCE"}},
		{"generic call whose argument's constraint doesn't hold", `
interface A<T>
class Inv<T>
fun <T: Any> doA(i: A<T?>) {}
fun <T: Any> g(i: A<T?>, b: T) {}
fun <T> foo(array: Array<Array<T>>): Array<Array<T>> = array
fun <T> n(a: Inv<Inv<T>>): T = null!!
fun test(inv: A<Int>, array: Array<Array<out Int>>, i3: Inv<Inv<out Int>>) {
    doA(inv)
    g(inv, 1)
    g(inv, "")
    foo(array)
    val f: Array<out Array<out Int>> = foo(array)
    val s: String = n(i3)
}
`, []string{"9:CANNOT_INFER_PARAMETER_TYPE", "9:ARGUMENT_TYPE_MISMATCH", "10:ARGUMENT_TYPE_MISMATCH", "11:ARGUMENT_TYPE_MISMATCH",
			"12:CANNOT_INFER_PARAMETER_TYPE", "12:ARGUMENT_TYPE_MISMATCH", "13:ARGUMENT_TYPE_MISMATCH", "14:ARGUMENT_TYPE_MISMATCH"}},
		{"infix and operator calls of candidates without the modifier", `
class Example {
    fun minus(other: Example) = 0
    fun div(other: Example) = 0
}
operator infix fun Example.minus(other: Example) = ""
fun Example.div(other: Example) = ""
fun Example.rem(other: Example) = ""
fun consumeString(s: String) {}
fun a(a: Example, b: Example, xs: List<Int>) {
    consumeString(a minus b)
    a / b
    a div b
    a rem b
    xs contains 1
}
`, []string{"12:NONE_APPLICABLE", "13:NONE_APPLICABLE", "14:INFIX_MODIFIER_REQUIRED", "15:INFIX_MODIFIER_REQUIRED"}},
		{"callable references of functions that don't fit", `
fun callable(): String = ""
fun skip() {}
fun takeS(s: String) {}
fun takeF(f: () -> Int) {}
fun <T> runLike(block: () -> T): T = block()
var v: () -> Int = { 1 }
fun f1(): String = ::callable
annotation class RefIntArray(val e: IntArray = [::skip])
fun test() {
    takeS(::callable)
    takeF(::callable)
    val b: () -> Int = ::callable
    v = ::callable
    val e: String = runLike { ::callable }
    runLike<String> { ::callable }
}
`, []string{"8:RETURN_TYPE_MISMATCH", "9:ARGUMENT_TYPE_MISMATCH", "11:INAPPLICABLE_CANDIDATE", "12:INAPPLICABLE_CANDIDATE", "13:INITIALIZER_TYPE_MISMATCH",
			"14:ASSIGNMENT_TYPE_MISMATCH", "15:INAPPLICABLE_CANDIDATE", "16:INAPPLICABLE_CANDIDATE"}},
		{"callable references of several functions none of which fits", `
fun over(): String = ""
fun over(x: Int): String = ""
fun takeS(s: String) {}
fun takeF1(f: (String) -> String) {}
var v: () -> Int = { 1 }
fun test() {
    takeS(::over)
    takeF1(::over)
    val z: String = ::over
    val d: (Int) -> Int = ::over
    v = ::over
}
`, []string{"8:NONE_APPLICABLE", "9:NONE_APPLICABLE", "10:NONE_APPLICABLE", "11:NONE_APPLICABLE", "12:NONE_APPLICABLE"}},
		{"abstract members not implemented, one error a class", `
interface I {
    fun a()
    fun b()
}
abstract class C {
    abstract fun c()
    abstract fun d()
}
class X : C(), I
`, []string{"10:ABSTRACT_CLASS_MEMBER_NOT_IMPLEMENTED", "10:ABSTRACT_MEMBER_NOT_IMPLEMENTED"}},
		{"inner typealiases, an error, used with their class's arguments", `
class Cell<T>(val x: T)
open class C<T> {
    inner class D
    inner typealias DA = D
    inner typealias CT = Cell<T>
}
class Derived : C<Int>() {
    val a: CT = Cell(42)
}
fun test1(x: C<Int>.DA) = x
val b: C<String>.CT = Cell("")
`, []string{"5:WRONG_MODIFIER_TARGET", "6:WRONG_MODIFIER_TARGET"}},
		{"nullable array spread for a Kotlin vararg", `
val args: Array<String>? = null
fun bar(x: Int, vararg s: String) {}
fun f() {
    bar(2, *args)
    bar(2, s = *args)
}
`, []string{"5:SPREAD_OF_NULLABLE", "5:ARGUMENT_TYPE_MISMATCH", "6:SPREAD_OF_NULLABLE", "6:ARGUMENT_TYPE_MISMATCH"}},
		{"supertype initialized in interface", `
interface A
open class C
interface B : A()
interface D : C()
`, []string{"4:NO_CONSTRUCTOR", "4:SUPERTYPE_INITIALIZED_IN_INTERFACE", "5:INTERFACE_WITH_SUPERCLASS", "5:SUPERTYPE_INITIALIZED_IN_INTERFACE"}},
		{"type parameter as an expression", `
fun use(a: Any) {}
fun <T> f() {
    use(T)
    T()
    T = ""
    T.create()
}
`, []string{"4:TYPE_PARAMETER_IS_NOT_AN_EXPRESSION", "5:TYPE_PARAMETER_IS_NOT_AN_EXPRESSION", "6:TYPE_PARAMETER_IS_NOT_AN_EXPRESSION", "6:VARIABLE_EXPECTED",
			"7:TYPE_PARAMETER_ON_LHS_OF_DOT", "7:UNRESOLVED_REFERENCE"}},
		{"protected constructor outside a super call", `
open class A protected constructor(x: Int) {
    public constructor(x: Double) : this(3)
}
open class P private constructor(x: Int) {
    constructor(x: Double) : this(1)
}
class B : A(1) {
    fun f() {
        A(1)
        A(5.0)
        P(1)
    }
}
`, []string{"10:PROTECTED_CONSTRUCTOR_NOT_IN_SUPER_CALL", "12:INVISIBLE_REFERENCE"}},
		{"delegated property operators", `
import kotlin.reflect.KProperty
class D { operator fun getValue(t: Any?, p: KProperty<*>): Int = 1 }
class E { operator fun getValue(t: String, p: KProperty<*>): Int = 1 }
class Box<T> { operator fun getValue(t: Any?, p: KProperty<*>): T = TODO() }
fun <T> box(): Box<T> = Box()
val a: Int by D()
var b: Int by D()
val c: Int by E()
abstract class F {
    abstract val d: Int by TODO()
    abstract val e
}
val g by box()
`, []string{"8:DELEGATE_SPECIAL_FUNCTION_MISSING", "9:DELEGATE_SPECIAL_FUNCTION_NONE_APPLICABLE", "11:ABSTRACT_DELEGATED_PROPERTY", "11:DELEGATE_SPECIAL_FUNCTION_MISSING",
			"12:ABSTRACT_PROPERTY_WITHOUT_TYPE", "14:CANNOT_INFER_PARAMETER_TYPE", "14:DELEGATE_SPECIAL_FUNCTION_NONE_APPLICABLE"}},
		{"single element for a named vararg", `
annotation class Ann(vararg val s: String)
fun foo(vararg s: Int) {}
@Ann(s = "x")
fun test(i: IntArray) {
    foo(s = 1)
    foo(s = i)
}
`, []string{"4:ARGUMENT_TYPE_MISMATCH", "4:ASSIGNING_SINGLE_ELEMENT_TO_VARARG_IN_NAMED_FORM_ANNOTATION_ERROR",
			"6:ARGUMENT_TYPE_MISMATCH", "6:ASSIGNING_SINGLE_ELEMENT_TO_VARARG_IN_NAMED_FORM_FUNCTION_ERROR"}},
		{"callable reference that takes no expected parameters", `
fun foo(b: (Any, Any) -> Unit) {}
fun of(vararg args: Any) {}
fun ofString(vararg args: String) {}
fun main() {
    foo(::of)
    foo(::ofString)
}
`, []string{"7:INAPPLICABLE_CANDIDATE"}},
		{"smart cast of a property read by its name", `
import kotlin.reflect.KProperty
class D { operator fun getValue(t: Any?, p: KProperty<*>): Any = "" }
var top: String? = null
class X {
    var x: String? = null
    fun fn() {
        if (x != null) x.length
        if (top != null) top.length
        val d by D()
        if (d is String) d.length
    }
}
`, []string{"8:SMARTCAST_IMPOSSIBLE", "9:SMARTCAST_IMPOSSIBLE", "11:SMARTCAST_IMPOSSIBLE"}},
		{"value with no invoke called by its name", `
class A(val p: Int)
fun f(i: Int, a: A) {
    i()
    (i)()
    a.p()
    1()
}
`, []string{"4:UNRESOLVED_REFERENCE", "5:UNRESOLVED_REFERENCE", "6:FUNCTION_EXPECTED", "7:FUNCTION_EXPECTED"}},
		{"return to a label that isn't a function's here", `
fun outer() {
    fun local() {
        return@outer
    }
    val o = object {
        fun m() { return@outer }
    }
    loop@ while (true) {
        listOf(1).forEach { return@loop }
    }
}
`, []string{"4:RETURN_NOT_ALLOWED", "7:RETURN_NOT_ALLOWED", "10:NOT_A_FUNCTION_LABEL"}},
		{"super outside a class", `
fun top() {
    super.toString()
}
fun String.ext() {
    super@ext.hashCode()
}
`, []string{"3:SUPER_NOT_AVAILABLE", "6:SUPER_NOT_AVAILABLE"}},
		{"captured member val initialization", `
fun later(f: () -> Unit) {}
class A {
    val x: Int
    init {
        later { x = 1 }
    }
    fun f() {
        val y: Int
        later { y = 2 }
    }
}
`, []string{"4:MUST_BE_INITIALIZED_OR_BE_ABSTRACT", "6:CAPTURED_MEMBER_VAL_INITIALIZATION", "10:CAPTURED_VAL_INITIALIZATION"}},
		{"top-level vals assigned by the initializers after them", `
val g: Int
val r = g
val h = 1.also { g = 2 }
val h2 = 1.also { g = 3 }
var v: String
val q = run { v = "a"; 1 }
val i: Int
val j by lazy { i = 2; 1 }
val u: Int
fun f() { u = 1 }
`, []string{"3:UNINITIALIZED_VARIABLE", "5:VAL_REASSIGNMENT", "8:MUST_BE_INITIALIZED", "9:CAPTURED_VAL_INITIALIZATION",
			"10:MUST_BE_INITIALIZED", "11:VAL_REASSIGNMENT"}},
		{"references invoked with a receiver in parentheses", `
fun <T> T.b(): Int = 10
fun top(x: Int): Int = x
fun test() {
    val c = Int::b
    5.(c)().inv()
    5.(Int::b)().inv()
    val t = ::top
    5.(t)()
    5.(Int::inv)()
    val bound = 5::b
    5.(bound)()
}
`, []string{"9:NO_RECEIVER_ALLOWED", "10:NO_RECEIVER_ALLOWED", "12:NO_RECEIVER_ALLOWED"}},
		{"several labels on a for loop, which kotlinc's backend fails on", `
fun f(xs: List<Int>) {
    l1@ l2@ for (x in xs) { if (x > 0) continue@l2 }
}
`, []string{"3:"}},
		{"several labels on a for loop with other errors", `
fun f(xs: List<Int>) {
    l1@ l2@ for (x in xs) { if (x > 0) break@l1 }
}
`, []string{"3:NOT_A_LOOP_LABEL"}},
		{"private inline function called from a public one", `
private inline fun hidden() {}
inline fun shown() {
    hidden()
}
class C {
    private inline fun p() {}
    inline fun q() = p()
}
`, []string{"4:NON_PUBLIC_INLINE_CALL_FROM_PUBLIC_INLINE", "8:NON_PUBLIC_INLINE_CALL_FROM_PUBLIC_INLINE"}},
		{"upper bound violated in a typealias expansion", `
class Num<T : Number>
typealias N<T> = Num<T>
val a: N<String>? = null
val b: Num<String>? = null
`, []string{"4:UPPER_BOUND_VIOLATED_IN_TYPEALIAS_EXPANSION", "5:UPPER_BOUND_VIOLATED"}},
		{"object, class or package where a variable or value is expected", `
object O
class K
fun f() {
    O = 1
    K = 2
    kotlin = 3
    O++
    val x = kotlin
    val y = kotlin.collections
}
`, []string{"5:ASSIGNMENT_TYPE_MISMATCH", "5:VARIABLE_EXPECTED", "6:ASSIGNMENT_TYPE_MISMATCH", "6:NO_COMPANION_OBJECT", "6:VARIABLE_EXPECTED",
			"7:ASSIGNMENT_TYPE_MISMATCH", "7:EXPRESSION_EXPECTED_PACKAGE_FOUND", "7:VARIABLE_EXPECTED", "8:UNRESOLVED_REFERENCE", "8:VARIABLE_EXPECTED", "9:EXPRESSION_EXPECTED_PACKAGE_FOUND", "10:EXPRESSION_EXPECTED_PACKAGE_FOUND"}},
		{"callable reference on a type parameter or a nullable value", `
fun <T> f(s: String?) {
    val r = T::toString
    val b = s::length
}
`, []string{"3:CALLABLE_REFERENCE_LHS_NOT_A_CLASS", "4:UNSAFE_CALLABLE_REFERENCE"}},
		{"member of a recursive call's value", `
fun main() {
    fun f() = run {
        class C {
            private fun foo() {
                f().foo()
            }
        }
        C()
    }
}
`, []string{"6:TYPECHECKER_HAS_RUN_INTO_RECURSIVE_PROBLEM", "6:UNRESOLVED_REFERENCE"}},
		{"safe call on a class without a companion", `
class Test
fun ff() {
    val a = Test?.FOO
    val b = Test?.foo()
}
`, []string{"4:NO_COMPANION_OBJECT", "4:UNRESOLVED_REFERENCE", "5:NO_COMPANION_OBJECT", "5:UNRESOLVED_REFERENCE"}},
		{"callable reference on an object named with type arguments", `
object MyUnit
fun <T> T.foo() { }
fun MyUnit.myUnitFoo() { }
object Out { object In { fun foo() {} } }
typealias OutIn = Out.In
fun test() {
    Unit<Int>::foo
    MyUnit<Int>::myUnitFoo
    (MyUnit<Int>)::myUnitFoo
    Out.In<Any>::foo
    OutIn<Any>::foo
    MyUnit<Int>?::foo
}
`, []string{"8:UNRESOLVED_REFERENCE", "9:UNRESOLVED_REFERENCE", "10:UNRESOLVED_REFERENCE", "11:UNRESOLVED_REFERENCE", "12:WRONG_NUMBER_OF_TYPE_ARGUMENTS", "13:WRONG_NUMBER_OF_TYPE_ARGUMENTS"}},
		{"callable reference on an object named by a nullable type", `
object Obj { fun f1() = Unit }
typealias GTObj<K> = Obj
val p = GTObj<*>?::f1
`, []string{"4:UNSAFE_CALLABLE_REFERENCE"}},
		{"nullable value invoked", `
class O { operator fun invoke() {} }
class Cls { fun m() { q() } }
val Cls.p: O get() = O()
val Cls.q: O? get() = null
operator fun String.invoke(i: Int) {}
fun f(a: Cls?, b: Cls, s: String?) {
    a?.p()
    b.q()
    b?.q()
    a.p()
    s(1)
}
`, []string{"3:UNSAFE_IMPLICIT_INVOKE_CALL", "9:UNSAFE_IMPLICIT_INVOKE_CALL", "10:UNSAFE_IMPLICIT_INVOKE_CALL", "11:FUNCTION_EXPECTED", "12:UNSAFE_IMPLICIT_INVOKE_CALL"}},
		{"suspend function called with the wrong number of arguments", `
suspend fun s(x: Int) {}
fun m() {
    s()
    s(1, 2)
}
`, []string{"4:ILLEGAL_SUSPEND_FUNCTION_CALL", "4:NO_VALUE_FOR_PARAMETER", "5:ILLEGAL_SUSPEND_FUNCTION_CALL", "5:TOO_MANY_ARGUMENTS"}},
		{"instance val in an annotation argument", `
annotation class Anno(val s: String)
class C(val a: String) {
    val b = ""
    @Anno(b) constructor() : this("")
}
`, []string{"5:INSTANCE_ACCESS_BEFORE_SUPER_CALL", "5:NON_CONST_VAL_USED_IN_CONSTANT_EXPRESSION"}},
		{"value called with only invoke functions of other receivers", `
fun Int.invoke(a: Int) {}
fun Int.invoke(a: Int, b: Int) {}
class A
fun f(a: A) {
    a()
    a(1)
}
`, []string{"6:NONE_APPLICABLE", "7:NONE_APPLICABLE"}},
		{"function value with a receiver called on another receiver", `
fun test(fn: String.() -> Unit, g: String.(Int) -> Unit) {
    1.fn()
    1.(g)(2)
    11.(g)()
    "".fn()
}
`, []string{"3:UNRESOLVED_REFERENCE_WRONG_RECEIVER", "4:UNRESOLVED_REFERENCE_WRONG_RECEIVER", "5:UNRESOLVED_REFERENCE_WRONG_RECEIVER"}},
		{"argument for a projected-out parameter", `
class A<T> { fun foo(vararg x: T) {} }
fun test(a: A<out CharSequence>, f: Function1<*, *>) {
    a.foo("", "")
    f(1)
}
`, []string{"4:MEMBER_PROJECTED_OUT", "4:MEMBER_PROJECTED_OUT", "5:MEMBER_PROJECTED_OUT"}},
		{"smart cast of a var that a closure declared before the check assigns", `
fun foo() {
    var s: String? = ""
    fun closure() { s = null }
    if (s != null) {
        closure()
        s.length
    }
}
`, []string{"7:SMARTCAST_IMPOSSIBLE"}},
		// As in K2, run { } in a class is this.run { }: x in its lambda is
		// the lambda's receiver's, and assigning it there doesn't
		// initialize the class's val but reassigns it. A local val is
		// initialized, run being called exactly once.
		{"member val assigned through a lambda's receiver", `
class A {
    val x: Int
    init {
        run { x = 1 }
    }
    fun f() {
        val y: Int
        run { y = 2 }
    }
}
`, []string{"3:MUST_BE_INITIALIZED_OR_BE_ABSTRACT", "5:VAL_REASSIGNMENT"}},
		{"member val assigned through another receiver that is this", `
class A {
    val x: Int
    var v: Int
    init {
        with(this) { x = 1 }
        apply { v = 2 }
        fun A.g() { x = 3 }
        val h: A.() -> Unit = { x = 4 }
    }
}
`, []string{"3:MUST_BE_INITIALIZED_OR_BE_ABSTRACT", "4:MUST_BE_INITIALIZED_OR_BE_ABSTRACT", "6:VAL_REASSIGNMENT", "8:VAL_REASSIGNMENT", "9:VAL_REASSIGNMENT"}},
		{"member val assigned through the class's this in a lambda", `
class A {
    val x: Int
    val y: Int
    val z: Int
    init {
        run { println(z) }
        kotlin.run { x = 1 }
        run { this@A.y = 2 }
        also { z = 3 }
    }
}
`, nil},
		{"mismatch of a @NoInfer type", `
@Suppress("INVISIBLE_MEMBER", "INVISIBLE_REFERENCE")
fun <T> test1(t1: T, t2: @kotlin.internal.NoInfer T): T = t1
@Suppress("INVISIBLE_MEMBER", "INVISIBLE_REFERENCE")
fun <T> @kotlin.internal.NoInfer T.test2(t1: T): T = t1
class In<in T>
@Suppress("INVISIBLE_MEMBER", "INVISIBLE_REFERENCE")
fun <E> id(e: E): In<@kotlin.internal.NoInfer E> = TODO()
fun test5(x: In<String>) {}
fun interface Predicate<in T> { fun accept(i: T): Boolean }
@Suppress("INVISIBLE_MEMBER", "INVISIBLE_REFERENCE")
fun <T> sam(a: Predicate<@kotlin.internal.NoInfer T>, b: Predicate<T>): T = TODO()
fun usage(y: Int) {
    test1(1, "312")
    1.test2("")
    val x: In<String> = id(y)
    test5(id(y))
    sam({ x: String -> false }, { x: CharSequence -> true })
}
`, []string{"14:TYPE_MISMATCH", "15:TYPE_MISMATCH", "16:INITIALIZER_TYPE_MISMATCH", "16:TYPE_MISMATCH", "17:TYPE_MISMATCH", "18:TYPE_MISMATCH"}},
		{"lambda of the wrong shape as an initializer", `
fun foo(f: (Any) -> Unit) {}
val f: (Any) -> Unit = { -> }
val c: (Int, String) -> Int = fun (x) = 3
val s: suspend () -> Unit = fun () {}
fun test() {
    val w: String.() -> String = { x: String, y: Int -> "" }
    foo { -> }
}
`, []string{"3:INITIALIZER_TYPE_MISMATCH", "4:INITIALIZER_TYPE_MISMATCH", "5:INITIALIZER_TYPE_MISMATCH", "7:INITIALIZER_TYPE_MISMATCH", "8:ARGUMENT_TYPE_MISMATCH"}},
		{"lambda parameter of a type other than the expected one", `
interface Trait
class Sub : Trait
class Other
fun foo(f: (Trait) -> Unit) {}
fun interface Sam { fun f(t: Trait) }
fun sam(s: Sam) {}
fun test() {
    foo(fun(t: Sub) {})
    foo(fun(t: Other) {})
    foo { t: Sub -> }
    foo { t: Other -> }
    sam { t: Sub -> }
    sam { t: Other -> }
    val v: (Trait) -> Unit = { t: Other -> }
    val y: (Trait) -> Unit = { t: Sub -> }
}
`, []string{"9:ARGUMENT_TYPE_MISMATCH", "10:EXPECTED_PARAMETER_TYPE_MISMATCH", "11:ARGUMENT_TYPE_MISMATCH", "12:EXPECTED_PARAMETER_TYPE_MISMATCH",
			"13:ARGUMENT_TYPE_MISMATCH", "14:EXPECTED_PARAMETER_TYPE_MISMATCH", "15:INITIALIZER_TYPE_MISMATCH", "16:INITIALIZER_TYPE_MISMATCH"}},
		{"result of a lambda, if or call passed for a parameter", `
fun foo(f: (Int) -> String) {}
fun takeString(s: String) {}
fun <T> gen(f: () -> T): T = f()
fun test(flag: Boolean) {
    foo {}
    foo { x -> x }
    takeString(run { 1 })
    takeString(gen { 1 })
    takeString(run { {} })
    takeString(if (flag) 1 else "")
    val s: String = run { 1 }
    val t: String = if (flag) 1 else ""
    val u: () -> String = {}
    val a: () -> () -> Int = fun() = {}
}
fun ret(flag: Boolean): String = if (flag) 1 else ""
`, []string{"6:ARGUMENT_TYPE_MISMATCH", "7:RETURN_TYPE_MISMATCH", "8:ARGUMENT_TYPE_MISMATCH", "9:ARGUMENT_TYPE_MISMATCH", "10:RETURN_TYPE_MISMATCH",
			"11:ARGUMENT_TYPE_MISMATCH", "12:RETURN_TYPE_MISMATCH", "13:INITIALIZER_TYPE_MISMATCH", "14:ARGUMENT_TYPE_MISMATCH", "15:ARGUMENT_TYPE_MISMATCH",
			"15:RETURN_TYPE_MISMATCH", "17:RETURN_TYPE_MISMATCH"}},
		{"protected member on a nullable receiver", `
open class Base {
    protected fun foo() {}
    protected var x: Int = 1
    var y: Int = 1
        protected set
}
class Derived : Base() {
    fun baz(x: Base?) {
        x.foo()
        x.x = x.x + 1
        x.y = 2
        x.bar()
    }
}
`, []string{"10:INVISIBLE_REFERENCE", "11:INVISIBLE_REFERENCE", "11:INVISIBLE_REFERENCE", "12:INVISIBLE_SETTER", "12:UNSAFE_CALL", "13:UNRESOLVED_REFERENCE"}},
		{"compound assignment on a smart cast a closure makes unstable", `
fun runWithoutContract(block: () -> Unit): Unit = block()
fun <R> materialize(): R = null!!
fun test3() {
    var x: Any? = materialize()
    require(x is String)
    runWithoutContract {
        x += ""
    }
}
fun test36() {
    var y: Any? = materialize()
    runWithoutContract {
        require(y is String)
        y += ""
    }
}
`, []string{"8:SMARTCAST_IMPOSSIBLE", "15:UNRESOLVED_REFERENCE"}},
		{"property syntax naming a function that takes arguments", `
class F {
    fun prop(): Int = 1
    fun bar(i: Int): Int = i
}
fun test(f: F) {
    f.prop
    f.bar
}
fun lambda(x: Int?) = x?.let l { 0 }
`, []string{"7:FUNCTION_CALL_EXPECTED", "8:FUNCTION_CALL_EXPECTED", "8:NO_VALUE_FOR_PARAMETER", "10:CANNOT_INFER_PARAMETER_TYPE", "10:FUNCTION_CALL_EXPECTED", "10:NO_VALUE_FOR_PARAMETER", "10:UNRESOLVED_REFERENCE"}},
		{"wrong number of type arguments", `
fun myFun(i: String) {}
fun myFun(i: Int) {}
fun test() {
    myFun<Int>(3)
    val m1 = java.util.HashMap<String, String, String>()
    val m2 = java.util.HashMap<String>()
}
`, []string{"5:NONE_APPLICABLE", "6:WRONG_NUMBER_OF_TYPE_ARGUMENTS", "7:WRONG_NUMBER_OF_TYPE_ARGUMENTS", "7:CANNOT_INFER_PARAMETER_TYPE"}},
		{"enum and sealed class constructors called from outside", `
enum class E { A, B; fun f() = E() }
sealed class S {
    companion object { fun s() = S() }
}
class T : S() { fun t() = S() }
val e = E()
val r = ::E
val s = S()
`, []string{"2:ENUM_CLASS_CONSTRUCTOR_CALL", "4:SEALED_CLASS_CONSTRUCTOR_CALL", "6:SEALED_CLASS_CONSTRUCTOR_CALL",
			"7:INVISIBLE_REFERENCE", "7:ENUM_CLASS_CONSTRUCTOR_CALL", "8:INVISIBLE_REFERENCE", "9:INVISIBLE_REFERENCE"}},
		{"an extension's receiver fixes its type variables first", `
fun bar(): String? = null
val nullableInt: Int? = null
fun test(x: HashMap<String, Int>) {
    x[bar()] = 1
    x[""] = nullableInt
}
`, []string{"5:ARGUMENT_TYPE_MISMATCH", "6:ARGUMENT_TYPE_MISMATCH"}},
		{"a nullable argument for an uninferred T & Any", `
class Foo<T, U>
fun <W> foo(x: W & Any) {}
fun <T, U> bar(x: Foo<T & Any, U>) {}
fun <R, T : Any> use(x: String?, r: R, t: T, f: Foo<R, R>) {
    foo(x)
    foo(r)
    foo(t)
    bar(f)
}
`, []string{"6:CANNOT_INFER_PARAMETER_TYPE", "6:ARGUMENT_TYPE_MISMATCH", "7:CANNOT_INFER_PARAMETER_TYPE", "7:ARGUMENT_TYPE_MISMATCH",
			"9:CANNOT_INFER_PARAMETER_TYPE", "9:CANNOT_INFER_PARAMETER_TYPE", "9:ARGUMENT_TYPE_MISMATCH"}},
		{"the least bad of several inapplicable candidates", `
fun foo(x: String) {}
fun foo(x: Int) {}
fun <T : Number> gen(x: T) {}
fun <T : CharSequence> gen(x: List<T>) {}
fun bar(a: Any) {}
fun bar(a: Int) {}
fun baz() {}
fun baz(s: Int) {}
fun test(n: Int?) {
    foo(n)
    gen(n)
    bar(1, 2)
    bar()
    baz(1, 2)
}
`, []string{"11:ARGUMENT_TYPE_MISMATCH", "12:NONE_APPLICABLE", "13:TOO_MANY_ARGUMENTS", "14:NONE_APPLICABLE", "14:NO_VALUE_FOR_PARAMETER",
			"15:NONE_APPLICABLE"}},
		{"inapplicable candidates by their declared parameter types", `
class In<in T> {
    fun f(t: T) {}
    fun f(t: Int) = t
}
class A<T1, T2> {
    constructor(x: T1, y: T2)
    constructor(x: T1, y: Int) : this(x, "")
    constructor(x: T1, y: T2, z: String) : this(y, x)
}
fun test(x: In<*>) = x.f("1")
`, []string{"8:ARGUMENT_TYPE_MISMATCH", "9:ARGUMENT_TYPE_MISMATCH", "9:ARGUMENT_TYPE_MISMATCH", "11:NONE_APPLICABLE"}},
		{"smart casts that lambdas which may run later end", `
fun foo(x: Int, y: Any?, z: Int) {}
fun trans(n: Int, f: () -> Boolean) = if (f()) n else null
fun test1() {
    var x: String? = null
    if (x != null) {
        foo(x.length, run { x = "" }, x.length)
        x.length
    }
}
fun test2() {
    var s: String? = ""
    if (s != null) {
        val block: () -> Unit
        run { block = { s = null } }
        block()
        s.length
    }
}
fun test3() {
    var i: Int? = 5
    if (i != null) {
        fun can(): Boolean { i = null; return true }
        trans(i, ::can)
    }
}
`, []string{"7:SMARTCAST_IMPOSSIBLE", "8:UNSAFE_CALL", "17:SMARTCAST_IMPOSSIBLE", "24:SMARTCAST_IMPOSSIBLE"}},
		{"operators of types without them, and calls on nullable receivers", `
class A {
    fun f(x: Boolean): Int = 0
    fun f(y: String): Int = 0
    fun g(x: Boolean): Int = 0
}
operator fun A.unaryMinus() {}
class B
operator fun B.unaryMinus() {}
operator fun B.plus(b: B) {}
fun test(a: A?, b: B?, n: Int?, s: String?, c: Char, k: Boolean?) {
    a.f()
    a.g(1)
    -false
    b + 1
    true + 1
    !"x"
    !s
    -s
    !k
    1 + n
    1 < n
    1 < "x"
    "x" < 1
    'a' + 'b'
    -c
    c * 2
}
`, []string{"12:NONE_APPLICABLE", "12:UNSAFE_CALL", "13:UNSAFE_CALL", "13:ARGUMENT_TYPE_MISMATCH",
			"14:NONE_APPLICABLE", "15:UNSAFE_OPERATOR_CALL", "15:ARGUMENT_TYPE_MISMATCH",
			"16:UNRESOLVED_REFERENCE_WRONG_RECEIVER", "17:UNRESOLVED_REFERENCE", "18:UNRESOLVED_REFERENCE",
			"19:NONE_APPLICABLE", "20:UNSAFE_CALL", "21:ARGUMENT_TYPE_MISMATCH", "22:ARGUMENT_TYPE_MISMATCH",
			"23:NONE_APPLICABLE", "24:NONE_APPLICABLE", "24:ARGUMENT_TYPE_MISMATCH", "25:NONE_APPLICABLE",
			"26:NONE_APPLICABLE", "27:UNRESOLVED_REFERENCE"}},
		{"an outer implicit receiver's function that fails by its arguments", `
@DslMarker annotation class M
@M class A
@M class B
fun A.ext(x: Int) {}
fun a(f: A.() -> Unit) {}
fun b(f: B.() -> Unit) {}
class C
fun C.cx(x: Int) {}
fun C.run() {
    "".apply { cx("") }
    1.apply { cx() }
    a { b { ext("") } }
    a { cx("") }
}
`, []string{"11:ARGUMENT_TYPE_MISMATCH", "12:NO_VALUE_FOR_PARAMETER", "13:DSL_SCOPE_VIOLATION", "13:ARGUMENT_TYPE_MISMATCH", "14:ARGUMENT_TYPE_MISMATCH"}},
		{"smart casts of when subjects and delegated locals that aren't stable", `
import kotlin.reflect.KProperty
interface Ctx
class CtxImpl : Ctx {
    fun doJob(a: Int) {}
    fun doJob(s: String) {}
}
open class Test(open val ctx: Ctx) {
    fun test() {
        when (ctx) {
            is CtxImpl -> ctx.doJob(2)
        }
    }
}
class D {
    operator fun getValue(thisRef: Any?, property: KProperty<*>): Any? = 42
}
fun f() {
    val x: Any? by D()
    if (x is Int) {
        x.inc()
    }
}
`, []string{"11:SMARTCAST_IMPOSSIBLE", "21:SMARTCAST_IMPOSSIBLE"}},
		{"this outside any class", `
fun f() {
    this
}
val String.bd = this + "!"
class B(other: B? = this)
fun g(h: Any) {}
fun k() = g { -> this }
`, []string{"3:NO_THIS", "5:EXTENSION_PROPERTY_WITH_BACKING_FIELD", "5:NO_THIS", "6:INSTANCE_ACCESS_BEFORE_SUPER_CALL", "8:NO_THIS"}},
		{"import of a package", `
package a.b
import a
import a.b
import java.util
import nosuch
`, []string{"3:PACKAGE_CANNOT_BE_IMPORTED", "4:PACKAGE_CANNOT_BE_IMPORTED", "5:PACKAGE_CANNOT_BE_IMPORTED", "6:UNRESOLVED_IMPORT"}},
		{"each rule of a supertype list on its own", `
open class C2
open class C3
interface T1
interface Test3 : C2, C3
enum class E : T1, C2(), Any()
class X : C2(), C2()
class Y : T1, T1()
annotation class KA
class Z : KA
class W : Any(), C2()
abstract class V : Z()
`, []string{"5:INTERFACE_WITH_SUPERCLASS", "5:INTERFACE_WITH_SUPERCLASS", "5:MANY_CLASSES_IN_SUPERTYPE_LIST",
			"6:CLASS_IN_SUPERTYPE_FOR_ENUM", "6:MANY_CLASSES_IN_SUPERTYPE_LIST",
			"7:MANY_CLASSES_IN_SUPERTYPE_LIST", "7:SUPERTYPE_APPEARS_TWICE",
			"8:NO_CONSTRUCTOR", "8:SUPERTYPE_APPEARS_TWICE",
			"10:EXTENDING_AN_ANNOTATION_CLASS_ERROR", "10:FINAL_SUPERTYPE",
			"11:MANY_CLASSES_IN_SUPERTYPE_LIST",
			"12:EXTENDING_AN_ANNOTATION_CLASS_ERROR", "12:FINAL_SUPERTYPE"}},
		{"KClass of a type parameter that may be null in a signature", `
fun <T> f1() = T::class
fun <T : Any> f2() = T::class
fun <A, B> pairOf(a: A, b: B): Map<A, B> = null!!
fun <T, K> f3() = pairOf(T::class, K::class)
fun <T> f4() = pairOf(T::class, 1)
fun <T> f5(): Any = T::class
class Foo<T> {
    fun f() = T::class
}
fun <T, K> mapOf(e: T, b: K): Map<T, K> = null!!
fun <T, K> f6() = mapOf(T::class, K::class)
fun minOf(a: Long, b: Int): Long = a
fun f7(): Long = minOf(1L, 2L)
`, []string{"2:KCLASS_WITH_NULLABLE_TYPE_PARAMETER_IN_SIGNATURE", "2:TYPE_PARAMETER_AS_REIFIED", "3:TYPE_PARAMETER_AS_REIFIED",
			"5:KCLASS_WITH_NULLABLE_TYPE_PARAMETER_IN_SIGNATURE", "5:KCLASS_WITH_NULLABLE_TYPE_PARAMETER_IN_SIGNATURE",
			"5:TYPE_PARAMETER_AS_REIFIED", "5:TYPE_PARAMETER_AS_REIFIED",
			"6:KCLASS_WITH_NULLABLE_TYPE_PARAMETER_IN_SIGNATURE", "6:TYPE_PARAMETER_AS_REIFIED", "7:TYPE_PARAMETER_AS_REIFIED",
			"9:TYPE_PARAMETER_AS_REIFIED",
			// The file's own mapOf, not the standard library's, whose
			// arguments, Pairs, these aren't.
			"12:KCLASS_WITH_NULLABLE_TYPE_PARAMETER_IN_SIGNATURE", "12:KCLASS_WITH_NULLABLE_TYPE_PARAMETER_IN_SIGNATURE",
			"12:TYPE_PARAMETER_AS_REIFIED", "12:TYPE_PARAMETER_AS_REIFIED"}},
		{"type parameters of a property without a receiver", `
val <T> a = 1
val <T> List<T>.b get() = size
open class A {
    open val p: Int = 1
}
class B : A() {
    override val <T> p: Int = 2
}
var <T> c: Int
    get() = 1
    set(v) {}
`, []string{"2:INCORRECT_TYPE_PARAMETER_OF_PROPERTY", "8:NOTHING_TO_OVERRIDE", "8:CONFLICTING_OVERLOADS",
			"8:INCORRECT_TYPE_PARAMETER_OF_PROPERTY", "10:INCORRECT_TYPE_PARAMETER_OF_PROPERTY"}},
		{"this.p in a class header, of a property with a field", `
open class B(x: Any?)
class C1(val z: Int) : B(this.z)
class C2 : B(this.g) { val g get() = 1 }
class C3 : B(this.l) { lateinit var l: String }
open class P(val w: Int) : B(1)
class C4 : P(this.w)
class C5 : B(this.y) { val y = 1 }
class C6 : B(this.v) { var v: Int; init { v = 1 } }
class C7 {
    val p = 1
    constructor(x: Int)
    constructor() : this(this.p)
    constructor(a: String, b: Int = this.p) : this(1)
}
class C8 : B(this.f()) { fun f() = 1 }
class C9 : B(this@C9.y) { val y = 1 }
class C10 : B(this.d) { val d by lazy { 1 } }
`, []string{"3:INSTANCE_ACCESS_BEFORE_SUPER_CALL", "4:INSTANCE_ACCESS_BEFORE_SUPER_CALL", "5:INSTANCE_ACCESS_BEFORE_SUPER_CALL", "7:INSTANCE_ACCESS_BEFORE_SUPER_CALL", "8:INSTANCE_ACCESS_BEFORE_SUPER_CALL", "9:INSTANCE_ACCESS_BEFORE_SUPER_CALL", "13:INSTANCE_ACCESS_BEFORE_SUPER_CALL", "14:INSTANCE_ACCESS_BEFORE_SUPER_CALL", "16:INSTANCE_ACCESS_BEFORE_SUPER_CALL", "17:INSTANCE_ACCESS_BEFORE_SUPER_CALL", "18:INSTANCE_ACCESS_BEFORE_SUPER_CALL", "8:UNINITIALIZED_VARIABLE", "9:UNINITIALIZED_VARIABLE", "13:UNINITIALIZED_VARIABLE", "14:UNINITIALIZED_VARIABLE", "17:UNINITIALIZED_VARIABLE", "18:UNINITIALIZED_VARIABLE"}},
		{"nested typealias that captures outer type parameters", `
class Generic<T> { inner class Inner }
open class Owner<TO> {
    inner class Inner
    inner class InnerGeneric<TI>
    typealias WrongInnerTA = Inner
    typealias WrongInnerGenericTA<T> = InnerGeneric<T>
    typealias A1 = Generic<Inner>
    typealias A2 = Generic<WrongInnerTA>
    typealias A3<L> = InnerGeneric<InnerGeneric<L>>
    typealias Ok = Owner<Int>.Inner
    typealias A4 = WrongInnerTA
    fun f(x: WrongInnerTA) {}
}
class Two<A, B> {
    inner class I
    typealias T2 = I
}
`, []string{"6:TYPEALIAS_EXPANSION_CAPTURES_OUTER_TYPE_PARAMETERS", "7:TYPEALIAS_EXPANSION_CAPTURES_OUTER_TYPE_PARAMETERS", "8:TYPEALIAS_EXPANSION_CAPTURES_OUTER_TYPE_PARAMETERS", "9:TYPEALIAS_EXPANSION_CAPTURES_OUTER_TYPE_PARAMETERS", "10:TYPEALIAS_EXPANSION_CAPTURES_OUTER_TYPE_PARAMETERS", "12:TYPEALIAS_EXPANSION_CAPTURES_OUTER_TYPE_PARAMETERS", "17:TYPEALIAS_EXPANSION_CAPTURES_OUTER_TYPE_PARAMETERS"}},
		// Local typealiases of a reified type parameter without
		// LocalTypeAliases: the feature's error, and the expansion's, as
		// kotlinc 2.5.0 reports them (classLiteral/typealiases.kt marks an
		// older kotlinc's UNSUPPORTED; 2.5.0 crashes at X::class).
		{"local typealiases of a type parameter without the feature", `
inline fun <reified T> f4(b: Boolean): Any {
    typealias X = T
    typealias Y = T?
    return ""
}
`, []string{"3:TYPEALIAS_EXPANSION_CAPTURES_OUTER_TYPE_PARAMETERS", "3:TYPEALIAS_SHOULD_EXPAND_TO_CLASS", "3:UNSUPPORTED_FEATURE", "4:TYPEALIAS_EXPANSION_CAPTURES_OUTER_TYPE_PARAMETERS", "4:TYPEALIAS_SHOULD_EXPAND_TO_CLASS", "4:UNSUPPORTED_FEATURE"}},
		// A star whose parameter's bound names another parameter reads
		// as the bound of that parameter's argument, as K2 bounds the
		// star's capture: F of Impl<String, *> is a Foo<Out<String>>.
		{"star bounded by another type argument", `
interface Out<out T> { val arg: T }
abstract class Foo<out R> { fun bar(arg: @UnsafeVariance R) {} }
sealed interface Mapper<out E> {
    sealed interface Impl<out I, F : Foo<Out<I>>> : Mapper<F>
    fun get(): E
}
fun test(m: Mapper.Impl<String, *>, out: Out<*>, s: Out<String>) {
    val f: Foo<Out<String>> = m.get()
    m.get().bar(s)
    m.get().bar(out)
}
`, []string{"11:ARGUMENT_TYPE_MISMATCH"}},
		// K2 captures a stable receiver's projections once, also where
		// a member's type holds the capture as an inner class's outer
		// argument: outer.set(outer.bar()) of an Outer<out String>, and
		// outer.set(outer.Inner()).
		{"inner class value read from the same projected receiver", `
class Outer<E> {
    inner class Inner
    fun bar(): Inner = Inner()
    fun set(inner: Inner) {}
}
fun f(outer: Outer<out String>, other: Outer<out String>, x: Outer<String>.Inner) {
    outer.set(outer.bar())
    outer.set(other.bar())
    outer.set(x)
    outer.set(outer.Inner())
    outer.set(other.Inner())
}
`, []string{"9:ARGUMENT_TYPE_MISMATCH", "10:ARGUMENT_TYPE_MISMATCH", "12:ARGUMENT_TYPE_MISMATCH"}},
		// An if or a when that is a branch's value is K2's nested
		// synthetic call, which a star of the expected type doesn't
		// bound: its generic calls take the other branches' types.
		{"generic call in a nested if with a star-projected expected type", `
interface Promise<T>
fun <T> mat(): Promise<T> = TODO()
fun f1(x: Int, p1: Promise<String>, p2: Promise<Int>): Promise<*> =
    if (x == 0) p1 else if (x == 3) mat() else p2
fun f2(x: Int, p1: Promise<String>): Promise<*> =
    if (x == 0) p1 else mat()
fun f3(x: Int, p1: Promise<String>): Promise<*> =
    if (x == 0) p1 else { if (x == 3) mat() else mat() }
fun f4(x: Int, p1: Promise<String>): Promise<*> =
    when { x == 0 -> p1; x == 3 -> mat(); else -> p1 }
fun f5(x: Int, p1: Promise<String>): Promise<*> =
    when { x == 0 -> p1; else -> when { x == 3 -> mat(); else -> p1 } }
`, []string{"7:CANNOT_INFER_PARAMETER_TYPE", "9:CANNOT_INFER_PARAMETER_TYPE", "9:CANNOT_INFER_PARAMETER_TYPE", "11:CANNOT_INFER_PARAMETER_TYPE"}},
		// A public declaration's object expression type, approximated
		// by its supertype, stays a platform type: I!, not I?.
		{"platform object expression type in a public declaration", `
interface I { fun foo(): String }
fun bar() = java.util.Collections.singletonList(object : I {
    override fun foo() = ""
    fun baz() = ""
}).get(0)
fun main() {
    bar().baz()
    bar().foo()
    val s: String = bar()
}
`, []string{"8:UNRESOLVED_REFERENCE", "10:INITIALIZER_TYPE_MISMATCH"}},
		// A member whose own type parameter another argument fixes to a
		// type no lambda is, through an invariant position, takes no
		// lambda: K2 goes on to the extensions.
		{"member whose fixed type parameter takes no lambda gives way to an extension", `
class Inv<T>
class Holder {
    fun <T> mixed(box: Inv<T>, value: T) {}
}
fun <T> Holder.mixed(box: Inv<T>, value: () -> T) {}
fun test(box: Inv<String>, any: Inv<() -> String>) {
    Holder().mixed(box) { "hello" }
    Holder().mixed(any) { "hello" }
    Holder().mixed(box, "hello")
}
`, nil},
		// An object expression's override of a protected var implements
		// it, though the code around the object can't see the override:
		// no other supertype's val is taken for it.
		{"object expression's override of a protected var", `
abstract class C {
    protected abstract var x: String
}
interface I {
    val x: String
        get() = TODO()
}
abstract class D : C(), I
val o = object : D() {
    override var x: String = "42"
}
fun f() = object : D() {
    override var x: String = "42"
}
`, nil},
		// @HidesMembers on a member extension hides nothing, as in K2.
		{"HidesMembers on a member extension", `
class A {
    fun forEach() = this
}
class B {
    @Suppress("INVISIBLE_MEMBER", "INVISIBLE_REFERENCE")
    @kotlin.internal.HidesMembers
    fun A.forEach() = this@B
    fun test(a: A) {
        val x: A = a.forEach()
        with(a) { val y: A = forEach() }
    }
}
`, nil},
		// An inner typealias is an error, but K2 takes it as inner: its
		// constructor is called on an instance of its class, of the
		// instance's type arguments, though not where it expands to an
		// inner class (KT-73273).
		{"inner typealias's constructor called on an instance", `
class Pair<X, Y>(val x: X, val y: Y)
class C<T> {
    inner typealias P = Pair<T, T>
    inner typealias P1<X> = Pair<X, T>
}
class Outer {
    inner class Inner
    inner typealias TestInner = Inner
}
val c = C<Int>()
val test0: Pair<Int, Int> = c.P(1, 1)
val test1 = c.P1<String>("", 1)
val test2: Pair<String, Int> = c.P1("", 1)
val test3: Pair<String, String> = C<Int>().P(1, 1)
val test4 = Outer().TestInner()
`, []string{"4:WRONG_MODIFIER_TARGET", "5:WRONG_MODIFIER_TARGET", "9:WRONG_MODIFIER_TARGET",
			"13:WRONG_NUMBER_OF_TYPE_ARGUMENTS", "15:INITIALIZER_TYPE_MISMATCH", "16:UNRESOLVED_REFERENCE"}},
		// A typealias whose expansion names a class with type arguments
		// that don't resolve: K2 reports them at the typealias, and calls
		// the class's constructor of them without another error.
		{"constructor of a typealias with unresolved type arguments", `
class Foo<A>
typealias Bad = Foo<Unknown>
typealias Bad2 = Unknown2
fun h() = Bad()
fun h2() = Bad2()
open class Owner<TO> {
    inner class InnerGeneric<TI>
    typealias TA2<T> = Owner<T>.InnerGeneric<TO>
    fun <T> t1() = Owner<T>().TA2<T>()
    fun t2() = TA2()
}
`, []string{"3:UNRESOLVED_REFERENCE", "4:UNRESOLVED_REFERENCE", "6:UNRESOLVED_REFERENCE", "9:UNRESOLVED_REFERENCE"}},
		{"misplaced type arguments on a callable reference's left side, left out", `
class Z<T> { fun foo() {} }
class Outer<T> {
    class Middle<B, A> { inner class Inner<C> { fun foo() {} } }
    inner class In<U> {
        typealias Base = String
        typealias WithParam<L> = Z<L>
    }
}
fun f() {
    Outer<Any>.Middle<String, Int>.Inner<Char>::foo
    Outer.Middle<String, Int>.Inner<Char>::foo
    Outer<Int>.In<String>.Base::length
    Outer<Int>.In.WithParam<String>::foo
    Outer.In<String>.WithParam::foo
    Outer.In.WithParam<String>::foo
}
`, []string{"11:TYPE_ARGUMENTS_FOR_OUTER_CLASS_WHEN_NESTED_REFERENCED", "13:TYPE_ARGUMENTS_FOR_OUTER_CLASS_WHEN_NESTED_REFERENCED", "14:TYPE_ARGUMENTS_FOR_OUTER_CLASS_WHEN_NESTED_REFERENCED", "15:TYPE_ARGUMENTS_FOR_OUTER_CLASS_WHEN_NESTED_REFERENCED", "15:WRONG_NUMBER_OF_TYPE_ARGUMENTS"}},
		{"annotations on a local variable's type parameters", `
annotation class A1
annotation class A2(val some: Int = 12)
fun f() {
    val <@A1 @A2("x") T> local = 12
}
`, []string{"5:LOCAL_VARIABLE_WITH_TYPE_PARAMETERS", "5:WRONG_ANNOTATION_TARGET", "5:WRONG_ANNOTATION_TARGET", "5:ARGUMENT_TYPE_MISMATCH"}},
		{"arrays of annotation arguments that aren't constant", `
@Repeatable
annotation class Ann(vararg val i: Int)
annotation class L(vararg val value: Long)
annotation class AnnAnn(vararg val a: Ann)
annotation class Arr(val a: Array<Ann>)
var i = 1
const val k = 1
fun nl(): Long = 1
val iAnn = Ann(1)
@Ann(*intArrayOf(i))
@Ann(*intArrayOf(k), *intArrayOf(i, k))
@Ann(*intArrayOf(k))
class T1
@L(value = [nl()])
@AnnAnn(*arrayOf(iAnn))
@Arr(arrayOf(iAnn))
class T2
@Arr([iAnn])
@AnnAnn(*[iAnn])
@Ann(*[i])
class T3
`, []string{"11:NON_CONST_VAL_USED_IN_CONSTANT_EXPRESSION", "11:ANNOTATION_ARGUMENT_MUST_BE_CONST", "12:NON_CONST_VAL_USED_IN_CONSTANT_EXPRESSION", "12:ANNOTATION_ARGUMENT_MUST_BE_CONST", "15:NON_CONST_VAL_USED_IN_CONSTANT_EXPRESSION", "15:ANNOTATION_ARGUMENT_MUST_BE_CONST", "16:NON_CONST_VAL_USED_IN_CONSTANT_EXPRESSION", "16:ANNOTATION_ARGUMENT_MUST_BE_CONST", "17:NON_CONST_VAL_USED_IN_CONSTANT_EXPRESSION", "17:ANNOTATION_ARGUMENT_MUST_BE_CONST", "19:NON_CONST_VAL_USED_IN_CONSTANT_EXPRESSION", "19:ANNOTATION_ARGUMENT_MUST_BE_CONST", "20:NON_CONST_VAL_USED_IN_CONSTANT_EXPRESSION", "20:ANNOTATION_ARGUMENT_MUST_BE_CONST", "21:NON_CONST_VAL_USED_IN_CONSTANT_EXPRESSION", "21:ANNOTATION_ARGUMENT_MUST_BE_CONST"}},
		{"overrides of a suspend function and one that isn't", `
interface A1 { fun foo() }
interface A2 { suspend fun foo() {} }
interface A3 { suspend fun foo() }
class B1 : A1 { override suspend fun foo() {} }
class B2 : A2 { override fun foo() {} }
class B4 : A1, A2 { override fun foo() {} }
class B5 : A1, A2 { override suspend fun foo() {} }
class B9 : A1, A2, A3 { override suspend fun foo() {} }
`, []string{"5:NON_SUSPEND_OVERRIDDEN_BY_SUSPEND", "6:SUSPEND_OVERRIDDEN_BY_NON_SUSPEND", "7:CONFLICTING_INHERITED_MEMBERS", "8:CONFLICTING_INHERITED_MEMBERS", "9:CONFLICTING_INHERITED_MEMBERS"}},
		{"constructor calls and supertypes through a typealias with projections", `
open class C<T>
typealias CStar = C<*>
typealias CIn = C<in Int>
typealias CT<T> = C<T>
val test1 = CStar()
val test2 = CIn()
val test3 = CT<C<*>>()
class Test1 : CStar()
class Test2 : CIn()
val test4 = CT<*>()
class Test5 : CT<*>()
`, []string{"11:PROJECTION_ON_NON_CLASS_TYPE_ARGUMENT", "12:PROJECTION_IN_IMMEDIATE_ARGUMENT_TO_SUPERTYPE", "6:CONSTRUCTOR_OR_SUPERTYPE_ON_TYPEALIAS_WITH_TYPE_PROJECTION_ERROR", "7:CONSTRUCTOR_OR_SUPERTYPE_ON_TYPEALIAS_WITH_TYPE_PROJECTION_ERROR", "9:CONSTRUCTOR_OR_SUPERTYPE_ON_TYPEALIAS_WITH_TYPE_PROJECTION_ERROR", "10:CONSTRUCTOR_OR_SUPERTYPE_ON_TYPEALIAS_WITH_TYPE_PROJECTION_ERROR"}},
		{"an object expression's members in a constructor's header", `
fun A.foobar() = 3
class A {
    fun foo() = 1
    constructor(x: Any?)
    constructor() : this(object {
        fun bar() = foo() + this@A.foo() +
                    foobar() + super@A.hashCode()
    })
    constructor(x: Int, y: Any = object {
        fun bar() = foo() + this@A.foo() + foobar()
    })
}
`, []string{"7:INSTANCE_ACCESS_BEFORE_SUPER_CALL", "7:INSTANCE_ACCESS_BEFORE_SUPER_CALL", "8:INSTANCE_ACCESS_BEFORE_SUPER_CALL", "8:UNRESOLVED_LABEL",
			"11:INSTANCE_ACCESS_BEFORE_SUPER_CALL", "11:INSTANCE_ACCESS_BEFORE_SUPER_CALL", "11:INSTANCE_ACCESS_BEFORE_SUPER_CALL"}},
		{"an invoke extension of a class in its constructor's header", `
open class C(val x: Int)
class D : C {
    constructor() : super(
            {
                val s = ""
                s()
                ""()
                42
            }())
    operator fun String.invoke() { }
}
`, []string{"7:INSTANCE_ACCESS_BEFORE_SUPER_CALL", "8:INSTANCE_ACCESS_BEFORE_SUPER_CALL"}},
		{"null returned from a lambda expected to return Unit", `
fun t(f: () -> Unit) {}
fun u() {
    t l@ {
        if ("0".hashCode() == 42) return@l
        return@l null
    }
    t l@ {
        return@l null
    }
    val g: () -> Unit = l@ { return@l null }
    val h: () -> Unit? = l@ { return@l null }
}
`, []string{"6:NULL_FOR_NONNULL_TYPE", "9:NULL_FOR_NONNULL_TYPE", "11:NULL_FOR_NONNULL_TYPE"}},
		{"a less visible class on the left of a reference in an inline function", `
private class PC {
    fun f() {}
    val p = 1
}
inline fun test() {
    PC::f
    PC::p
}
class C {
    protected class PC {
        fun f() {}
    }
    inline fun test() {
        PC::f
    }
}
`, []string{"7:LESS_VISIBLE_TYPE_ACCESS_IN_INLINE_ERROR", "7:NON_PUBLIC_CALL_FROM_PUBLIC_INLINE", "8:LESS_VISIBLE_TYPE_ACCESS_IN_INLINE_ERROR", "8:NON_PUBLIC_CALL_FROM_PUBLIC_INLINE",
			"15:LESS_VISIBLE_TYPE_ACCESS_IN_INLINE_ERROR", "15:PROTECTED_CALL_FROM_PUBLIC_INLINE_ERROR"}},
		{"private operator conventions in a public inline function", `
import kotlin.reflect.KProperty
private operator fun String.getValue(t: Any?, p: KProperty<*>) = "OK"
object O
private operator fun O.compareTo(other: O) = 1
private operator fun O.contains(other: O) = true
private operator fun O.iterator() = O
private operator fun O.next() = O
private operator fun O.hasNext() = false
private operator fun O.get(i: Int) = O
private operator fun O.not() = O
private operator fun O.plus(other: O) = O
private operator fun O.rangeTo(other: O) = O
inline fun foo(o: O) {
    val x by ""
    o < o
    o in o
    for (o1 in o) {}
    o[1]
    !o
    o + o
    o..o
    when (o) { in o -> {} else -> {} }
}
`, []string{"15:NON_PUBLIC_CALL_FROM_PUBLIC_INLINE", "16:NON_PUBLIC_CALL_FROM_PUBLIC_INLINE", "17:NON_PUBLIC_CALL_FROM_PUBLIC_INLINE",
			"18:NON_PUBLIC_CALL_FROM_PUBLIC_INLINE", "18:NON_PUBLIC_CALL_FROM_PUBLIC_INLINE", "18:NON_PUBLIC_CALL_FROM_PUBLIC_INLINE",
			"19:NON_PUBLIC_CALL_FROM_PUBLIC_INLINE", "20:NON_PUBLIC_CALL_FROM_PUBLIC_INLINE", "21:NON_PUBLIC_CALL_FROM_PUBLIC_INLINE",
			"22:NON_PUBLIC_CALL_FROM_PUBLIC_INLINE", "23:NON_PUBLIC_CALL_FROM_PUBLIC_INLINE"}},
		{"operator names of nested objects with invoke", `
object A {
    object plus { operator fun invoke(x: Int): A = A }
    object plusAssign { operator fun invoke(x: Int): A = A }
    object not { operator fun invoke(): A = A }
    object contains { operator fun invoke(x: Int): A = A }
    object compareTo { operator fun invoke(x: Int): A = A }
    object rangeTo { operator fun invoke(x: Int): A = A }
}
val p = A + 1
fun pa() { A += 1 }
val n = !A
val c = 1 in A
val ct = A > 2
val r = A .. 3
`, []string{"10:NOT_FUNCTION_AS_OPERATOR", "11:NOT_FUNCTION_AS_OPERATOR", "12:NOT_FUNCTION_AS_OPERATOR", "13:NOT_FUNCTION_AS_OPERATOR",
			"14:NOT_FUNCTION_AS_OPERATOR", "15:NOT_FUNCTION_AS_OPERATOR"}},
		{"destructuring a builder's variable doesn't fix it", `
class Owner<T> {
    fun constrain(t: T) {}
    fun provide(): T = null!!
    fun consume(f: (T) -> Unit) {}
    fun iterable(): Iterable<T> = null!!
}
fun <OT> pcla(lambda: (Owner<OT>) -> Unit): OT = null!!
interface Base
class Scope : Base {
    operator fun component1() = 1
    operator fun component2() = 2
}
object Other : Base
fun test() {
    pcla { o ->
        o.constrain(Scope())
        val (a, b) = o.provide()
        o.consume { (c, d) -> }
        for ((e, f) in o.iterable()) {}
        o.constrain(Other)
    }
}
`, []string{"18:COMPONENT_FUNCTION_MISSING", "18:COMPONENT_FUNCTION_MISSING", "19:COMPONENT_FUNCTION_MISSING", "19:COMPONENT_FUNCTION_MISSING",
			"20:COMPONENT_FUNCTION_MISSING", "20:COMPONENT_FUNCTION_MISSING"}},
		{"destructuring a nullable value", `
data class D(val x: Int, val y: Int)
class E
operator fun E.component1() = 1
fun f(d: D?, e: E?, l: List<D?>) {
    val (a, b) = d
    val (c) = e
    for ((g, h) in l) {}
}
`, []string{"6:COMPONENT_FUNCTION_ON_NULLABLE", "6:COMPONENT_FUNCTION_ON_NULLABLE", "7:COMPONENT_FUNCTION_ON_NULLABLE",
			"8:COMPONENT_FUNCTION_ON_NULLABLE", "8:COMPONENT_FUNCTION_ON_NULLABLE"}},
		{"illegal characters in function types' parameter names", `
val ff: (` + "`x:X`" + `: Int) -> Unit = {}
val fg: ((` + "`x;X`" + `: Int) -> Unit) -> Unit = {}
val ` + "`<>`" + ` = 8
`, []string{"2:INVALID_CHARACTERS", "3:INVALID_CHARACTERS", "4:INVALID_CHARACTERS"}},
		{"destructured lambda entries named as other parameters", `
data class A(val x: Int, val y: String)
fun foo(block: (A, A) -> Unit) {}
fun bar() {
    foo { (a, b), a -> }
    foo { a, (a, b) -> }
    foo { (_, b), _ -> }
}
`, []string{"5:REDECLARATION", "5:REDECLARATION", "6:REDECLARATION", "6:REDECLARATION"}},
		{"a redeclared local is the later one", `
data class A(val x: Int, val y: String)
fun takeInt(i: Int) {}
fun foo(block: (A) -> Unit) {}
fun bar() {
    val a = 1
    val a = ""
    takeInt(a)
    foo { [b, b] -> takeInt(b) }
}
`, []string{"6:REDECLARATION", "7:REDECLARATION", "8:ARGUMENT_TYPE_MISMATCH", "9:ARGUMENT_TYPE_MISMATCH", "9:REDECLARATION", "9:REDECLARATION"}},
		{"a cast to an unresolved type", `
fun bar(i: Any) {
    val v = i as Unresolved
    v.prop
    (i as? Unresolved)?.prop
}
`, []string{"3:UNRESOLVED_REFERENCE", "4:UNRESOLVED_REFERENCE", "5:UNRESOLVED_REFERENCE", "5:UNRESOLVED_REFERENCE"}},
		{"destructuring an error type", `
fun bar() {
    val (a, b) = unresolved
    val z = { (c: Int, d: String) -> }
}
`, []string{"3:COMPONENT_FUNCTION_AMBIGUITY", "3:COMPONENT_FUNCTION_AMBIGUITY", "3:UNRESOLVED_REFERENCE", // the standard library's componentNs
			"4:COMPONENT_FUNCTION_AMBIGUITY", "4:COMPONENT_FUNCTION_AMBIGUITY", "4:VALUE_PARAMETER_WITHOUT_EXPLICIT_TYPE"}},
		{"an ambiguous componentN", `
class A {
    operator fun component1() = 1
    operator fun component1() = 1
    operator fun component2() = 1
}
class C { operator fun iterator(): Iterator<A> = null!! }
fun test() {
    for ((x, y) in C()) {}
}
`, []string{"3:CONFLICTING_OVERLOADS", "4:CONFLICTING_OVERLOADS", "9:COMPONENT_FUNCTION_AMBIGUITY"}},
		{"a lambda's declared parameter type against an integer literal", `
fun <T> bar(t: T, x: (T) -> Unit) {}
fun f() {
    bar(1) { x: String -> }
    bar(1) { x: Long -> }
    bar(1) { x: Any -> }
    bar(1) { x: Int? -> }
    bar(1) { x: Byte -> }
    bar(1000) { x: Byte -> }
}
`, []string{"4:EXPECTED_PARAMETER_TYPE_MISMATCH", "9:EXPECTED_PARAMETER_TYPE_MISMATCH"}},
		{"a lambda's declared parameter type against a fixed variable", `
data class A(val x: Int, val y: String)
data class B(val u: Double, val w: Short)
open class Sup
class Sub : Sup()
fun <T> Iterable<T>.foo(x: (T) -> Unit) {}
fun <T> bar(t: T, x: (T) -> Unit) {}
fun test(aList: List<A>, s: Sup) {
    aList.foo { b: B -> }
    aList.foo { (a, b): B -> }
    bar(s) { x: Sub -> }
    bar(s) { x: Any -> }
}
`, []string{"10:EXPECTED_PARAMETER_TYPE_MISMATCH", "11:ARGUMENT_TYPE_MISMATCH", "9:EXPECTED_PARAMETER_TYPE_MISMATCH"}},
		{"annotations on a lambda's destructured entries", `
@Target(AnnotationTarget.VALUE_PARAMETER)
annotation class Ann
data class A(val x: Int, val y: String)
fun foo(block: (A) -> Unit) {}
fun bar() {
    foo { (a, @Ann b) -> }
}
`, []string{"7:WRONG_ANNOTATION_TARGET"}},
		{"val or var on a loop parameter", `
fun f(m: Map<Int, Int>) {
    for (val i in 1..4) {}
    for (var (k, v) in m) {}
}
`, []string{"3:VAL_OR_VAR_ON_LOOP_PARAMETER", "4:VAL_OR_VAR_ON_LOOP_PARAMETER"}},
		{"arguments for a parameter a receiver's projection makes Nothing", `
class TestDummyClass<T> {
    fun testFun(t: T) {}
}
fun interface CustomRunnable { fun run() }
fun more(t: TestDummyClass<out CustomRunnable>) {
    t.testFun { Unit }
    t.testFun(CustomRunnable { Unit })
    t.testFun(object : CustomRunnable {
        override fun run() {}
    })
}
`, []string{"7:MEMBER_PROJECTED_OUT", "8:MEMBER_PROJECTED_OUT", "9:MEMBER_PROJECTED_OUT"}},
		{"references to a class's extensions of other receivers", `
import kotlin.reflect.*
fun <K> bar8(f: KProperty2<K, Int, String>) {}
fun <K> bar9(f: KMutableProperty2<K, Int, String>) {}
interface Foo {
    val Int.x1 get() = ""
    val String.x1 get() = ""
    var Int.x2
        get() = ""
        set(value) {}
    var String.x2
        get() = ""
        set(value) {}
    val Int.x3 get() = ""
    var String.x3
        get() = ""
        set(value) {}
    fun <T: Foo> test() {
        bar8<T>(Foo::x1)
        bar8<Foo>(Foo::x2)
        bar8(Foo::x2)
        bar8<Foo>(Foo::x3)
        bar9<Foo>(Foo::x3)
        bar9(Foo::x3)
    }
}
fun outside() {
    Foo::x2
}
`, []string{"19:NONE_APPLICABLE", "20:NONE_APPLICABLE", "21:CANNOT_INFER_PARAMETER_TYPE", "21:NONE_APPLICABLE", "22:NONE_APPLICABLE", "23:NONE_APPLICABLE", "24:CANNOT_INFER_PARAMETER_TYPE", "24:NONE_APPLICABLE", "28:UNRESOLVED_REFERENCE"}},
		{"a member and extensions that don't take the arguments", `
fun test(mc: MutableCollection<out CharSequence>, l: List<String>) {
    mc.addAll(mc)
    mc.addAll(listOf(""))
    mc.addAll(arrayListOf())
    mc.addAll(emptyList())
    l.contains(1)
}
`, []string{"3:ARGUMENT_TYPE_MISMATCH", "4:ARGUMENT_TYPE_MISMATCH", "7:TYPE_INFERENCE_ONLY_INPUT_TYPES_ERROR"}},
		{"calls of hidden members through an implicit receiver", `
open class A {
    @Deprecated("hidden", level = DeprecationLevel.HIDDEN)
    open fun memberFun() {}
    @Deprecated("hidden", level = DeprecationLevel.HIDDEN)
    private fun privateFun() {}
    fun foo() {
        memberFun()
        privateFun(1)
    }
}
class B : A() {
    fun g() {
        privateFun()
    }
}
`, []string{"8:UNRESOLVED_REFERENCE", "9:UNRESOLVED_REFERENCE", "14:UNRESOLVED_REFERENCE"}},
		{"an outer class's property in a nested class's annotations", `
@Target(AnnotationTarget.TYPE, AnnotationTarget.CLASS, AnnotationTarget.TYPE_PARAMETER)
annotation class Anno(val position: String)
open class A<T>
class Outer {
    val prop = 0
    @Anno("class $prop")
    class N<@Anno("tp $prop") T> : @Anno("st $prop") A<Int>()
    @Anno("inner $prop")
    inner class I
}
`, []string{"7:NON_CONST_VAL_USED_IN_CONSTANT_EXPRESSION", "7:INACCESSIBLE_OUTER_CLASS_RECEIVER", "8:NON_CONST_VAL_USED_IN_CONSTANT_EXPRESSION", "8:NON_CONST_VAL_USED_IN_CONSTANT_EXPRESSION", "8:INACCESSIBLE_OUTER_CLASS_RECEIVER", "8:INACCESSIBLE_OUTER_CLASS_RECEIVER", "9:NON_CONST_VAL_USED_IN_CONSTANT_EXPRESSION"}},
		{"properties on the left of :: with type arguments or a ?", `
class a<T> { fun foo() {} }
class b<T1, T2> { fun foo() {} }
fun Int.foo() {}
class Test {
    val <T> List<T>.a: Int get() = size
    val <T> List<T>.b: Int? get() = size
    fun <T> List<T>.t1(): () -> Unit = a::foo
    fun <T> List<T>.t2(): () -> Unit = a<T>::foo
    fun <T> List<T>.t3(): () -> Unit = b?::foo
    fun <T> List<T>.t4() = a<T>::class
    fun <T> List<T>.t5() = b?::class
    fun <T> List<T>.t6() = unresolved?::foo
}
`, []string{"9:EXPLICIT_TYPE_ARGUMENTS_IN_PROPERTY_ACCESS", "10:SAFE_CALLABLE_REFERENCE_CALL", "10:UNSAFE_CALLABLE_REFERENCE", "11:EXPLICIT_TYPE_ARGUMENTS_IN_PROPERTY_ACCESS", "12:EXPRESSION_OF_NULLABLE_TYPE_IN_CLASS_LITERAL_LHS", "13:SAFE_CALLABLE_REFERENCE_CALL", "13:UNRESOLVED_REFERENCE"}},
		{"secondary constructors of an object", `
object A2 {
    constructor(x: Int = "", y: Int) : this(x * y) {
        val s: String = 1
    }
    constructor(x: String) : super()
    constructor(x: Long) : this()
}
`, []string{"3:CONSTRUCTOR_IN_OBJECT", "3:INITIALIZER_TYPE_MISMATCH", "3:NONE_APPLICABLE", "3:UNRESOLVED_REFERENCE", "4:INITIALIZER_TYPE_MISMATCH", "6:CONSTRUCTOR_IN_OBJECT", "7:CONSTRUCTOR_IN_OBJECT", "7:UNRESOLVED_REFERENCE"}},
		{"annotation parameters' default values of another type that aren't constant", `
fun skip() {}
fun s(): String = ""
annotation class A1(val e: Int = [{}])
annotation class A2(val e: Int = s())
annotation class A3(val e: Int = [1])
annotation class A4(val e: Array<String> = ::skip)
annotation class A5(val e: Array<String> = [::skip])
`, []string{"4:ANNOTATION_PARAMETER_DEFAULT_VALUE_MUST_BE_CONSTANT", "4:INITIALIZER_TYPE_MISMATCH", "5:ANNOTATION_PARAMETER_DEFAULT_VALUE_MUST_BE_CONSTANT", "5:INITIALIZER_TYPE_MISMATCH", "6:INITIALIZER_TYPE_MISMATCH", "7:INITIALIZER_TYPE_MISMATCH", "8:ANNOTATION_PARAMETER_DEFAULT_VALUE_MUST_BE_CONSTANT", "8:INITIALIZER_TYPE_MISMATCH"}},
		{"inc and dec that return another type, and of constants", `
class WrongIncDec() {
    operator fun inc(): Int = 1
    operator fun dec(): Int = 1
}
fun test() {
    var x = WrongIncDec()
    x++
    --x
}
const val a = 1
const val i1 = 1++
const val i2 = --1
`, []string{"3:INAPPLICABLE_OPERATOR_MODIFIER", "4:INAPPLICABLE_OPERATOR_MODIFIER", "8:RESULT_TYPE_MISMATCH", "9:RESULT_TYPE_MISMATCH", "12:CONST_VAL_WITH_NON_CONST_INITIALIZER", "12:VARIABLE_EXPECTED", "13:CONST_VAL_WITH_NON_CONST_INITIALIZER", "13:VARIABLE_EXPECTED"}},
		{"identity equality of a type parameter and a primitive", `
interface Buffered
interface AIPowered
fun <P> p1(printer: P, s: String) where P : Buffered, P : AIPowered {
    printer === 20
    printer == 20
    printer !== 'c'
}
`, []string{"5:FORBIDDEN_IDENTITY_EQUALS", "6:EQUALITY_NOT_APPLICABLE", "7:FORBIDDEN_IDENTITY_EQUALS"}},
		{"variance conflicts in a typealias's expansion", `
interface I1<S>
interface Out<out T>
typealias A1<S> = I1<S>
typealias AOut<T> = Out<T>
typealias L<T> = List<I1<T>>
class T1<out S> : A1<S>
class T2<out S> { fun f(): A1<S> = TODO() }
class T3<in S> { fun f(): AOut<S> = TODO() }
class T4<out S> { fun f(): List<A1<S>> = TODO() }
class T5<out S> { fun f(): L<S> = TODO() }
abstract class T6<out S> : List<A1<S>>
`, []string{"7:TYPE_VARIANCE_CONFLICT_IN_EXPANDED_TYPE", "8:TYPE_VARIANCE_CONFLICT_IN_EXPANDED_TYPE", "9:TYPE_VARIANCE_CONFLICT_IN_EXPANDED_TYPE", "10:TYPE_VARIANCE_CONFLICT_IN_EXPANDED_TYPE", "11:TYPE_VARIANCE_CONFLICT_ERROR", "12:TYPE_VARIANCE_CONFLICT_ERROR"}},
		{"bounds violated deeper in a typealias's expansion", `
interface I
open class TK<T : I, K : I>
typealias One<X> = TK<X, X>
typealias OneList<X> = List<TK<X, X>>
fun foo1(x: One<Any>) {}
fun foo2(x: OneList<Any>) {}
`, []string{"6:UPPER_BOUND_VIOLATED_IN_TYPEALIAS_EXPANSION", "6:UPPER_BOUND_VIOLATED_IN_TYPEALIAS_EXPANSION", "7:UPPER_BOUND_VIOLATED", "7:UPPER_BOUND_VIOLATED"}},
		{"implementations of different visibilities inherited together", `
abstract class CV { internal val x: Int get() = 10 }
interface IV { val x: Int get() = 10 }
abstract class CC3 : CV(), IV
abstract class CF { internal open fun f() {} }
interface IF { fun f() {} }
abstract class CC5 : CF(), IF
abstract class CH { open fun f() {} }
abstract class CC7 : CH(), IF
abstract class CA { internal abstract val x: Int }
abstract class CA3 : CA(), IV
`, []string{"4:CANNOT_INFER_VISIBILITY", "4:MANY_IMPL_MEMBER_NOT_IMPLEMENTED", "7:CANNOT_INFER_VISIBILITY", "7:MANY_IMPL_MEMBER_NOT_IMPLEMENTED", "9:MANY_IMPL_MEMBER_NOT_IMPLEMENTED"}},
		// The left side of a reference to a static-like member, read as
		// a type where it names a generic class or typealias: without
		// its type arguments it is an error, with them the member
		// ignores them. A companion's extension is the companion's
		// without an expected type, also through a nullable typealias.
		{"static-like members through a generic left side", `
class G<A> { class Nested; companion object { fun cf() {} } }
class NG { class Nested; companion object }
enum class E { X }
typealias GtoG<B> = G<B>
typealias GtoNG<C> = NG
typealias NGtoG = G<String>
typealias TAtoNC = NG?
fun NG.Companion.foo() {}
object Obj
fun Obj?.f3() {}
typealias GTObj<K> = Obj
fun test() {
    G::Nested
    GtoG::Nested
    GtoNG::Nested
    NG<*>::Nested
    G<Int, Int>::Nested
    GTObj?::f3
    G::cf
    G<*>::Nested
    GtoNG<*>::Nested
    NGtoG::Nested
    NG::foo
    TAtoNC::foo
    GTObj<*>?::f3
    E?::values
}
`, []string{"14:WRONG_NUMBER_OF_TYPE_ARGUMENTS", "15:WRONG_NUMBER_OF_TYPE_ARGUMENTS", "16:WRONG_NUMBER_OF_TYPE_ARGUMENTS",
			"17:WRONG_NUMBER_OF_TYPE_ARGUMENTS", "18:WRONG_NUMBER_OF_TYPE_ARGUMENTS", "19:WRONG_NUMBER_OF_TYPE_ARGUMENTS", "20:WRONG_NUMBER_OF_TYPE_ARGUMENTS"}},
		// A return from a function, an anonymous function or a getter
		// with an expression body and no return type, whose value is
		// also checked against the type the body infers. A getter's
		// type is the initializer's, if any; a setter is never one.
		{"returns in expression bodies without a return type", `
fun foo(s: String): String = s
fun test1() = fun() = return 1
fun test3() = fun(): Int = return 1
fun test4() = fun() { return }
fun test5(a: String?) = foo((fun() = return "")())
var a3 = 1
    get() = return field
    set(value) = return Unit
val a1: Int
    get() = return 1
val a2
    get(): Int = return 1
fun foo2(): Int = return 42
fun foo5(b: Boolean) = when (1) { else -> { val foo = if (b) return "" else ""; foo } }
fun foo4(): Int = run { return 42 }
fun foo6() = fun() = run { return@run 1 }
fun foo7() = return 1
fun foo8() = run { return }
val Int.ext get() = return 1
open class B { open fun f() = 1 }
class D : B() { override fun f() = return 1 }
`, []string{"3:RETURN_IN_FUNCTION_WITH_EXPRESSION_BODY_AND_IMPLICIT_TYPE",
			"6:RETURN_IN_FUNCTION_WITH_EXPRESSION_BODY_AND_IMPLICIT_TYPE", "8:RETURN_IN_FUNCTION_WITH_EXPRESSION_BODY_AND_IMPLICIT_TYPE",
			"15:RETURN_IN_FUNCTION_WITH_EXPRESSION_BODY_AND_IMPLICIT_TYPE",
			"18:IMPLICIT_NOTHING_RETURN_TYPE", "18:RETURN_IN_FUNCTION_WITH_EXPRESSION_BODY_AND_IMPLICIT_TYPE", "18:RETURN_TYPE_MISMATCH",
			"19:IMPLICIT_NOTHING_RETURN_TYPE", "19:RETURN_IN_FUNCTION_WITH_EXPRESSION_BODY_AND_IMPLICIT_TYPE", "19:RETURN_TYPE_MISMATCH",
			"20:IMPLICIT_NOTHING_PROPERTY_TYPE", "20:RETURN_IN_FUNCTION_WITH_EXPRESSION_BODY_AND_IMPLICIT_TYPE", "20:RETURN_TYPE_MISMATCH",
			"22:RETURN_IN_FUNCTION_WITH_EXPRESSION_BODY_AND_IMPLICIT_TYPE", "22:RETURN_TYPE_MISMATCH"}},
		// A member delegation implements is what a subclass's override
		// overrides, as K2's direct overridden member, not the members
		// of the interfaces it overrides: D's foo may return a Double,
		// not E's, whose IB is a direct supertype.
		{"override of a member delegation implements", `
interface IA {
    fun foo(): Number
}
interface IB : IA {
    override fun foo(): Int
}
object AImpl : IA {
    override fun foo() = 42
}
abstract class C : IA by AImpl, IB
class D : C() {
    override fun foo(): Double = 3.14
}
class E : C(), IB {
    override fun foo(): Double = 3.14
}
class F : C() {
    override fun foo(): String = ""
}
`, []string{"11:RETURN_TYPE_MISMATCH_BY_DELEGATION", "16:RETURN_TYPE_MISMATCH_ON_OVERRIDE", "19:RETURN_TYPE_MISMATCH_ON_OVERRIDE"}},
		// The class an interface lists, INTERFACE_WITH_SUPERCLASS, is a
		// supertype whose members are found, as in K2 (regressions/kt307.kt).
		{"members of an interface's superclass", `
open class AL {
    fun get(i: Int): Any? = i
    val p: Int = 1
}
interface ALE<T> : AL {
    fun f1(index: Int) = get(index)
    fun f2() = p
}
fun g(a: ALE<String>) = a.get(1)
`, []string{"6:INTERFACE_WITH_SUPERCLASS"}},
		// An anonymous function's declared result rules out a plus whose
		// function type returns another type: x += calls plusAssign
		// (coroutines/inference/plusAssignWithLambda2.kt). A lambda's
		// declared parameter doesn't, as in K2.
		{"plusAssign chosen by an anonymous function's result", `
open class A
operator fun <T> T.plus(x: (T) -> Int) = A()
operator fun <T> T.plusAssign(x: (Int) -> T) {}
fun <T> id(x: T) = x
fun main() {
    var v = A()
    v += id(fun(total): A { return A() })
    v += fun(total): A { return A() }
    v += id { total: Int -> A() }
    v += id(fun(total) = A())
}
`, []string{"10:ASSIGN_OPERATOR_AMBIGUITY", "11:ASSIGN_OPERATOR_AMBIGUITY"}},
		// A generic reference for overloads taking fun interfaces: the one
		// whose result the type parameter's bound meets, as K2, which
		// infers an empty intersection for the other.
		{"a generic reference for overloads of fun interfaces", `
fun interface ISam { fun foo(): Int }
fun interface SSam { fun foo(): String }
fun <T : Number> materializeNumber(): T = null!!
fun ab(s: ISam) = 1
fun ab(s: SSam) = ""
fun t() {
    val x: Int = ab(::materializeNumber)
    val y: String = ab(::materializeNumber)
}
`, []string{"9:INITIALIZER_TYPE_MISMATCH"}},
		// A library's SOURCE-retention annotation has its arguments
		// checked, as kotlinc resolves them (and Nope::class, as any
		// class literal that doesn't resolve, isn't constant).
		{"arguments of library source annotations", `
@Throws(Nope::class)
fun f() {}
@Suppress(x = 1)
fun g() {}
@Suppress(1)
fun h() {}
`, []string{"2:UNRESOLVED_REFERENCE", "2:ANNOTATION_ARGUMENT_MUST_BE_CONST", "4:NAMED_PARAMETER_NOT_FOUND", "6:ARGUMENT_TYPE_MISMATCH"}},
		// An annotation's parameter given twice, by position and then by
		// name, or by name twice.
		{"annotation arguments passed twice", `
annotation class B(val x: Int, val y: Int)
@B(1, x = 2, y = 3)
fun c() {}
@B(x = 1, x = 2, y = 3)
fun d() {}
@Suppress("a", names = ["b"])
fun e() {}
`, []string{"3:ARGUMENT_PASSED_TWICE", "5:ARGUMENT_PASSED_TWICE", "7:ARGUMENT_PASSED_TWICE"}},
		// An overloaded reference that each of two candidates takes one
		// of: as K2, which no longer tells them apart by their function
		// types, the one that isn't generic (kt84299.kt).
		{"an overloaded reference each candidate takes", `
fun <T> foo(x: (Int, T) -> Int) = 1
fun foo(x: (String) -> Int) = ""
fun bar(x: Int, y: Int) = 1
fun bar(x: String) = 1
fun t() {
    val y: String = foo(::bar)
}
`, nil},
		// Candidates on an implicit receiver that a nearer one's DSL
		// marker hides apply only with that error: none applies.
		{"overloads on a receiver a DSL marker hides", `
@DslMarker
annotation class Ann
@Ann
class A
fun A.f(x: Short): Short = x
fun A.f(x: Long): Long = x
@Ann
class B
fun foo(x: A.() -> Unit) {}
fun bar(x: B.() -> Unit) {}
fun test() {
    foo {
        f(1)
        bar {
            f(1)
        }
    }
}
`, []string{"14:OVERLOAD_RESOLUTION_AMBIGUITY", "16:NONE_APPLICABLE"}},
		// A top-level function's name as a value: K2's call of it
		// without arguments, whose errors are reported too.
		{"a function's name as a value", `
fun <K, T> foo(x: (K) -> T): Pair<K, T> = TODO()
fun bar(x: Int) = 1
fun baz() = 1
fun test() {
    val y = foo
    val w = bar
    val v = baz
}
`, []string{"6:CANNOT_INFER_PARAMETER_TYPE", "6:CANNOT_INFER_PARAMETER_TYPE", "6:FUNCTION_CALL_EXPECTED", "6:NO_VALUE_FOR_PARAMETER",
			"7:FUNCTION_CALL_EXPECTED", "7:NO_VALUE_FOR_PARAMETER", "8:FUNCTION_CALL_EXPECTED"}},
		// An operator's or an infix call's arguments are resolved on
		// their own on a receiver that doesn't resolve.
		{"references after an operator of an unresolved receiver", `
val q = undefinedX > ::unwrap
val r = undefinedX + ::unwrap
val s = undefinedX cabc ::unwrap
`, []string{"2:UNRESOLVED_REFERENCE", "2:UNRESOLVED_REFERENCE", "3:UNRESOLVED_REFERENCE", "3:UNRESOLVED_REFERENCE", "4:UNRESOLVED_REFERENCE", "4:UNRESOLVED_REFERENCE"}},
		// An infix call of a function that isn't infix and takes no
		// arguments: its one candidate's errors, as K2.
		{"an infix call of a generic function without parameters", `
class C { fun <T> f() {} }
fun u() = C() f 1
`, []string{"3:CANNOT_INFER_PARAMETER_TYPE", "3:INFIX_MODIFIER_REQUIRED", "3:TOO_MANY_ARGUMENTS"}},
		// One generic candidate given too many arguments: its result
		// doesn't depend on its type parameters, and is checked.
		{"too many arguments for a generic function", `
fun <T> h() {}
val x: String = h(1)
`, []string{"3:CANNOT_INFER_PARAMETER_TYPE", "3:INITIALIZER_TYPE_MISMATCH", "3:TOO_MANY_ARGUMENTS"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := checkErrorNames(t, tc.src)
			slices.Sort(tc.want)
			if !slices.Equal(got, tc.want) {
				t.Errorf("got %s, want %s", strings.Join(got, " "), strings.Join(tc.want, " "))
			}
		})
	}
}

// TestStaticLHSArityAtNames checks that a callable reference's left
// side naming a generic class or typealias without its type arguments
// is an error at the name, after its qualifiers, as in kotlinc.
func TestStaticLHSArityAtNames(t *testing.T) {
	src := `
package a.b
class G<A> { class Nested }
typealias GtoNG<C> = G<Int>
fun test() {
    G::Nested
    a.b.G::Nested
    GtoNG?::Nested
}
`
	want := []string{"6:5:WRONG_NUMBER_OF_TYPE_ARGUMENTS", "7:9:WRONG_NUMBER_OF_TYPE_ARGUMENTS", "8:5:WRONG_NUMBER_OF_TYPE_ARGUMENTS"}
	if got := checkErrors(t, src, true); !slices.Equal(got, want) {
		t.Errorf("got %s, want %s", strings.Join(got, " "), strings.Join(want, " "))
	}
}

// TestReturnInExpressionBodyAt checks where kotlinc reports a return in
// an expression body without a return type, and its value's mismatch
// with the Nothing the body infers.
func TestReturnInExpressionBodyAt(t *testing.T) {
	src := `
fun f() = fun() = return 1
fun g() = return 42
`
	want := []string{"2:19:RETURN_IN_FUNCTION_WITH_EXPRESSION_BODY_AND_IMPLICIT_TYPE",
		"3:11:RETURN_IN_FUNCTION_WITH_EXPRESSION_BODY_AND_IMPLICIT_TYPE", "3:18:RETURN_TYPE_MISMATCH"}
	got := slices.DeleteFunc(checkErrors(t, src, true), func(s string) bool { return strings.HasSuffix(s, ":IMPLICIT_NOTHING_RETURN_TYPE") })
	if !slices.Equal(got, want) {
		t.Errorf("got %s, want %s", strings.Join(got, " "), strings.Join(want, " "))
	}
}

// TestErrorsAtNames checks the errors kotlinc reports at a declaration's
// name, not at its start.
func TestErrorsAtNames(t *testing.T) {
	src := `
annotation class A
abstract class B : A()
class C : B()
fun <T> f() = T::class
private val <T> List<T>.p get() = T::class
`
	want := []string{"3:20:EXTENDING_AN_ANNOTATION_CLASS_ERROR", "3:20:FINAL_SUPERTYPE", "4:7:EXTENDING_AN_ANNOTATION_CLASS_ERROR",
		"5:9:KCLASS_WITH_NULLABLE_TYPE_PARAMETER_IN_SIGNATURE", "5:15:TYPE_PARAMETER_AS_REIFIED",
		"6:25:KCLASS_WITH_NULLABLE_TYPE_PARAMETER_IN_SIGNATURE", "6:35:TYPE_PARAMETER_AS_REIFIED"}
	got := checkErrors(t, src, true)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("got %s, want %s", strings.Join(got, " "), strings.Join(want, " "))
	}
}
