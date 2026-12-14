// EQUALITY_NOT_APPLICABLE_WARNING: a comparison inapplicable to the
// smart-cast types of its operands, but not to their declared types.
class B
@JvmInline value class V(val x: Int)
fun f1(a: Any, b: Any) {
    if (a is String && b is Int) {
        println(a == b) // EQUALITY_NOT_APPLICABLE_WARNING
        println(a != b) // EQUALITY_NOT_APPLICABLE_WARNING
    }
}
fun f2(a: Any?, b: Any?) {
    if (a is Int && b is B) println(a == b) // EQUALITY_NOT_APPLICABLE_WARNING
    if (a is Int? && b is String?) println(a == b) // EQUALITY_NOT_APPLICABLE_WARNING
    if (a is V && b is String) println(a == b) // EQUALITY_NOT_APPLICABLE_WARNING
    if (a is B && b is String) println(a === b) // EQUALITY_NOT_APPLICABLE_WARNING
    if (a is CharSequence && b is Number) println(a == b)
}
fun f3(a: Any) {
    if (a is String) println(a == 1) // EQUALITY_NOT_APPLICABLE_WARNING
    if (a is Int) println(a == 1L) // EQUALITY_NOT_APPLICABLE_WARNING
    if (a is Int) println(a == 1.0) // EQUALITY_NOT_APPLICABLE_WARNING
    if (a is Int) println(a == 1)
    if (a is Int) {
        @Suppress("EQUALITY_NOT_APPLICABLE_WARNING")
        println(a == "x")
    }
}
fun f4(a: Any, s: String) {
    if (a is Int) println(s == a) // EQUALITY_NOT_APPLICABLE_WARNING
}
// Unrelated types that K1 let both have subtypes, in an identity
// comparison: a generic class with a star, an open and an abstract class,
// and final generic classes with enum arguments.
interface GA<X>
class GB<T>
open class OpenA
abstract class AbstractB
enum class EF { A }
fun f5(a: GA<*>, b: GB<*>, o: OpenA, ab: AbstractB) {
    println(a == b)
    println(a === b) // EQUALITY_NOT_APPLICABLE_WARNING
    println(o === ab) // EQUALITY_NOT_APPLICABLE_WARNING
    println(Triple(EF.A, 1, 2) === Pair(EF.A, "a")) // EQUALITY_NOT_APPLICABLE_WARNING
    println(Triple(EF.A, 1, 2) == Pair("a", "b"))
}
// INCOMPATIBLE_TYPES_WARNING: a smart-cast when subject compared with a
// value only its declared type may be equal to.
interface IW
fun f6(a: Any, b: Any?) {
    if (a is IW) when (a) { true -> println() } // INCOMPATIBLE_TYPES_WARNING
    if (b is Int) when (b) { "x" -> println(); else -> {} } // INCOMPATIBLE_TYPES_WARNING
    if (b is Int) when (b) { 1 -> println(); else -> {} }
}
// EQUALITY_NOT_APPLICABLE_WARNING between two type parameters, judged by
// their class bounds, nullable or not, a case K1 missed.
open class OP
class FP
interface IP
fun <T : Number, K : String> p1(a: T, b: K) = a == b // FINAL_UPPER_BOUND EQUALITY_NOT_APPLICABLE_WARNING
fun <T : Number, K : CharSequence> p2(a: T, b: K) = a == b
fun <T : IP, K : String> p3(a: T, b: K) = a != b // FINAL_UPPER_BOUND EQUALITY_NOT_APPLICABLE_WARNING
fun <T : Number?, K : String?> p4(a: T, b: K) = a == b // EQUALITY_NOT_APPLICABLE_WARNING
fun <T : OP, K : FP> p5(a: T, b: K) = a == b // FINAL_UPPER_BOUND
fun <T : OP, K : FP> p6(a: T, b: K) = a === b // FINAL_UPPER_BOUND EQUALITY_NOT_APPLICABLE_WARNING
fun <T : CharSequence, K : String> p7(a: T, b: K) = a == b // FINAL_UPPER_BOUND
fun <T : Comparable<T>, K : String> p8(a: T, b: K) = a == b // FINAL_UPPER_BOUND
fun <T, K : String> p9(a: T, b: K) = a == b // FINAL_UPPER_BOUND
fun <T : Number, K : String> p10(a: T?, b: K) = a == b // FINAL_UPPER_BOUND EQUALITY_NOT_APPLICABLE_WARNING
