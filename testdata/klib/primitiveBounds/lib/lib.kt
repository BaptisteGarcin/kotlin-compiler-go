// Type parameters bounded by a primitive type, <T : Int>, are primitives
// in descriptors, across modules compiled by kc and by kotlinc.
package lib

fun <T : Int> same(t: T): T = t
fun <T : Int> orNull(t: T, b: Boolean): T? = if (b) t else null
fun <T : Int, U : T> chain(u: U, t: T): Int = u - t
fun <T : Long> long(t: T, i: Int): T = t
fun <T : Int, L : Long> defaults(a: T, b: T = a, c: T? = b, l: L? = null, d: Int = 1): String = "$a $b $c $l $d"
val <T : Int> T.twice: Int get() = this * 2
inline fun <T : Int> inlined(t: T, f: (T) -> T): T = f(f(t))
inline fun <reified T : Int> cast(a: Any, d: Int = 1): Int = (a as T) + d
inline fun <T : Int> inlinedDefaults(a: T, b: T = a, f: (T) -> Int = { it + b }): Int = f(a)
suspend fun <T : Int> suspending(t: T, u: T = t): T = u
fun <T : Int> count(t: T, u: T = t, vararg l: Long): Int = t * u + l.size

open class Holder<T : Int>(open val a: T, var n: T? = null, val d: T = a) {
    open fun member(t: T, u: T = t): T = if (t > a) t else u
    fun call(t: T): String = "${member(t)} ${member(t, a)} $a $n $d"
}
data class Data<T : Int, L : Long>(val a: T, val l: L, val n: T? = null)
interface Fn<T : Int> { fun f(t: T): T; val q: T; fun d(t: T, u: T = t): Int = t + u }
interface Generic<T> { fun f(t: T): T; val q: T; fun d(t: T, u: T = t): T = u }
fun <T : Int> useFn(f: Fn<T>, t: T): String = "${f.f(t)} ${f.q} ${f.d(t)} ${f.d(t, f.q)}"
fun <T> useGeneric(f: Generic<T>, t: T): String = "${f.f(t)} ${f.q} ${f.d(t)} ${f.d(t, f.q)}"

@JvmInline value class Wrapped<T : Int>(val s: T) { fun next(): Int = s + 1 }
fun <T : Int> wrap(t: T): Wrapped<T> = Wrapped(t)
fun <T : Int> unwrap(w: Wrapped<T>, n: Wrapped<T>? = null): String = "${w.s} ${n?.s}"
