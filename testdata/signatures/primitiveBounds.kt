// The generic signatures of members whose descriptors have the primitive
// type that bounds a type parameter name the type parameter.

fun <T : Int> same(t: T, n: T?): T = t
fun <T : Int, U : T> chain(u: U, t: T): U = u
fun <T : Long> long(t: T, i: Int): Int = i
fun <T> several(t: T): T where T : Comparable<Int>, T : Int = t
suspend fun <T : Int> suspending(t: T): T = t
val <T : Int> T.property: T get() = this
fun <T : Int> defaults(a: T, b: T = a): T = b
@JvmInline value class Wrapped<T : Int>(val s: T)
fun <T : Int> wrapped(w: Wrapped<T>, n: Wrapped<T>?): Wrapped<T>? = n
class Fields<T : Int>(val a: T, var b: T?, var c: T) { fun member(t: T, l: List<T>): T = t }
data class Data<T : Int, L : Long>(val a: T, val l: L)
interface Generic<T> { fun f(t: T): T; val q: T }
abstract class Bounded<T : Int> : Generic<T> { override fun f(t: T): T = t }
class Fixed : Bounded<Int>() { override fun f(t: Int): Int = t; override val q: Int = 1 }
