package check

import (
	"context"
	"fmt"
	"os"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/barteo/kotlin-compiler-go/internal/classpath"
	"github.com/barteo/kotlin-compiler-go/internal/syntax"
)

// checkWarnings checks src against the standard library and returns its
// diagnostics, one "line:NAME" per warning and "line:error" per error,
// sorted.
func checkWarnings(t *testing.T, src string) []string {
	t.Helper()
	return checkWarningsWith(t, src, Options{Warnings: true})
}

// checkWarningsWith is checkWarnings with the options opts.
func checkWarningsWith(t *testing.T, src string, opts Options) []string {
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
	ds, err := CheckOptions(context.Background(), []*syntax.File{f}, NewLibrary(cp), 1, nil, opts)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, d := range ds {
		if d.IsWarning() {
			got = append(got, fmt.Sprintf("%d:%s", d.Pos.Line, d.Name))
		} else {
			got = append(got, fmt.Sprintf("%d:error", d.Pos.Line))
		}
	}
	sort.Strings(got)
	return got
}

func TestWarnings(t *testing.T) {
	for _, tc := range []struct {
		name, src string
		want      []string
	}{
		{"@JvmOverloads on an accessor, which has no default values", `
class C(@get:JvmOverloads val v: Int) {
    @get:JvmOverloads val w: Int = 1
    @set:JvmOverloads var u: Int = 1
}
`, []string{"2:OVERLOADS_WITHOUT_DEFAULT_ARGUMENTS", "2:error", "3:OVERLOADS_WITHOUT_DEFAULT_ARGUMENTS", "3:error", "4:OVERLOADS_WITHOUT_DEFAULT_ARGUMENTS", "4:error"}},
		{"a deprecated function named without a call", `
@Deprecated("old") fun old() {}
fun use() = old
`, []string{"3:DEPRECATION", "3:error"}},
		{"is Any? of a dynamic subject", `
fun subject(): dynamic = null
val n = when (subject()) { is Any? -> "" }
val a = when (subject()) { is Any -> ""; else -> "" }
`, []string{"2:error", "3:USELESS_IS_CHECK"}},
		{"error suppression and versions named by constants", `
const val DIAG = "INVISIBLE_REFERENCE"
const val VERSION = "99.9"
@Suppress(DIAG)
fun bar() {}
@SinceKotlin(VERSION)
fun since() {}
`, []string{"4:ERROR_SUPPRESSION", "6:NEWER_VERSION_IN_SINCE_KOTLIN", "6:error"}},
		{"spreads and array comparisons in annotations' arguments", `
@Retention(AnnotationRetention.SOURCE)
@Target(AnnotationTarget.EXPRESSION)
annotation class Ann(vararg val s: String, val x: Int)
annotation class Anno(val i: Boolean)
fun foo() {}
fun test() {
    @Ann(s = *[""], x = 1)
    foo()
    @Ann(s = [""], x = 1)
    foo()
}
@Anno(['1'] == ['2'])
class MyClass
`, []string{"13:ARRAY_EQUALITY_OPERATOR_CAN_BE_REPLACED_WITH_CONTENT_EQUALS", "13:error", "8:REDUNDANT_SPREAD_OPERATOR_IN_NAMED_FORM_IN_ANNOTATION"}},
		{"not-null assertion", `
fun f(s: String, n: String?) {
    s!!.length
    n!!.length
}`, []string{"3:UNNECESSARY_NOT_NULL_ASSERTION"}},
		{"no empty intersection of a call whose argument doesn't fit", `
fun <T, R, C : MutableCollection<in R>> Array<out T>.into(result: C, f: (T) -> R): C = result
fun Array<Int>.ints(): IntArray = into(IntArray(size), { it })
fun Array<Int>.list(): ArrayList<Int> = into(ArrayList<Int>(size), { it })`, []string{"3:error"}},
		{"bounds in a typealias's expansion: errors, in a constructor call too as of Kotlin 2.5", `
class NumColl<T : Collection<Number>>
class Num<T : Number>
typealias NL<T2> = NumColl<List<T2>>
typealias NA<T> = Num<T>
fun f(x: NL<Any>) {}
val direct = NA<Any>()
val nested = NL<Any>()`, []string{"6:error", "7:error", "7:error", "8:error"}},
		{"cast in an argument of a call on a nested implicit receiver", `
class Q
class R { fun take(x: Int) {} }
fun f(a: Q, e: Any, i: Int) {
    with(a) { with(R()) { take(e as Int); e.inc(); take(i as Int) } }
}`, []string{"5:USELESS_CAST"}},
		{"cast of a value a val safe-casts and isn't null", `
interface S { val foo: Int }
fun g(a: Any?): Int {
    val c = a as? S
    if (c != null) {
        println(a as S)
        val x = a as S
        return a.foo + x.foo
    }
    return 0
}`, []string{"6:USELESS_CAST", "7:USELESS_CAST"}},
		{"blank trimMargin prefix in an annotation", `
annotation class Ann(val s: String)
@Ann("".trimMargin(" ")) val a = 1`, []string{"3:TRIM_MARGIN_BLANK_PREFIX", "3:error"}},
		{"JvmOverloads beside IntroducedAt", `
@file:OptIn(ExperimentalVersionOverloading::class)
class C {
    @JvmOverloads
    fun foo(a: Int = 1, @IntroducedAt("1") b: Int = 2) { }
    @kotlin.jvm.JvmOverloads fun bar(a: Int = 1, @IntroducedAt("1") b: Int = 2) { }
}
@JvmOverloads fun top(a: Int = 1, b: Int = 2) { }`, []string{"4:CONFLICT_VERSION_AND_JVM_OVERLOADS_ANNOTATION", "6:CONFLICT_VERSION_AND_JVM_OVERLOADS_ANNOTATION"}},
		{"safe call", `
fun f(s: String, n: String?) {
    s?.length
    n?.length
}`, []string{"3:UNNECESSARY_SAFE_CALL"}},
		{"redundant return", `
fun f1(): Int = return 42
fun f2(): Unit = return
fun f3(): Int = return@f3 1
fun f4(b: Boolean): Int = if (b) return 1 else 2
val a1: Int
    get() = return 1
var a2: Int = 1
    set(value) = return Unit
fun t() = fun(): Int = return 1
class C { fun m(): String = return "" }
fun l() { fun loc(): Int = return 1 }
fun g(): Int { return 1 }`, []string{"10:REDUNDANT_RETURN", "11:REDUNDANT_RETURN", "12:REDUNDANT_RETURN", "2:REDUNDANT_RETURN", "3:REDUNDANT_RETURN", "4:REDUNDANT_RETURN", "7:REDUNDANT_RETURN", "9:REDUNDANT_RETURN"}},
		{"safe assignment: no senseless comparison", `
class K { var x = 0 }
fun f(k: K, n: K?) {
    k?.x = 1
    n?.x = 2
    k?.x++
}`, []string{"4:UNNECESSARY_SAFE_CALL", "6:UNNECESSARY_SAFE_CALL"}},
		{"no warning of a class used as a value, an error", `
class A
fun f() {
    A!!
    val x = A ?: 1
}`, []string{"4:error", "5:error"}},
		{"no cast warning of a bare type without arguments, an error", `
fun <E> foo(y: Any) {
    class Outer<F>
    y as Outer<*>
    y as Outer
}`, []string{"4:UNCHECKED_CAST", "5:error"}},
		{"no safe call warning on super, an error", `
open class A { fun f() {} }
class B : A() {
    fun g() { super?.f() }
}`, []string{"4:error"}},
		{"senseless comparison", `
fun f(s: String, n: String?): Boolean {
    if (s == null) return false
    if (null !== s) return true
    return n != null
}`, []string{"3:SENSELESS_COMPARISON", "4:SENSELESS_COMPARISON"}},
		{"useless elvis", `
fun f(s: String, n: String?) = (s ?: "") + (n ?: "")
`, []string{"2:USELESS_ELVIS"}},
		// As kotlinc, a value of a class whose type argument an
		// unresolved name leaves an error is still not null; not a
		// reference to an unresolved member.
		{"useless elvis on error type arguments", `
class P<A>(val a: A)
fun f() = P(unresolved)!!
fun g() = [unresolved] ?: 1
fun h() = ::unresolved ?: 1
`, []string{"3:UNNECESSARY_NOT_NULL_ASSERTION", "3:error", "3:error", "4:USELESS_ELVIS", "4:error", "4:error", "4:error", "5:error"}},
		{"override by inline", `
interface I {
    fun foo()
    fun bar(): Int
}
class C : I {
    override inline fun foo() {}
    @Suppress("OVERRIDE_BY_INLINE")
    override inline fun bar() = 1
}
open class O : I {
    final override inline fun foo() {}
    override fun bar() = 2
    private inline fun p() {}
}`, []string{"12:NOTHING_TO_INLINE", "12:OVERRIDE_BY_INLINE", "14:NOTHING_TO_INLINE", "7:NOTHING_TO_INLINE", "7:OVERRIDE_BY_INLINE", "9:NOTHING_TO_INLINE"}},
		{"nothing to inline", `
typealias Action = () -> Unit
inline fun plain(x: Int) = x
inline fun withLambda(f: () -> Unit) = f()
inline fun withAlias(f: Action) = f()
inline fun withNoinline(noinline f: () -> Unit) = f
inline fun <reified T> reified(x: Any) = x is T
inline suspend fun susp() {}
inline fun withVararg(vararg fs: () -> Unit) {}
inline fun <T : () -> Unit> bounded(t: T) = t()
inline fun (() -> Unit).receiver() = this()
inline fun withExtType(f: Int.() -> Unit) = 1.f()
@Suppress("NOTHING_TO_INLINE")
inline fun suppressed() {}
inline val prop: Int get() = 1
inline val <reified T> T.ext: Int get() = 1
`, []string{"10:NOTHING_TO_INLINE", "11:NOTHING_TO_INLINE", "3:NOTHING_TO_INLINE", "6:NOTHING_TO_INLINE", "9:NOTHING_TO_INLINE"}},
		{"final upper bound", `
class F
open class O
enum class E { A }
class G<T>
class GO<out T>
fun <T : F> f1() {}
fun <T : O> f2() {}
fun <T : String?> f3() {}
fun <T : E> f4() {}
fun <T : G<String>> f5() {}
fun <T : GO<String>> f6() {}
fun <T> f7() where T : Int {}
interface I { fun <T : Int> m() }
class Impl : I { override fun <T : Int> m() {} }
fun <@Suppress("FINAL_UPPER_BOUND") T : F> f8() {}
class C<T : Unit>
fun <T> f9() where T : Unresolved,
                   T : F {}
`, []string{"12:FINAL_UPPER_BOUND", "13:FINAL_UPPER_BOUND", "14:FINAL_UPPER_BOUND", "17:FINAL_UPPER_BOUND", "18:error", "19:FINAL_UPPER_BOUND", "7:FINAL_UPPER_BOUND"}},
		{"redundant projection", `
class GO<out T>
class GI<in T>
class G<T>
typealias TL<T> = List<T>
fun f1(a: List<out String>) {}
fun f2(b: GO<out Int>) {}
fun f3(c: GI<in Int>) {}
fun f4(d: G<out Int>) {}
fun f5(e: TL<out Int>) {}
fun f6(g: MutableList<out Int>) {}
`, []string{"10:REDUNDANT_PROJECTION", "6:REDUNDANT_PROJECTION", "7:REDUNDANT_PROJECTION", "8:REDUNDANT_PROJECTION"}},
		{"platform class mapped to kotlin", `
import java.lang.Integer
fun f1(x: java.lang.Integer) {}
fun f2(x: Integer) {}
fun f3(x: List<Int>, y: Comparable<Int>, z: Any) {}
fun f4(x: java.util.List<Int>) {}
fun f5() = java.lang.Object()
fun f6() = Any()
val v = java.lang.String::class
fun f7(x: Any) = x is java.lang.Number
`, []string{"10:PLATFORM_CLASS_MAPPED_TO_KOTLIN", "2:PLATFORM_CLASS_MAPPED_TO_KOTLIN", "3:PLATFORM_CLASS_MAPPED_TO_KOTLIN", "4:PLATFORM_CLASS_MAPPED_TO_KOTLIN", "6:PLATFORM_CLASS_MAPPED_TO_KOTLIN", "7:PLATFORM_CLASS_MAPPED_TO_KOTLIN"}},
		{"platform class mapped to kotlin: kotlin.jvm.functions", `
import kotlin.jvm.functions.Function0
import kotlin.jvm.functions.Function2 as F2
class Mine : Function0<Int> { override fun invoke() = 1 }
class Mine2 : F2<Int, Int, Int> { override fun invoke(p1: Int, p2: Int) = 1 }
fun f1(f: Function0<Int>, g: kotlin.jvm.functions.Function1<Int, Int>) {}
fun f2(h: Function1<Int, Int>, i: kotlin.Function1<Int, Int>, j: (Int) -> Int) {}
`, []string{"2:PLATFORM_CLASS_MAPPED_TO_KOTLIN", "3:PLATFORM_CLASS_MAPPED_TO_KOTLIN", "4:PLATFORM_CLASS_MAPPED_TO_KOTLIN", "5:PLATFORM_CLASS_MAPPED_TO_KOTLIN", "6:PLATFORM_CLASS_MAPPED_TO_KOTLIN", "6:PLATFORM_CLASS_MAPPED_TO_KOTLIN"}},
		{"java class itself cast and compared as the kotlin class", `
@file:Suppress("PLATFORM_CLASS_MAPPED_TO_KOTLIN")
fun f(s: String, cs: CharSequence, jcs: java.lang.CharSequence, l: List<Int>, jl: java.util.List<Int>) {
    s as java.lang.CharSequence
    cs as java.lang.CharSequence
    jcs as String
    jcs as CharSequence
    l as java.util.List<Int>
    jl as MutableList<Int>
    if ("a" == jcs) {}
    if (jl == l) {}
    jcs as Int
}
`, []string{"12:CAST_NEVER_SUCCEEDS", "8:UNCHECKED_CAST", "9:UNCHECKED_CAST"}},
		{"subclass of a java class itself cast as the kotlin class", `
@file:Suppress("PLATFORM_CLASS_MAPPED_TO_KOTLIN")
abstract class JSub : java.lang.CharSequence
abstract class Sub : CharSequence
fun f(js: JSub, s: Sub) {
    js as CharSequence
    s as java.lang.CharSequence
    js as Sub
}
`, []string{"8:CAST_NEVER_SUCCEEDS"}},
		{"opt-in annotation class used as an annotation", `
@RequiresOptIn(level = RequiresOptIn.Level.WARNING)
annotation class Exp
@Exp
annotation class EAnno
@EAnno fun f1() {}
fun f2(@EAnno p: String) {}
@Exp @EAnno fun f3() {}
@OptIn(Exp::class) @EAnno class C
fun f4() {
    @EAnno fun local() {}
}
val v = @EAnno fun() {}
fun f5(p: @EAnno String) {}
fun f6(): @EAnno Unit {}
@OptIn(Exp::class) fun f7(p: @EAnno String) {}
`, []string{"11:OPT_IN_USAGE", "13:OPT_IN_USAGE", "13:RUNTIME_ANNOTATION_ON_LAMBDA_IS_NOT_RETAINED", "14:OPT_IN_USAGE", "14:error", "15:OPT_IN_USAGE", "15:error", "16:error", "6:OPT_IN_USAGE", "7:OPT_IN_USAGE"}},
		{"opt-in class literals, in annotations' arguments too", `
import kotlin.reflect.KClass
annotation class VarargAnno(vararg val kClass: KClass<*>)
annotation class ArrayAnno(val kClass: Array<KClass<*>>)
@RequiresOptIn(level = RequiresOptIn.Level.WARNING)
annotation class Marker
@Marker
class Marked
val x = Marked::class
@OptIn(Marker::class) val y = Marked::class
@VarargAnno(String::class, Marked::class)
fun a() = Unit
@VarargAnno(@OptIn(Marker::class) Marked::class, (@OptIn(Marker::class) Marked)::class)
fun b() = Unit
@ArrayAnno(arrayOf(String::class, *@OptIn(Marker::class)[String::class, Marked::class]))
fun c() = Unit
@VarargAnno(@OptIn(Marker::class) String::class, Marked::class)
fun d() = Unit
`, []string{"11:OPT_IN_USAGE", "17:OPT_IN_USAGE", "9:OPT_IN_USAGE"}},
		{"opt-in typealias as a local's declared type", `
@RequiresOptIn(level = RequiresOptIn.Level.WARNING)
@Target(AnnotationTarget.TYPEALIAS, AnnotationTarget.FUNCTION)
annotation class Exp
@Exp typealias TA = String
@OptIn(Exp::class) fun g() {
    val s: TA = ""
    s.hashCode()
}
fun f() {
    val s: TA = ""
    s.hashCode()
}
`, []string{"11:OPT_IN_USAGE", "12:OPT_IN_USAGE"}},
		{"an object named through its class or package is an unused expression", `
package a.b
class A { object O { val p = 1 }; companion object { val q = 2 } }
object Obj { val r = 3 }
fun f() {
    A.O
    A.Companion
    a.b.Obj
    String.Companion
    A.O.p
    A.q
    Obj.r
}
`, []string{"6:UNUSED_EXPRESSION", "7:UNUSED_EXPRESSION", "8:UNUSED_EXPRESSION", "9:UNUSED_EXPRESSION"}},
		{"published properties, and the components of data classes, in public inline functions", `
data class D(@property:PublishedApi internal val x: Int, val y: Int)
data class F(@PublishedApi internal val w: Int)
inline fun use(data: D, f: F) {
    data.x + f.w
    val (c1, c2) = data
    val (_, c3) = data
    val (c4) = f
    for ((c5) in listOf(f)) {}
    c1 + c2 + c3 + c4
}
internal inline fun use2(f: F) = f.let { (w) -> w }
`, []string{"12:NOTHING_TO_INLINE", "4:NOTHING_TO_INLINE", "6:error", "7:error", "8:error", "9:error"}},
		{"a fun interface's SAM constructor beats a less specific function of its name", `
fun interface Foo<T> { fun get(): T }
fun <T> Foo(value: T): T = value
fun <T> consume(t: T) {}
fun test() {
    consume<Foo<String>>(Foo { "" })
    consume<() -> String>(Foo { "" })
}
`, []string{"7:error"}},
		{"redundant conversion in an annotation argument", `
annotation class Ann(val a: Double, val b: Double)
@Ann(1.toDouble(), 1.5.toDouble()) class C
`, []string{"3:REDUNDANT_CALL_OF_CONVERSION_METHOD"}},
		{"a mutable collection's members are Kotlin's, not platform types", `
fun f(l: MutableList<String>, m: MutableMap<String, Int>) {
    val s = l.get(0)
    println(s as String)
    val t = l[0]
    println(t as String)
    println(buildList { add(""); val e = get(0); println(e as String) })
    val i = l.iterator()
    i.remove()
    println(m.get("") as Int?)
}
`, []string{"10:USELESS_CAST", "4:USELESS_CAST", "6:USELESS_CAST", "7:USELESS_CAST"}},
		{"platform class type argument", `
fun <T> id(t: T) = t
fun f1() = java.lang.Integer::class.java
fun f2() = Integer::class.javaObjectType
fun f3() = id(java.lang.Long::class.java)
fun f4() = listOf(java.lang.Integer::class)
fun f5() = Int::class.java
fun f6() = java.lang.Character::class.java.name
`, []string{"3:PLATFORM_CLASS_MAPPED_TO_KOTLIN", "4:PLATFORM_CLASS_MAPPED_TO_KOTLIN", "5:PLATFORM_CLASS_MAPPED_TO_KOTLIN", "8:PLATFORM_CLASS_MAPPED_TO_KOTLIN"}},
		{"no tail calls found", `
tailrec fun t1(n: Int): Int = if (n == 0) 0 else t1(n - 1)
tailrec fun t2(n: Int): Int = 1
tailrec fun t3(n: Int): Int = 1 + t3(n - 1)
tailrec fun t5(n: Int) { while (n > 0) t5(n - 1) }
class K { tailrec fun Int.t6(): Int = (this - 1).t6() }
@Suppress("x")
tailrec
fun t7(n: Int) {}
val t8 = tailrec fun() {}
fun t9() {
    tailrec fun() {}
    fun() {}
}
`, []string{"10:NO_TAIL_CALLS_FOUND", "12:NO_TAIL_CALLS_FOUND", "12:UNUSED_EXPRESSION", "13:UNUSED_EXPRESSION",
			"3:NO_TAIL_CALLS_FOUND", "4:NON_TAIL_RECURSIVE_CALL", "4:NO_TAIL_CALLS_FOUND", "5:NON_TAIL_RECURSIVE_CALL", "5:NO_TAIL_CALLS_FOUND", "8:NO_TAIL_CALLS_FOUND"}},
		{"useless cast", `
fun <T> g(): T = TODO()
fun f(s: String, a: Any) {
    s as String
    a as String
    g<String>() as String
    val x = g() as String
    1 as Int
}`, []string{"4:USELESS_CAST", "8:INTEGER_LITERAL_CAST_INSTEAD_OF_TO_CALL"}},
		{"generics and platform types", `
fun <T> f(t: T, v: T, u: List<T>) {
    t?.hashCode()
    if (v == null) return
    t!!
    System.getProperty("a")!!.length
    System.getProperty("a")?.length
    u.first()!!
}`, nil},
		{"after a smart cast", `
fun f(n: String?) {
    if (n != null) n!!.length
}`, []string{"3:UNNECESSARY_NOT_NULL_ASSERTION"}},
		{"deprecation", `
@Deprecated("use g") fun old() {}
@Deprecated("no", level = DeprecationLevel.ERROR) fun gone() {}
fun f() {
    old()
    gone()
}`, []string{"5:DEPRECATION", "6:error"}},
		{"deprecated local delegate operators", `
import kotlin.reflect.KProperty
class S
@Deprecated("get") operator fun S.getValue(t: Any?, p: KProperty<*>) = 1
@Deprecated("set") operator fun S.setValue(t: Any?, p: KProperty<*>, v: Int) {}
fun f(s: S) {
    val a by s
    var b by s
    b = a
}`, []string{"7:DEPRECATION", "8:DEPRECATION", "8:DEPRECATION"}},
		{"suppressed warnings", `
@Deprecated("use g") fun old() {}
@Suppress("DEPRECATION") fun f() { old() }
fun g(s: String) {
    @Suppress("UNNECESSARY_NOT_NULL_ASSERTION") val n = s!!
    @Suppress("warnings") val m = s?.length
    s!!
}
@Suppress("warnings") fun h(@Suppress("DEPRECATION") p: Unit = old()) = 1 as Int
`, []string{"7:UNNECESSARY_NOT_NULL_ASSERTION"}},
		{"division by a const zero in an annotation", `
annotation class Ann(val i: Int)
const val z = 0
@Ann(1 / z) val a = 1
@Ann(2 * 1.rem(z)) val b = 1
val c = 1 / z
@Ann(1 / 0) val d = 1
`, []string{"4:DIVISION_BY_ZERO", "4:error", "5:DIVISION_BY_ZERO", "5:error", "7:DIVISION_BY_ZERO", "7:error"}},
		{"abstract tailrec", `
abstract class H {
    abstract tailrec fun f(x: Int)
    open tailrec fun g(x: Int) { g(x) }
}
interface I { tailrec fun h(x: Int) }
`, []string{"3:NO_TAIL_CALLS_FOUND", "3:error", "4:error", "6:NO_TAIL_CALLS_FOUND", "6:error"}},
		{"error suppression", `
@Suppress("TYPE_MISMATCH")
fun f(): Int = ""
`, []string{"2:ERROR_SUPPRESSION"}},
		{"silent error suppression", `
@Deprecated("no", level = DeprecationLevel.ERROR) fun gone() {}
@Suppress("type_mismatch")
fun f(): Int = ""
@Suppress("DEPRECATION_ERROR")
fun g() = gone()
interface I {
    @Suppress("INAPPLICABLE_JVM_NAME")
    @JvmName("h")
    fun h()
}
`, nil},
		{"checks and casts of a type with a placeholder argument", `
class Foo<K>
fun f() {
    val o = object : Foo<_>() {}
    val p = object : _ {}
    if (o is _) {}
    if (o is Foo<_>) {}
    p as _
    p as Foo<_>
}
`, []string{"4:error", "4:error", "5:error", "6:error", "7:USELESS_IS_CHECK", "7:error", "8:error", "9:CAST_NEVER_SUCCEEDS", "9:error"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := checkWarnings(t, tc.src)
			if strings.Join(got, "\n") != strings.Join(tc.want, "\n") {
				t.Errorf("got\n\t%s\nwant\n\t%s", strings.Join(got, "\n\t"), strings.Join(tc.want, "\n\t"))
			}
		})
	}
}

func TestWarningsElvisNothing(t *testing.T) {
	got := checkWarnings(t, `fun f(): String = TODO() ?: ""
fun g(s: String?) = run { s } ?: ""
`)
	if strings.Join(got, ",") != "1:USELESS_ELVIS" {
		t.Errorf("got %v, want 1:USELESS_ELVIS", got)
	}
}

func TestWarningsUncheckedCast(t *testing.T) {
	got := checkWarnings(t, `fun <T> f(a: Any, l: List<*>, c: Collection<String>, s: String, m: Any, n: Any, o: Any, p: Any, q: Any): T {
    a as List<String>
    l as List<Int>
    m as? Map<String, Int>
    n as List<*>
    o as List<Any?>
    c as List<String>
    s as Comparable<String>
    p as Array<String>
    q as (Int) -> String
    return null as T
}
inline fun <reified R> g(a: Any) = a as R
fun <T> h(a: Any, t: T?) {
    a as T
    t as T
}
`)
	want := "10:UNCHECKED_CAST,11:UNCHECKED_CAST,15:UNCHECKED_CAST,16:UNCHECKED_CAST,2:UNCHECKED_CAST,3:UNCHECKED_CAST,4:UNCHECKED_CAST,9:UNCHECKED_CAST"
	if strings.Join(got, ",") != want {
		t.Errorf("got %v, want %s", got, want)
	}
}

func TestWarningsUncheckedCastFixedSupertypeArg(t *testing.T) {
	// KTest's K doesn't follow from KI<String>: KTest<K> : KI<String>.
	got := checkWarnings(t, `interface KI<K>
interface KTest<K> : KI<String>
interface KSame<K> : KI<K>
fun m(z: KI<String>) {
    z as KTest<Int>
    z as KSame<String>
}
`)
	if want := "5:UNCHECKED_CAST"; strings.Join(got, ",") != want {
		t.Errorf("got %v, want %s", got, want)
	}
}

func TestWarningsFileSuppress(t *testing.T) {
	got := checkWarnings(t, `@file:Suppress("UNNECESSARY_SAFE_CALL")
fun f(s: String) = s?.length
`)
	if len(got) != 0 {
		t.Errorf("got %v, want none", got)
	}
}

// TestWarningsExperimental checks the warnings of kotlinc's experimental
// checkers, which are reported only on request.
func TestWarningsExperimental(t *testing.T) {
	src := `
fun f(x: Int) {
    println($$"plain")
    println($"x")
    println($"x$x")
    println($$"$$x")
    println($$"a$b")
    println($$"a${'$'}")
    println($$"a$` + "`b`" + `")
    println($$"$%")
    println("$%")
    println($$"""
        raw
    """)
}`
	if got := checkWarnings(t, src); len(got) != 0 {
		t.Errorf("without the option: %v, want none", got)
	}
	got := checkWarningsWith(t, src, Options{Warnings: true, ExperimentalWarnings: true})
	want := []string{"10:REDUNDANT_INTERPOLATION_PREFIX", "12:REDUNDANT_INTERPOLATION_PREFIX", "3:REDUNDANT_INTERPOLATION_PREFIX", "4:REDUNDANT_INTERPOLATION_PREFIX", "5:REDUNDANT_INTERPOLATION_PREFIX"}
	if strings.Join(got, " ") != strings.Join(want, " ") {
		t.Errorf("got %v, want %v", got, want)
	}
}

// TestWarningsCasts checks the warnings of type checks and casts whose
// outcome the types decide against those kotlinc reports of
// testdata/casts.kt.
func TestWarningsCasts(t *testing.T) {
	checkReference(t, "testdata/casts.kt", Options{Warnings: true})
}

// TestWarningsContractConds checks the null comparisons and type checks
// of contracts' conditions against those kotlinc reports of
// testdata/contractconds.kt.
func TestWarningsContractConds(t *testing.T) {
	checkReference(t, "testdata/contractconds.kt", Options{Warnings: true})
}

// TestWarningsIdentity checks the warnings of identity comparisons of
// primitives against those kotlinc reports of testdata/identity.kt.
func TestWarningsIdentity(t *testing.T) {
	checkReference(t, "testdata/identity.kt", Options{Warnings: true})
}

// TestWarningsAtomic checks the warnings of compare-and-set calls on
// atomic references of primitives and value classes against those of
// testdata/atomic.kt.
func TestWarningsAtomic(t *testing.T) {
	checkReference(t, "testdata/atomic.kt", Options{Warnings: true})
}

// TestWarningsTailrec checks the warnings of tailrec functions' calls of
// themselves against those of testdata/tailrec.kt.
func TestWarningsTailrec(t *testing.T) {
	checkReference(t, "testdata/tailrec.kt", Options{Warnings: true})
}

// TestWarningsOverrideDeprecation checks the warnings of overrides of
// deprecated members against those of testdata/overridedepr.kt.
func TestWarningsOverrideDeprecation(t *testing.T) {
	checkReference(t, "testdata/overridedepr.kt", Options{Warnings: true})
}

// TestWarningsDeadClass checks the warnings of the code of classes that
// their initialization can't run against those kotlinc reports with
// -Wextra of testdata/deadclass.kt, and that there are none without it.
func TestWarningsDeadClass(t *testing.T) {
	checkReference(t, "testdata/deadclass.kt", Options{Warnings: true, ExtraWarnings: true})
	b, err := os.ReadFile("testdata/deadclass.kt")
	if err != nil {
		t.Fatal(err)
	}
	for _, g := range checkWarningsWith(t, string(b), Options{Warnings: true}) {
		if strings.HasSuffix(g, ":UNREACHABLE_CODE") {
			t.Errorf("without ExtraWarnings: %s", g)
		}
	}
}

// TestWarningsInlineClass checks the warnings of the deprecated inline
// classes against those of testdata/inlineclass.kt.
func TestWarningsInlineClass(t *testing.T) {
	checkReference(t, "testdata/inlineclass.kt", Options{Warnings: true})
}

// TestWarningsMisplacedConstraints checks the warnings of type
// parameters' bounds declared both with them and in a where clause
// against those of testdata/misplaced.kt.
func TestWarningsMisplacedConstraints(t *testing.T) {
	checkReference(t, "testdata/misplaced.kt", Options{Warnings: true})
}

// TestWarningsReflection checks the warnings of uses of kotlin.reflect
// that need kotlin-reflect, which the tests' class path hasn't, against
// those of testdata/reflect.kt.
func TestWarningsReflection(t *testing.T) {
	checkReference(t, "testdata/reflect.kt", Options{Warnings: true})
}

// TestWarningsConversions checks the warnings of redundant conversions
// and of == of arrays against those of testdata/conversions.kt.
func TestWarningsConversions(t *testing.T) {
	checkReference(t, "testdata/conversions.kt", Options{Warnings: true})
}

// TestWarningsEmptyRange checks the warnings of empty ranges against
// those kotlinc reports with -Xuse-fir-experimental-checkers of
// testdata/emptyrange.kt, and that there are none without it, even with
// -Wextra.
func TestWarningsEmptyRange(t *testing.T) {
	checkReference(t, "testdata/emptyrange.kt", Options{Warnings: true, ExperimentalWarnings: true})
	b, err := os.ReadFile("testdata/emptyrange.kt")
	if err != nil {
		t.Fatal(err)
	}
	for _, g := range checkWarningsWith(t, string(b), Options{Warnings: true, ExtraWarnings: true}) {
		if strings.HasSuffix(g, ":EMPTY_RANGE") {
			t.Errorf("without ExperimentalWarnings: %s", g)
		}
	}
}

// TestWarningsUnused checks the warnings of unused expressions against
// those kotlinc reports of testdata/unused.kt.
func TestWarningsUnused(t *testing.T) {
	checkReference(t, "testdata/unused.kt", Options{Warnings: true})
}

// TestWarningsUnusedVar checks the warnings of unused local variables
// and assignments against those kotlinc reports with -Wextra of
// testdata/unusedvar.kt.
func TestWarningsUnusedVar(t *testing.T) {
	checkReference(t, "testdata/unusedvar.kt", Options{Warnings: true, ExtraWarnings: true})
}

// TestWarningsExpectRedundant checks the redundant visibility modifiers
// and Unit return types of expect declarations against those kotlinc
// reports with -Wextra of testdata/expectredundant.kt's declarations, the
// expect ones in a common source set.
func TestWarningsExpectRedundant(t *testing.T) {
	checkReference(t, "testdata/expectredundant.kt", Options{Warnings: true, ExtraWarnings: true, ExpectActualClasses: true})
}

// TestWarningsShadow checks the warnings of extensions that members
// shadow against kotlinc's, which testdata/shadow.kt records.
// TestWarningsErrorSuppression checks the warnings of the error names in
// the @Suppress annotations of testdata/suppress.kt against kotlinc's.
func TestWarningsErrorSuppression(t *testing.T) {
	checkReference(t, "testdata/suppress.kt", Options{Warnings: true})
}

// TestWarningsDivision checks the warnings of division by zero against
// kotlinc's of testdata/divide.kt.
func TestWarningsDivision(t *testing.T) {
	checkReference(t, "testdata/divide.kt", Options{Warnings: true})
}

// TestWarningsRedundantElse checks the warnings of redundant else
// branches against kotlinc's of testdata/when.kt.
func TestWarningsRedundantElse(t *testing.T) {
	checkReference(t, "testdata/when.kt", Options{Warnings: true})
}

// TestWarningsEnumComparison checks the warnings of comparisons of
// nullable enums against kotlinc's of testdata/enums.kt.
func TestWarningsEnumComparison(t *testing.T) {
	checkReference(t, "testdata/enums.kt", Options{Warnings: true})
}

func TestWarningsShadow(t *testing.T) {
	checkReference(t, "testdata/shadow.kt", Options{Warnings: true})
}

// TestWarningsUnreachable checks the warnings of unreachable code against
// those kotlinc reports with -Wextra of testdata/unreachable.kt, and that
// there are none without it.
func TestWarningsUnreachable(t *testing.T) {
	checkReference(t, "testdata/unreachable.kt", Options{Warnings: true, ExtraWarnings: true})
	b, err := os.ReadFile("testdata/unreachable.kt")
	if err != nil {
		t.Fatal(err)
	}
	for _, g := range checkWarningsWith(t, string(b), Options{Warnings: true}) {
		if strings.HasSuffix(g, ":UNREACHABLE_CODE") {
			t.Errorf("without ExtraWarnings: %s", g)
		}
	}
}

// checkReference checks the warnings of file, with options opts, against
// those named by the comment that ends each of its lines: each name once,
// however many times kotlinc reports it on the line.
func checkReference(t *testing.T, file string, opts Options) {
	t.Helper()
	opts = kotlincDefaults(opts)
	b, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	var want []string
	for i, line := range strings.Split(string(b), "\n") {
		if _, names, ok := strings.Cut(line, " // "); ok && !strings.HasPrefix(line, "//") {
			for _, n := range strings.Fields(names) {
				want = append(want, fmt.Sprintf("%d:%s", i+1, n))
			}
		}
	}
	sort.Strings(want)
	// A line may have a warning more than once, at several columns.
	if got := slices.Compact(checkWarningsWith(t, string(b), opts)); strings.Join(got, " ") != strings.Join(want, " ") {
		t.Errorf("%s: got  %v\nwant %v", file, got, want)
	}
}

// kotlincDefaults returns opts with kotlinc's default return value
// checker, -Xreturn-value-checker=check, which the reference files'
// warnings include, unless opts asks for full mode.
func kotlincDefaults(opts Options) Options {
	if opts.ReturnValues == ReturnValueDisable {
		opts.ReturnValues = ReturnValueCheck
	}
	return opts
}

// checkReferenceFiles is checkReference of file, the last of files, all
// checked together, of which the warnings of the others aren't judged.
func checkReferenceFiles(t *testing.T, opts Options, files ...string) {
	t.Helper()
	opts = kotlincDefaults(opts)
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
	var fs []*syntax.File
	var want []string
	for i, name := range files {
		b, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		f, errs := syntax.Parse(name, string(b))
		if len(errs) > 0 {
			t.Fatal(errs[0])
		}
		fs = append(fs, f)
		if i < len(files)-1 {
			continue
		}
		for j, line := range strings.Split(string(b), "\n") {
			if _, names, ok := strings.Cut(line, " // "); ok && !strings.HasPrefix(line, "//") {
				for _, n := range strings.Fields(names) {
					want = append(want, fmt.Sprintf("%d:%s", j+1, n))
				}
			}
		}
	}
	ds, err := CheckOptions(context.Background(), fs, NewLibrary(cp), 1, nil, opts)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	last := files[len(files)-1]
	for _, d := range ds {
		switch {
		case d.File != last:
		case d.IsWarning():
			got = append(got, fmt.Sprintf("%d:%s", d.Pos.Line, d.Name))
		default:
			got = append(got, fmt.Sprintf("%d:error", d.Pos.Line))
		}
	}
	sort.Strings(got)
	sort.Strings(want)
	if got = slices.Compact(got); strings.Join(got, " ") != strings.Join(want, " ") {
		t.Errorf("%s: got  %v\nwant %v", last, got, want)
	}
}

// TestWarningsBackingField checks the warnings of explicit backing
// fields of their properties' types against kotlinc's of
// testdata/backingfield.kt.
func TestWarningsBackingField(t *testing.T) {
	checkReference(t, "testdata/backingfield.kt", Options{Warnings: true})
}

// TestWarningsInferredInvisible checks the warnings of inferred types
// that name a class the code can't see against kotlinc's of
// testdata/inferredvis/b.kt.
func TestWarningsInferredInvisible(t *testing.T) {
	checkReferenceFiles(t, Options{Warnings: true}, "testdata/inferredvis/a.kt", "testdata/inferredvis/b.kt")
}

func TestWarningsNullOperators(t *testing.T) {
	checkReference(t, "testdata/nullops.kt", Options{Warnings: true})
}

// TestWarningsDeprecation checks the DEPRECATION warnings of
// testdata/deprecation.kt.
func TestWarningsDeprecation(t *testing.T) {
	checkReference(t, "testdata/deprecation.kt", Options{Warnings: true})
}

// TestWarningsNullCast checks the elvis, cast, safe call and null
// condition warnings of testdata/nullcast.kt.
// TestWarningsNullSmartCasts checks the null checks and casts that the
// smart casts of is Any, of safe calls and casts, and of a value that is
// always null decide, and casts of platform types.
// TestWarningsAliasBounds checks the deprecation warnings of bounds in
// typealias expansions against kotlinc's of testdata/aliasbounds.kt.
func TestWarningsAliasBounds(t *testing.T) {
	checkReference(t, "testdata/aliasbounds.kt", Options{Warnings: true})
}

// TestWarningsInferredBounds checks the warnings of type arguments a call
// infers out of a bound over its other type parameters against kotlinc's
// of testdata/inferredbounds.kt.
func TestWarningsInferredBounds(t *testing.T) {
	checkReference(t, "testdata/inferredbounds.kt", Options{Warnings: true})
}

// TestWarningsNestedBounds checks an argument's call's type argument out of
// its bound by the type an outer call's variable is fixed to, as kotlinc
// 2.5.0 reports it: the outer call's TYPE_MISMATCH, and the argument's
// call's UPPER_BOUND_VIOLATED (cstWithTypeContainingNonFixedVariable).
// Out of it by
// the parameter's type the argument call is passed for, the argument
// call's CANNOT_INFER_PARAMETER_TYPE and ARGUMENT_TYPE_MISMATCH.
func TestWarningsNestedBounds(t *testing.T) {
	got := checkWarnings(t, `fun <T> select(x: T, y: T): T = x
open class Inv<K>
class SubInv<V> : Inv<V>()
fun <K : Number> create(): Inv<K> = TODO()
fun take(x: Inv<String>) {}
fun f() {
    select(SubInv<String>(),
        create())
    take(create())
}
`)
	if want := "7:error,8:error,9:error,9:error"; strings.Join(got, ",") != want {
		t.Errorf("got %v, want %s", got, want)
	}
}

// TestWarningsUncheckedBounds checks type arguments whose bounds K2
// checks only once the call is complete, as kotlinc 2.5.0 reports them,
// errors:
// a provideDelegate's, of a delegate whose type is inferred with its
// operators, whose result then has no getValue (KT-61077), and one
// inferred for a call given too few type arguments (kt51148).
func TestWarningsUncheckedBounds(t *testing.T) {
	got := checkWarnings(t, `import kotlin.reflect.KProperty
class Box<V>
fun <T : CharSequence> materialize(): Box<T> = TODO()
operator fun <K : Comparable<K>> Box<K>.provideDelegate(receiver: Any?, property: KProperty<*>): K = TODO()
operator fun <Q> Q.getValue(thisRef: Any?, property: KProperty<*>): Q = TODO()
val test: CharSequence by materialize()
fun local() {
    val x: CharSequence by materialize()
}
interface Sh<V>
enum class En { A }
fun <V, T> some(): String where T : Enum<T>, T : Sh<V> = ""
fun g() = some<En>()
`)
	slices.Sort(got)
	if want := "13:error,13:error,6:error,6:error,8:error,8:error"; strings.Join(got, ",") != want {
		t.Errorf("got %v, want %s", got, want)
	}
}

// TestWarningsEmptyIntersection checks the warnings of type arguments
// inferred as empty intersections against kotlinc's of
// testdata/emptyinter.kt.
func TestWarningsEmptyIntersection(t *testing.T) {
	checkReference(t, "testdata/emptyinter.kt", Options{Warnings: true})
}

func TestWarningsNullSmartCasts(t *testing.T) {
	checkReference(t, "testdata/nullsmart.kt", Options{Warnings: true})
}

func TestWarningsNullCast(t *testing.T) {
	checkReference(t, "testdata/nullcast.kt", Options{Warnings: true})
}

// TestWarningsModality checks the warnings of redundant modality
// modifiers against those kotlinc reports with -Wextra of
// testdata/modality.kt, and that there are none without it.
func TestWarningsModality(t *testing.T) {
	checkReference(t, "testdata/modality.kt", Options{Warnings: true, ExtraWarnings: true})
	b, err := os.ReadFile("testdata/modality.kt")
	if err != nil {
		t.Fatal(err)
	}
	for _, g := range checkWarningsWith(t, string(b), Options{Warnings: true}) {
		if strings.HasSuffix(g, ":REDUNDANT_MODALITY_MODIFIER") {
			t.Errorf("without ExtraWarnings: %s", g)
		}
	}
}

// TestWarningsParamName checks the PARAMETER_NAME_CHANGED_ON_OVERRIDE
// warnings of testdata/paramname.kt.
func TestWarningsParamName(t *testing.T) {
	checkReference(t, "testdata/paramname.kt", Options{Warnings: true})
}

// TestWarningsJavaAnnotations checks the DEPRECATED_JAVA_ANNOTATION
// warnings of testdata/javaannotations.kt.
func TestWarningsJavaAnnotations(t *testing.T) {
	checkReference(t, "testdata/javaannotations.kt", Options{Warnings: true})
}

// TestWarningsJDKList checks the deprecations of the JDK 21 members of
// the collection interfaces that K2 hides, by testdata/jdklist.kt, with a
// JDK that has them.
func TestWarningsJDKList(t *testing.T) {
	jdk, err := classpath.FindJDK()
	if err != nil {
		t.Skip(err)
	}
	cp, err := classpath.Open(jdk, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !cp.Has("java/util/SequencedCollection") {
		t.Skip("the JDK is older than 21")
	}
	checkReference(t, "testdata/jdklist.kt", Options{Warnings: true})
}

// TestWarningsConcurrentMap checks the warnings of extensions on
// ConcurrentMap called on a ConcurrentHashMap against kotlinc's warnings
// of testdata/concurrentmap.kt.
func TestWarningsConcurrentMap(t *testing.T) {
	checkReference(t, "testdata/concurrentmap.kt", Options{Warnings: true})
}

// TestStringJDKMembers checks the JDK members of kotlin.String by
// testdata/stringjdk.kt.
func TestStringJDKMembers(t *testing.T) {
	checkReference(t, "testdata/stringjdk.kt", Options{Warnings: true})
}

// TestWarningsJavaField checks PROPERTY_HIDES_JAVA_FIELD by
// testdata/javafield.kt.
func TestWarningsJavaField(t *testing.T) {
	checkReference(t, "testdata/javafield.kt", Options{Warnings: true})
}

// TestWarningsSupertypeParamNames checks
// DIFFERENT_NAMES_FOR_THE_SAME_PARAMETER_IN_SUPERTYPES by
// testdata/supernames.kt.
func TestWarningsSupertypeParamNames(t *testing.T) {
	checkReference(t, "testdata/supernames.kt", Options{Warnings: true})
}

// TestWarningsDelegationHides checks
// DELEGATED_MEMBER_HIDES_SUPERTYPE_OVERRIDE by
// testdata/delegationhides.kt.
func TestWarningsDelegationHides(t *testing.T) {
	checkReference(t, "testdata/delegationhides.kt", Options{Warnings: true})
}

// TestWarningsModifiers checks the warnings of modifiers that have no
// effect or are redundant against kotlinc's of testdata/modifiers.kt.
func TestWarningsModifiers(t *testing.T) {
	checkReference(t, "testdata/modifiers.kt", Options{Warnings: true})
}

// TestWarningsDuplicateConditions checks the warnings of conditions that
// a when's branches repeat against kotlinc's of testdata/whendup.kt.
func TestWarningsDuplicateConditions(t *testing.T) {
	checkReference(t, "testdata/whendup.kt", Options{Warnings: true})
}

// TestWarningsRedundantSpread checks the warnings of spread operators in
// named arguments against kotlinc's of testdata/spread.kt.
func TestWarningsRedundantSpread(t *testing.T) {
	checkReference(t, "testdata/spread.kt", Options{Warnings: true})
}

// TestWarningsRedundantNullable checks REDUNDANT_NULLABLE against
// testdata/nullable.kt.
func TestWarningsRedundantNullable(t *testing.T) {
	checkReference(t, "testdata/nullable.kt", Options{Warnings: true})
}

// TestWarningsExprBodyReturn checks the returns of functions with an
// expression body against kotlinc's errors of testdata/exprret.kt.
func TestWarningsExprBodyReturn(t *testing.T) {
	checkReference(t, "testdata/exprret.kt", Options{Warnings: true})
}

// TestTailCallBelowReturns checks lambdas with labelled returns that end
// with a generic call against testdata/tailreturns.kt, of which kotlinc
// reports nothing (#330).
func TestTailCallBelowReturns(t *testing.T) {
	checkReference(t, "testdata/tailreturns.kt", Options{Warnings: true})
}

// TestWarningsContextualShadowing checks CONTEXTUAL_OVERLOAD_SHADOWED
// against kotlinc's warnings of testdata/ctxshadow.kt.
func TestWarningsContextualShadowing(t *testing.T) {
	checkReference(t, "testdata/ctxshadow.kt", Options{Warnings: true})
}

// TestWarningsContextSafeRead checks that a safe call reading a property
// with context parameters is nullable: (s as? C)?.memberScope?.names
// needs its second safe call, as kotlinc sees it.
func TestWarningsContextSafeRead(t *testing.T) {
	checkReference(t, "testdata/ctxsaferead.kt", Options{Warnings: true})
}

// TestWarningsRedundantVisibility checks REDUNDANT_VISIBILITY_MODIFIER,
// with -Wextra, against kotlinc's warnings of testdata/visibility.kt.
func TestWarningsRedundantVisibility(t *testing.T) {
	checkReference(t, "testdata/visibility.kt", Options{Warnings: true, ExtraWarnings: true})
}

// TestWarningsLocalVisibility checks REDUNDANT_VISIBILITY_MODIFIER of a
// local variable's public, which kotlinc reports beside the error
// WRONG_MODIFIER_TARGET, and not of its other visibilities.
func TestWarningsLocalVisibility(t *testing.T) {
	src := `fun f() {
    public var a = 0
    private var b = 0
    internal val c = 0
    a = b + c
}
`
	var got []string
	for _, g := range checkWarningsWith(t, src, Options{Warnings: true, ExtraWarnings: true}) {
		if strings.HasSuffix(g, ":REDUNDANT_VISIBILITY_MODIFIER") {
			got = append(got, g)
		}
	}
	if want := []string{"2:REDUNDANT_VISIBILITY_MODIFIER"}; !slices.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

// TestWarningsEqualityNotApplicable checks the comparisons of smart-cast
// values against kotlinc's warnings of testdata/equality.kt.
func TestWarningsEqualityNotApplicable(t *testing.T) {
	checkReference(t, "testdata/equality.kt", Options{Warnings: true})
}

// TestWarningsWeakerSetter checks CANNOT_WEAKEN_ACCESS_PRIVILEGE_WARNING
// against kotlinc's warnings of testdata/weaken.kt.
func TestWarningsWeakerSetter(t *testing.T) {
	checkReference(t, "testdata/weaken.kt", Options{Warnings: true})
}

// TestWarningsWrappedLHS checks WRAPPED_LHS_IN_ASSIGNMENT_WARNING against
// kotlinc's warnings of testdata/wrappedlhs.kt.
func TestWarningsWrappedLHS(t *testing.T) {
	checkReference(t, "testdata/wrappedlhs.kt", Options{Warnings: true})
}

// TestWarningsCapturedPropertyReference checks
// MUTABLE_PROPERTY_WITH_CAPTURED_TYPE against kotlinc's warnings of
// testdata/capturedref.kt.
func TestWarningsCapturedPropertyReference(t *testing.T) {
	checkReferenceFiles(t, Options{Warnings: true}, "testdata/capturedref.kt")
}

// TestWarningsLargeAritySuspendReference checks
// K_SUSPEND_FUNCTION_TYPE_OF_DANGEROUSLY_LARGE_ARITY against kotlinc's
// warnings of testdata/largesuspend.kt.
func TestWarningsLargeAritySuspendReference(t *testing.T) {
	checkReferenceFiles(t, Options{Warnings: true}, "testdata/largesuspend.kt")
}

func TestWarningsSynchronizedOnInline(t *testing.T) {
	checkReference(t, "testdata/synchronized.kt", Options{Warnings: true})
}

func TestWarningsJavaClassOnCompanion(t *testing.T) {
	checkReference(t, "testdata/javaclass.kt", Options{Warnings: true})
}

func TestWarningsJavaClassReference(t *testing.T) {
	checkReference(t, "testdata/javaclassref.kt", Options{Warnings: true})
}

func TestWarningsUselessCallOnNotNull(t *testing.T) {
	checkReference(t, "testdata/uselesscall.kt", Options{Warnings: true, ExtraWarnings: true})
}

func TestWarningsDangerousCharacters(t *testing.T) {
	checkReference(t, "testdata/dangerous.kt", Options{Warnings: true})
}

// TestWarningsInPlace checks the LEAKED_IN_PLACE_LAMBDA and
// WRONG_INVOCATION_KIND warnings of testdata/inplace.kt.
func TestWarningsInPlace(t *testing.T) {
	checkReference(t, "testdata/inplace.kt", Options{Warnings: true})
}

// TestWarningsLHSArgs checks the WRONG_NUMBER_OF_TYPE_ARGUMENTS_WARNING
// warnings, and their local classes' variant, of testdata/lhsargs.kt.
func TestWarningsLHSArgs(t *testing.T) {
	checkReference(t, "testdata/lhsargs.kt", Options{Warnings: true})
}

// TestWarningsJavaTarget checks the ANNOTATION_TARGETS_ONLY_IN_JAVA
// warnings of testdata/javatarget.kt.
func TestWarningsJavaTarget(t *testing.T) {
	checkReference(t, "testdata/javatarget.kt", Options{Warnings: true})
}

// TestWarningsOptInOverride checks the OPT_IN_OVERRIDE warnings of
// testdata/optinoverride.kt.
func TestWarningsOptInOverride(t *testing.T) {
	checkReference(t, "testdata/optinoverride.kt", Options{Warnings: true})
}

// TestWarningsUnusedParam checks the UNUSED_ANONYMOUS_PARAMETER warnings
// of testdata/unusedparam.kt.
func TestWarningsUnusedParam(t *testing.T) {
	checkReference(t, "testdata/unusedparam.kt", Options{Warnings: true, ExtraWarnings: true})
}

// TestWarningsLateinit checks the UNNECESSARY_LATEINIT warnings of
// testdata/lateinit.kt.
func TestWarningsLateinit(t *testing.T) {
	checkReference(t, "testdata/lateinit.kt", Options{Warnings: true})
}

// TestWarningsDslMarkerTarget checks the
// DSL_MARKER_APPLIED_TO_WRONG_TARGET warnings of testdata/dslmarker.kt.
func TestWarningsDslMarkerTarget(t *testing.T) {
	checkReference(t, "testdata/dslmarker.kt", Options{Warnings: true})
}

// TestWarningsAnyOverride checks the POTENTIALLY_NON_REPORTED_ANNOTATION
// warnings of testdata/anyoverride.kt.
func TestWarningsAnyOverride(t *testing.T) {
	checkReference(t, "testdata/anyoverride.kt", Options{Warnings: true})
}

// TestWarningsMultipleDefaults checks the
// MULTIPLE_DEFAULTS_INHERITED_FROM_SUPERTYPES_DEPRECATION_WARNING
// warnings of testdata/multipledefaults.kt.
func TestWarningsMultipleDefaults(t *testing.T) {
	checkReference(t, "testdata/multipledefaults.kt", Options{Warnings: true})
}

// TestWarningsVarargNothing checks the
// ILLEGAL_TYPE_ARGUMENT_FOR_VARARG_PARAMETER_WARNING warnings of
// testdata/varargnothing.kt.
func TestWarningsVarargNothing(t *testing.T) {
	checkReference(t, "testdata/varargnothing.kt", Options{Warnings: true})
}

// TestWarningsOrderDependent checks the
// IMPLICIT_PROPERTY_TYPE_MAKES_BEHAVIOR_ORDER_DEPENDANT warnings of
// testdata/orderdependent.kt.
func TestWarningsOrderDependent(t *testing.T) {
	checkReference(t, "testdata/orderdependent.kt", Options{Warnings: true})
}

// TestWarningsOptInArguments checks the warnings of @OptIn annotations
// that opt in to nothing, and of subclasses of classes whose
// @SubclassOptInRequired marker has level WARNING, against kotlinc's of
// testdata/optin_args.kt.
func TestWarningsOptInArguments(t *testing.T) {
	checkReference(t, "testdata/optin_args.kt", Options{Warnings: true})
}

// TestWarningsRedundantRepeatable checks the warnings of Kotlin's
// @Repeatable beside Java's against kotlinc's of testdata/repeatable.kt.
func TestWarningsRedundantRepeatable(t *testing.T) {
	checkReference(t, "testdata/repeatable.kt", Options{Warnings: true})
}

// TestWarningsDslMarkerPropagation checks the warnings of DSL markers on
// function types with several receivers and context parameters against
// kotlinc's of testdata/dsl_many.kt.
func TestWarningsDslMarkerPropagation(t *testing.T) {
	checkReference(t, "testdata/dsl_many.kt", Options{Warnings: true})
}

// TestWarningsModifierTarget checks the warnings of open on an interface
// against kotlinc's of testdata/modtarget.kt. kotlinc 2.5 reports external
// on an enum entry or a constructor's property as WRONG_MODIFIER_TARGET,
// its ForbidExternalEnumEntriesAndPrimaryConstructorProperties being on.
func TestWarningsModifierTarget(t *testing.T) {
	checkReference(t, "testdata/modtarget.kt", Options{Warnings: true})
}

// TestWarningsUselessOverloads checks the warnings of @JvmOverloads that
// adds no overloads, and of @param: on a constructor parameter that is
// no property, against kotlinc's of testdata/jvmoverloads.kt.
func TestWarningsUselessOverloads(t *testing.T) {
	checkReference(t, "testdata/jvmoverloads.kt", Options{Warnings: true})
}

// TestWarningsUselessExposeBoxed checks the warnings of @JvmExposeBoxed
// on declarations without value classes against kotlinc's of
// testdata/exposeboxed.kt.
func TestWarningsUselessExposeBoxed(t *testing.T) {
	checkReference(t, "testdata/exposeboxed.kt", Options{Warnings: true})
}

// TestWarningsTrimMargin checks the warnings of trimMargin with a blank
// prefix against kotlinc's of testdata/trimmargin.kt.
func TestWarningsTrimMargin(t *testing.T) {
	checkReference(t, "testdata/trimmargin.kt", Options{Warnings: true})
}

// TestWarningsOperatorRenamed checks the warnings of operator functions
// imported under another operator's name against kotlinc's of
// testdata/oprename.kt.
func TestWarningsOperatorRenamed(t *testing.T) {
	checkReference(t, "testdata/oprename.kt", Options{Warnings: true})
}

// TestWarningsSuperQualifier checks the warnings of type arguments in an
// outer class's super qualifier against kotlinc's of
// testdata/superqualifier.kt.
func TestWarningsSuperQualifier(t *testing.T) {
	checkReference(t, "testdata/superqualifier.kt", Options{Warnings: true})
}

// TestWarningsIncompatibleTargets checks the warnings of Java's @Target
// that lacks a counterpart of Kotlin's against kotlinc's of
// testdata/javatargets.kt.
func TestWarningsIncompatibleTargets(t *testing.T) {
	checkReference(t, "testdata/javatargets.kt", Options{Warnings: true})
}

// TestWarningsContextualShadowingGeneric checks
// CONTEXTUAL_OVERLOAD_SHADOWED of overloads with type parameters against
// kotlinc's warnings of testdata/ctxshadow_generic.kt.
func TestWarningsContextualShadowingGeneric(t *testing.T) {
	checkReference(t, "testdata/ctxshadow_generic.kt", Options{Warnings: true})
}

// TestWarningsAliasExpansionDeprecated checks the warnings of typealiases
// whose expansions use deprecated classes, in types, bounds, class
// literals and constructor calls, against kotlinc's of
// testdata/alias_deprecated.kt.
func TestWarningsAliasExpansionDeprecated(t *testing.T) {
	checkReference(t, "testdata/alias_deprecated.kt", Options{Warnings: true})
}

// TestWarningsRealWorld checks warnings that kc reported in libraries
// that kotlinc compiles without them, reduced to testdata/realworld.kt:
// @Suppress over a declaration's lines without a body, and casts to
// Java classes that are Kotlin ones in kc, against kotlinc's.
func TestWarningsRealWorld(t *testing.T) {
	checkReference(t, "testdata/realworld.kt", Options{Warnings: true})
}

// TestWarningsAliasImport checks that a constructor call of a class that
// the file imports isn't one of another package's deprecated typealias of
// the same name, nor is a use of its companion object, against kotlinc's
// warnings of testdata/aliasimport.
func TestWarningsAliasImport(t *testing.T) {
	checkReferenceFiles(t, Options{Warnings: true}, "testdata/aliasimport/lib.kt", "testdata/aliasimport/core.kt", "testdata/aliasimport/same.kt", "testdata/aliasimport/use.kt")
}

// TestStarImportedCtorAndFun checks that a call of a name that a star
// import brings as a class and a function takes the one its arguments'
// types fit, without kotlinc's errors or warnings of testdata/starctor.
func TestStarImportedCtorAndFun(t *testing.T) {
	checkReferenceFiles(t, Options{Warnings: true}, "testdata/starctor/lexer.kt", "testdata/starctor/use.kt")
}

// TestWarningsContextParameterNames checks the warnings of context
// parameters named otherwise in an override, or in two supertypes,
// against kotlinc's of testdata/ctxnames.kt.
func TestWarningsContextParameterNames(t *testing.T) {
	checkReference(t, "testdata/ctxnames.kt", Options{Warnings: true})
}

// TestWarningsUnsignedVararg checks the warnings of vararg parameters of
// unsigned types, whose arrays need opt-in, against kotlinc's of
// testdata/unsigned_vararg.kt.
func TestWarningsUnsignedVararg(t *testing.T) {
	checkReference(t, "testdata/unsigned_vararg.kt", Options{Warnings: true})
}

// TestWarningsRedundantTypes checks the warnings of a Unit return type, a
// setter parameter's type and a template of one String against those
// kotlinc reports with -Wextra of testdata/redundant_types.kt, and that
// there are none without it.
func TestWarningsRedundantTypes(t *testing.T) {
	checkReference(t, "testdata/redundant_types.kt", Options{Warnings: true, ExtraWarnings: true})
	b, err := os.ReadFile("testdata/redundant_types.kt")
	if err != nil {
		t.Fatal(err)
	}
	for _, g := range checkWarningsWith(t, string(b), Options{Warnings: true}) {
		if strings.Contains(g, ":REDUNDANT_") {
			t.Errorf("without ExtraWarnings: %s", g)
		}
	}
}

// TestWarningsSmall checks small warnings — versions newer than the API,
// clashing labels, annotations on the same line as a block-level
// expression, null when-conditions of a narrowed subject — against
// kotlinc's of testdata/smallwarn.kt.
func TestWarningsSmall(t *testing.T) {
	checkReference(t, "testdata/smallwarn.kt", Options{Warnings: true})
}

// TestWarningsOptInParallel checks files with @OptIn arguments on
// several goroutines, as the files' checks run in parallel, and expects
// each file's warning of an @OptIn without arguments.
func TestWarningsOptInParallel(t *testing.T) {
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
	marker, errs := syntax.Parse("exp.kt", "@RequiresOptIn annotation class Exp\n@Exp fun exp() {}\n")
	if len(errs) > 0 {
		t.Fatal(errs[0])
	}
	fs := []*syntax.File{marker}
	for i := range 16 {
		f, errs := syntax.Parse(fmt.Sprintf("f%d.kt", i), fmt.Sprintf(`@OptIn(Exp::class) fun a%d() = exp()
fun b%d() {
    @OptIn(Exp::class) fun local() = exp()
    local()
}
@OptIn() fun c%d() {}
`, i, i, i))
		if len(errs) > 0 {
			t.Fatal(errs[0])
		}
		fs = append(fs, f)
	}
	ds, err := CheckOptions(context.Background(), fs, NewLibrary(cp), 8, nil, Options{Warnings: true})
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]int{}
	for _, d := range ds {
		if !d.IsWarning() {
			t.Errorf("%s:%d: %s", d.File, d.Pos.Line, d.Msg)
			continue
		}
		if d.Name == "OPT_IN_WITHOUT_ARGUMENTS" && d.Pos.Line == 6 {
			got[d.File]++
		}
	}
	if len(got) != 16 {
		t.Errorf("OPT_IN_WITHOUT_ARGUMENTS in %d files, want 16: %v", len(got), got)
	}
}

// TestWarningsWhenGuards checks the warnings of the checks after guarded
// when branches against kotlinc's, which testdata/whenguard.kt records.
func TestWarningsWhenGuards(t *testing.T) {
	checkReference(t, "testdata/whenguard.kt", Options{Warnings: true})
}

// TestWarningsLHSPackage checks the warnings of the type arguments of
// package qualifiers on class literals' left sides against kotlinc's,
// which testdata/lhspackage.kt records.
func TestWarningsLHSPackage(t *testing.T) {
	checkReference(t, "testdata/lhspackage.kt", Options{Warnings: true})
}

// TestWarningsAccessorTargets checks the warnings of annotations on
// accessors that aren't generated against kotlinc's of
// testdata/accessortarget.kt.
func TestWarningsAccessorTargets(t *testing.T) {
	checkReference(t, "testdata/accessortarget.kt", Options{Warnings: true})
}

// TestWarningsIndyLambdas checks the warnings of RUNTIME annotations on
// lambdas compiled to invokedynamic against kotlinc's of
// testdata/indylambda.kt.
func TestWarningsIndyLambdas(t *testing.T) {
	checkReference(t, "testdata/indylambda.kt", Options{Warnings: true})
}

// TestWarningsClassLiteralAliases checks the warnings of class literals of
// typealiases with type arguments against kotlinc's of
// testdata/classliteral_alias.kt.
func TestWarningsClassLiteralAliases(t *testing.T) {
	checkReference(t, "testdata/classliteral_alias.kt", Options{Warnings: true})
}

// TestWarningsDataCopy checks the warnings of the copy() of data classes
// with non-public constructors against kotlinc's of testdata/datacopy.kt.
func TestWarningsDataCopy(t *testing.T) {
	checkReference(t, "testdata/datacopy.kt", Options{Warnings: true})
}

// TestWarningsExposeBoxedNames checks the warnings of @JvmExposeBoxed
// names that aren't Java identifiers against kotlinc's of
// testdata/exposeboxedname.kt.
func TestWarningsExposeBoxedNames(t *testing.T) {
	checkReference(t, "testdata/exposeboxedname.kt", Options{Warnings: true})
}

// TestWarningsStaticLHS checks the
// INVALID_QUALIFIER_IN_LHS_OF_CALLABLE_REFERENCE_TO_STATIC_WARNING
// warnings of testdata/staticlhs.kt.
func TestWarningsStaticLHS(t *testing.T) {
	checkReference(t, "testdata/staticlhs.kt", Options{Warnings: true})
}

// TestUnreachableNothingOperands checks, by line and column, the
// unreachable code kotlinc 2.5.0 reports with -Wextra (and
// -Xreport-all-warnings) after reading a value of type Nothing in an
// operation, of a parameter or of a variable whose initializer joins an
// error with a jump, and that == of such a value is no error.
func TestUnreachableNothingOperands(t *testing.T) {
	for _, tc := range []struct {
		src  string
		want []string
	}{{`fun use(a: Any?) {}

fun h1(x: Nothing) {
    x == 2
}

fun h2() {
    TODO() == 2
}

fun h3(x: Nothing) {
    if (x == 2) use(1) else use(2)
}

fun h4(x: Nothing) {
    if (use(x) == Unit) use(1)
}

fun h5(x: Nothing) {
    if (x) use(1)
}

fun h7(x: Nothing) {
    when (x == 2) { true -> use(1); else -> use(2) }
}

fun h8(x: Nothing) {
    while (x == 2) { use(1) }
}

fun h10(x: Nothing): Boolean = 2 != x
`, []string{"4:7:UNREACHABLE_CODE", "8:12:UNREACHABLE_CODE", "12:11:UNREACHABLE_CODE", "12:17:UNREACHABLE_CODE",
		"12:29:UNREACHABLE_CODE", "16:9:UNREACHABLE_CODE", "16:25:UNREACHABLE_CODE", "20:12:UNREACHABLE_CODE",
		"24:13:UNREACHABLE_CODE", "24:21:UNREACHABLE_CODE", "24:29:UNREACHABLE_CODE", "24:45:UNREACHABLE_CODE",
		"28:5:UNREACHABLE_CODE", "31:34:UNREACHABLE_CODE"}},
		{`fun use(a: Any?) {}

fun k1(b: Boolean): Int {
    val value = if (b) XYZ else return 0
    if (value != 2) {
        use(value)
    }
    return value
}

fun k2(): Int {
    val value = try {
        XYZ
    } catch (e: Exception) {
        return 0
    }
    when (value == 2) {
        true -> use(1)
        else -> use(2)
    }
    return 1
}
`, []string{"13:9:error", "17:17:UNREACHABLE_CODE", "18:17:UNREACHABLE_CODE", "18:9:UNREACHABLE_CODE",
			"19:17:UNREACHABLE_CODE", "21:5:UNREACHABLE_CODE", "4:24:error", "5:15:UNREACHABLE_CODE",
			"6:9:UNREACHABLE_CODE", "8:5:UNREACHABLE_CODE"}},
		// A call on a receiver that runs: at the dot.
		{`fun todo(): Nothing = throw Exception()
class K { fun baz(a: Any, b: Any) {}; val k: K get() = this }
fun t3(k: K) {
    k.baz(todo(), 1)
}
fun t5(k: K) {
    k.k.baz(todo(), 1)
}
fun t6(k: K) {
    k
        .baz(todo(), 1)
}
fun t7(k: K) {
    with(k) { baz(todo(), 1) }
}
fun t8() {
    todo().hashCode()
    todo().hashCode().toString()
}
`, []string{"11:9:UNREACHABLE_CODE", "14:15:UNREACHABLE_CODE", "17:11:UNREACHABLE_CODE", "18:5:UNREACHABLE_CODE", "4:6:UNREACHABLE_CODE",
			"7:8:UNREACHABLE_CODE"}},
	} {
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
		f, errs := syntax.Parse("t.kt", tc.src)
		if len(errs) > 0 {
			t.Fatal(errs[0])
		}
		ds, err := CheckOptions(context.Background(), []*syntax.File{f}, NewLibrary(cp), 1, nil, Options{Warnings: true, ExtraWarnings: true})
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, d := range ds {
			switch {
			case !d.IsWarning():
				got = append(got, fmt.Sprintf("%d:%d:error", d.Pos.Line, d.Pos.Col))
			case d.Name == "UNREACHABLE_CODE":
				got = append(got, fmt.Sprintf("%d:%d:%s", d.Pos.Line, d.Pos.Col, d.Name))
			}
		}
		sort.Strings(got)
		want := slices.Clone(tc.want)
		sort.Strings(want)
		if strings.Join(got, " ") != strings.Join(want, " ") {
			t.Errorf("got  %v\nwant %v", got, want)
		}
	}
}

// TestErrorPositions checks, by line and column, errors where kotlinc
// 2.5.0 reports them.
func TestErrorPositions(t *testing.T) {
	for _, tc := range []struct {
		name, src string
		want      []string
	}{
		{"missing arguments, at the callee", `
class T3 { val q: (Int) -> Unit = {}; fun m(x: Int) {} }
fun f(x: Int, y: Int) {}
class B(val a: Int)
fun u(g: (Int) -> Unit, t: T3) {
    f(y = 1)
    g()
    t.q()
    t.m()
    B()
    (g)()
    java.util.ArrayList<Int>().add()
}
`, []string{"10:5:NO_VALUE_FOR_PARAMETER", "11:6:NO_VALUE_FOR_PARAMETER", "12:32:NONE_APPLICABLE", "12:32:NO_VALUE_FOR_PARAMETER",
			"6:5:NO_VALUE_FOR_PARAMETER", "7:5:NO_VALUE_FOR_PARAMETER", "8:7:NO_VALUE_FOR_PARAMETER", "9:7:NO_VALUE_FOR_PARAMETER"}},
		{"a backing field of the property's type, written as an extension function type, isn't invoked as one", `
class Test {
    val a: (Int) -> Unit
        field: Int.() -> Unit = {}
    fun usage() {
        with(1) { a() }
        a(1)
    }
}
`, []string{"6:19:NO_VALUE_FOR_PARAMETER"}},
		{"a reified T's T & Any is erased; a val of this smart cast to a final class's type is stable", `
import kotlin.contracts.*
@OptIn(ExperimentalContracts::class)
inline fun <reified T> isT(t: T, other: Any): Boolean {
    contract { returns(true) implies (other is T) }
    return other is T
}
abstract class CV<out T>(open val value: T)
open class C(v: Any) : CV<Any>(v) {
    class F : C(Any())
    inline fun <reified T : F?> dnn() {
        if (this is (T & Any)) { if (value is String) println(value.length) }
    }
    inline fun <reified T : F?> param() {
        if (this is T) { if (value is String) println(value.length) }
    }
    fun intersection(s: String) {
        if (!isT(s, this)) return
        if (value is String) println(value.length)
    }
    fun open() {
        if (value is String) println(value.length)
        if (this !is CharSequence) return
        if (value is String) println(value.length)
    }
}
`, []string{"12:22:CANNOT_CHECK_FOR_ERASED", "22:38:SMARTCAST_IMPOSSIBLE", "24:38:SMARTCAST_IMPOSSIBLE"}},
		{"a lambda's bare type variable isn't fixed to the Nothing of a null argument", `
fun <E> f(arg: E?, fn: E): E = TODO()
fun <K> id(it: K) = it
fun t1() { val x = f(null) { "" }; x() }
fun t2(s: String?) {
    id(if (s != null) ({ "" }) else f(null) { "" })
    s.length
}
`, []string{"7:7:UNSAFE_CALL"}},
		{"an initializer's type mismatch is at the =, but for a name or a call", `
class B
val p: B =
    if (true) B() else ""
fun f(flag: Boolean) {
    val a: B =
        when { flag -> B(); else -> "" }
    val b: B =
        try { "" } finally {}
    val c: Int =
        { 1 }
    val d: B =
        ""
}
`, []string{"10:16:INITIALIZER_TYPE_MISMATCH", "12:14:INITIALIZER_TYPE_MISMATCH", "3:10:INITIALIZER_TYPE_MISMATCH", "6:14:INITIALIZER_TYPE_MISMATCH", "8:14:INITIALIZER_TYPE_MISMATCH"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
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
			f, errs := syntax.Parse("t.kt", tc.src)
			if len(errs) > 0 {
				t.Fatal(errs[0])
			}
			ds, err := CheckOptions(context.Background(), []*syntax.File{f}, NewLibrary(cp), 1, nil, Options{})
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, d := range ds {
				if !d.IsWarning() {
					got = append(got, fmt.Sprintf("%d:%d:%s", d.Pos.Line, d.Pos.Col, d.Name))
				}
			}
			sort.Strings(got)
			want := slices.Clone(tc.want)
			sort.Strings(want)
			if strings.Join(got, " ") != strings.Join(want, " ") {
				t.Errorf("got  %v\nwant %v", got, want)
			}
		})
	}
}

// TestWarningsValueBased checks the warnings of operations that rely on
// the identity of a primitive, a value class or a Java value-based class
// against kotlinc's of testdata/valuebased.kt.
func TestWarningsValueBased(t *testing.T) {
	checkReference(t, "testdata/valuebased.kt", Options{Warnings: true})
}
