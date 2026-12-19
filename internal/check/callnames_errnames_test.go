package check

import (
	"strings"
	"testing"
)

// TestCallNamesErrorNames checks the names of errors of calls, overload
// resolution, callable references and SAM conversions as kotlinc 2.5.0
// reports them.
func TestCallNamesErrorNames(t *testing.T) {
	for _, tc := range []struct {
		name, src string
		want      []string
	}{
		{"property reference for a KProperty it isn't", `
import kotlin.reflect.*
class B { val one: Int = 1; val three: Int = 3; fun four() = 1; val four: Int = 4 }
val String.one: Int get() = 1
val <T> T.three: Int get() = 1
fun B.four(x: Int) = 1
val top: Int = 1
fun top(): Int = 1
val top2: Int = 1
fun p0(property: KProperty0<Int>) = 1
fun s0(property: KProperty0<String>) = 1
fun t1() = p0(B::one)
fun t2() = p0(B::three)
fun t3() = p0(B::four)
fun t4(b: B) = s0(b::three)
fun t5() = s0(::top)
fun t6() = s0(::top2)
fun t7(): KProperty0<Int> = B::three
`, []string{"12:INAPPLICABLE_CANDIDATE", "13:NONE_APPLICABLE", "14:NONE_APPLICABLE", "15:NONE_APPLICABLE", "16:NONE_APPLICABLE", "17:INAPPLICABLE_CANDIDATE", "18:RETURN_TYPE_MISMATCH"}},
		{"property reference for a generic KProperty it isn't", `
import kotlin.reflect.*
object A
class B { val one: Int = 1; val three: Int = 3 }
val <T> T.three: Int get() = 1
val <K> K.key get() : A = property0(Map.Entry<K, *>::key)
fun <T> property0(property: KProperty0<T>) = A
fun <T> withValue(property: KProperty0<T>, x: T) = A
fun <T> property1(property: KProperty1<String, T>) = A
fun t1() = property0(B::one)
fun t2() = property0(B::three)
fun t3() = withValue(B::one, 1)
fun t4() = property1(B::one)
fun t5() = property1(String::length)
`, []string{
			"10:CANNOT_INFER_PARAMETER_TYPE", "10:INAPPLICABLE_CANDIDATE",
			"11:CANNOT_INFER_PARAMETER_TYPE", "11:NONE_APPLICABLE",
			"12:INAPPLICABLE_CANDIDATE",
			"13:CANNOT_INFER_PARAMETER_TYPE", "13:INAPPLICABLE_CANDIDATE",
			"6:CANNOT_INFER_PARAMETER_TYPE", "6:NONE_APPLICABLE"}},
		{"reference whose receiver the expected type's isn't", `
open class Base { open fun bar(x: CharSequence): Int = 1 }
class KotlinClass
class K1 : Base() { override fun bar(x: CharSequence): Int = 1 }
class K2 : Base() {
    override fun bar(x: CharSequence): Int = 1
    companion object { fun bar(x: String): Int = 1 }
}
class K3 : Base() { companion object { fun baz(x: String): Int = 1 } }
class D
fun foo1(x: (String) -> Int) {}
fun foo2(x: (KotlinClass, CharSequence) -> Int) {}
fun g(f: Int.() -> String) {}
fun h(f: Int.() -> Boolean) {}
fun k(f: Int.(Int) -> Int) {}
fun t() {
    foo2(K1::bar)
    foo2(K2::bar)
    foo1(K3::bar)
    g(D::toString)
    h(Boolean::not)
    k(String::get)
    k(Double::div)
}
`, []string{"17:INAPPLICABLE_CANDIDATE", "18:NONE_APPLICABLE", "19:INAPPLICABLE_CANDIDATE", "20:NONE_APPLICABLE", "21:INAPPLICABLE_CANDIDATE", "22:INAPPLICABLE_CANDIDATE", "23:NONE_APPLICABLE"}},
		{"overloaded reference and untyped lambda as branches", `
class R {
    fun get(i: Int): String = ""
    fun get(s: String): String = ""
    fun one(i: Int): String = ""
}
fun m1(t: Int) = when (t) {
    1 -> R::get
    2 -> { rs, column -> rs.foo(column) }
    else -> error("x")
}
fun m2(t: Int) = if (t == 1) R::get else { rs: R, c -> "" }
fun m3(t: Int) = if (t == 1) R::get else { "" }
fun m4(t: Int) = when (t) { 1 -> R::get; 2 -> { a, b -> 1 }; else -> { x, y -> 2 } }
fun m5(t: Int) = when (t) {
    2 -> { rs, column -> rs.foo(column) }
    else -> error("x")
}
fun m6(t: Int) = if (t == 1) R::get else if (t == 2) { a, b -> "" } else { x, y -> 1 }
`, []string{
			"12:CANNOT_INFER_VALUE_PARAMETER_TYPE", "12:EXPECTED_PARAMETER_TYPE_MISMATCH", "12:NONE_APPLICABLE",
			"13:OVERLOAD_RESOLUTION_AMBIGUITY",
			"14:CANNOT_INFER_VALUE_PARAMETER_TYPE", "14:CANNOT_INFER_VALUE_PARAMETER_TYPE", "14:CANNOT_INFER_VALUE_PARAMETER_TYPE", "14:CANNOT_INFER_VALUE_PARAMETER_TYPE",
			"14:EXPECTED_PARAMETER_TYPE_MISMATCH", "14:EXPECTED_PARAMETER_TYPE_MISMATCH", "14:EXPECTED_PARAMETER_TYPE_MISMATCH", "14:EXPECTED_PARAMETER_TYPE_MISMATCH", "14:NONE_APPLICABLE",
			"15:IMPLICIT_NOTHING_RETURN_TYPE",
			"16:CANNOT_INFER_VALUE_PARAMETER_TYPE", "16:CANNOT_INFER_VALUE_PARAMETER_TYPE", "16:UNRESOLVED_REFERENCE",
			"19:CANNOT_INFER_VALUE_PARAMETER_TYPE", "19:CANNOT_INFER_VALUE_PARAMETER_TYPE", "19:CANNOT_INFER_VALUE_PARAMETER_TYPE", "19:CANNOT_INFER_VALUE_PARAMETER_TYPE", "19:OVERLOAD_RESOLUTION_AMBIGUITY",
			"7:IMPLICIT_NOTHING_RETURN_TYPE",
			"8:NONE_APPLICABLE",
			"9:CANNOT_INFER_VALUE_PARAMETER_TYPE", "9:CANNOT_INFER_VALUE_PARAMETER_TYPE", "9:EXPECTED_PARAMETER_TYPE_MISMATCH", "9:EXPECTED_PARAMETER_TYPE_MISMATCH", "9:UNRESOLVED_REFERENCE"}},
		{"candidate taking a named argument twice", `
fun overloaded(vararg args: Int, func: () -> Unit) {}
fun overloaded(args: Iterable<Int>, func: () -> Unit) {}
fun foo() {
    overloaded("a", "b", func = {})
    overloaded("a", "b", func = unresolvedX)
    overloaded("a", "b", func = 1)
    overloaded("a", "b") {}
    overloaded(1, 2, func = {})
}
`, []string{"5:NONE_APPLICABLE", "6:NONE_APPLICABLE", "6:UNRESOLVED_REFERENCE", "7:NONE_APPLICABLE", "8:ARGUMENT_TYPE_MISMATCH", "8:ARGUMENT_TYPE_MISMATCH"}},
		{"reference to a function taking a fun interface", `
fun interface KSam { fun apply(s: String): String }
class Inv<T>
class K { fun <R> kmap(f: KSam): Inv<R> = TODO(); fun kmapS(f: KSam): Inv<String> = TODO() }
fun take(f: ((String) -> String) -> Inv<String>) {}
fun test(k: K) {
    val m: ((String) -> String) -> Inv<String> = k::kmap
    val m2: ((String) -> String) -> Inv<String> = k::kmapS
    var v: ((String) -> String) -> Inv<String> = k::kmapS
    v = k::kmap
    take(k::kmap)
}
fun r1(k: K): ((String) -> String) -> Inv<String> = k::kmap
`, []string{"10:ASSIGNMENT_TYPE_MISMATCH", "10:CANNOT_INFER_PARAMETER_TYPE", "11:INAPPLICABLE_CANDIDATE", "13:CANNOT_INFER_PARAMETER_TYPE", "13:RETURN_TYPE_MISMATCH",
			"7:CANNOT_INFER_PARAMETER_TYPE", "7:INITIALIZER_TYPE_MISMATCH", "8:INITIALIZER_TYPE_MISMATCH", "9:INITIALIZER_TYPE_MISMATCH"}},
		{"null for an uninferred non-null variable", `
fun <T> foo(a: T & Any) {}
fun <T : Any> foo7(a: T) {}
fun t(s: String?) {
    foo(null)
    foo7(null)
    foo7(s)
    foo(s)
}
`, []string{"5:CANNOT_INFER_PARAMETER_TYPE", "5:NULL_FOR_NONNULL_TYPE", "6:CANNOT_INFER_PARAMETER_TYPE", "6:NULL_FOR_NONNULL_TYPE",
			"7:ARGUMENT_TYPE_MISMATCH", "7:CANNOT_INFER_PARAMETER_TYPE", "8:ARGUMENT_TYPE_MISMATCH", "8:CANNOT_INFER_PARAMETER_TYPE"}},
		{"explicit type arguments out of their bounds", `
fun <T, U : Comparable<U>> cmp(f: (T) -> U): Int = 1
fun <T, U : Comparable<U>> cmpv(f: U): Int = 1
fun <U : Number> c6(f: () -> U): Int = 1
fun <U : Number> c7(x: Int, f: () -> Int): Int = 1
fun s(): String = ""
fun t() {
    cmp<String?, Boolean?> { it != "" }
    cmpv<String?, Boolean?>(true)
    c6<String>(fun() = "")
    c7<String>(1, { 1 })
    c6<String>(::s)
}
`, []string{"10:ARGUMENT_TYPE_MISMATCH", "10:UPPER_BOUND_VIOLATED", "11:ARGUMENT_TYPE_MISMATCH", "11:UPPER_BOUND_VIOLATED",
			"12:INAPPLICABLE_CANDIDATE", "12:INAPPLICABLE_CANDIDATE", "12:UPPER_BOUND_VIOLATED",
			"8:ARGUMENT_TYPE_MISMATCH", "8:UPPER_BOUND_VIOLATED", "9:INAPPLICABLE_CANDIDATE", "9:UPPER_BOUND_VIOLATED"}},
		{"lambda result against an explicit type argument's parameter", `
fun <T> run2(value: () -> T): T = value()
fun <T> consume(t: T) {}
fun takeInt(i: Int) {}
fun t() {
    consume<Int>(run2 { "" })
    takeInt(run2 { "" })
    val x: Int = run2 { "" }
}
`, []string{"6:ARGUMENT_TYPE_MISMATCH", "7:ARGUMENT_TYPE_MISMATCH", "8:RETURN_TYPE_MISMATCH"}},
		{"signed and unsigned literals for one variable", `
fun <K> select(x: K, y: K): K = TODO()
fun takeAny(a: Any) {}
fun t() {
    val a = select(1, 1u)
    val b = select(1u, 1)
    val c = select(1L, 1u)
    val d = select(1, 1uL)
    takeAny(select(1, 1u))
    val h = listOf(1, 1u)
    val i = listOf("abc", 1, 5u)
    val j = listOf(1.5, 1, 5u)
    val k = listOf(1, 5u, null)
}
`, []string{"10:TYPE_MISMATCH", "13:TYPE_MISMATCH", "5:TYPE_MISMATCH", "6:TYPE_MISMATCH"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := checkErrorNames(t, tc.src); strings.Join(got, " ") != strings.Join(tc.want, " ") {
				t.Errorf("got  %v\nwant %v", got, tc.want)
			}
		})
	}
}
