// The generic signatures of members whose descriptors have the underlying
// value of the value class that bounds a type parameter name the type
// parameter.
package valuebounds

@JvmInline value class I(val i: Int)
@JvmInline value class S(val s: String)
@JvmInline value class SN(val s: String?)

fun <T : S> same(t: T, n: T?): T = t
fun <T : I> sameI(t: T, n: T?): T = t
fun <T : SN> sameSN(t: T, n: T?): T = t
fun <T : S?> nullable(t: T, n: T & Any): T = t
fun <T : S, U : T> chain(u: U, t: T): U = u
suspend fun <T : I> suspending(t: T): T = t
val <T : S> T.property: T get() = this
fun <T : I> defaults(a: T, b: T = a): T = b
@JvmInline value class Wrapped<T : S>(val s: T)
fun <T : S> wrapped(w: Wrapped<T>, n: Wrapped<T>?): Wrapped<T>? = n
fun <T : S> containers(l: List<T>, a: Array<T>, f: (T) -> T): Map<T, T?>? = null
class Fields<T : S>(val a: T, var b: T?, var c: T) { fun member(t: T, l: List<T>): T = t }
data class Data<T : S, L : I>(val a: T, val l: L)
interface Generic<T> { fun f(t: T): T; val q: T }
abstract class Bounded<T : I> : Generic<T> { override fun f(t: T): T = t }
class Fixed : Bounded<I>() { override fun f(t: I): I = t; override val q: I = I(1) }

// Boxed forms name it too, but one bounded by Result has none.
@OptIn(ExperimentalStdlibApi::class) @JvmExposeBoxed fun <T : S> exposed(t: T, l: List<T>): T = t
@OptIn(ExperimentalStdlibApi::class) @JvmExposeBoxed fun <T : Result<String>> exposedResult(t: T, s: S): Int = 1
