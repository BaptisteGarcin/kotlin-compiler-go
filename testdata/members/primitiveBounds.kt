// Type parameters bounded by a primitive type are primitives in
// descriptors, but where their types are nullable, and boxed in the
// $default methods that take them with default values.

fun <T : Int> same(t: T): T = t
fun <T : Int> nullable(t: T?): T? = t
fun <T : Int?> bound(t: T): T = t
fun <T : Int?> definite(t: T & Any): T & Any = t
fun <T : Int, U : T> chain(u: U, t: T): U = u
fun <T : Long> long(t: T, i: Int): T = t
fun <T : Boolean> boolean(t: T): Int = if (t) 1 else 2
fun <T : Char> char(t: T): String = "$t"
fun <T : Int> arrays(a: Array<T>, l: List<T>, vararg v: T): T = a[0]
fun <T> several(t: T): T where T : Comparable<Int>, T : Int = t
suspend fun <T : Int> suspending(t: T, u: T = t): T = u
fun <T : Int> T.extension(): T = this
var <T : Int> T.property: T
    get() = this
    set(value) {}
fun <T : Int, L : Long> defaults(a: T, b: T = a, c: T? = b, d: Int = 1, e: L? = null, f: List<T> = listOf(a)): T = b
@JvmOverloads fun <T : Int> overloads(a: T, b: T = a, c: Long = 1): T = b
fun <T : Int, U : T> chained(u: U, d: U = u, t: T? = null): U = d
inline fun <reified T : Int> cast(t: Any): T = t as T

@JvmInline value class Wrapped<T : Int>(val s: T) { fun twice(): Int = s * 2 }
fun <T : Int> wrapped(w: Wrapped<T>, n: Wrapped<T>?): Wrapped<T>? = n

class Fields<T : Int>(val a: T, var b: T?, var c: T, @JvmField val d: T) {
    fun member(t: T): T = t
    companion object { @JvmStatic fun <T : Int> static(t: T): T = t }
}
class Defaulted<T : Int> @JvmOverloads constructor(val a: T, val b: T = a, val l: Long = 2)
data class Data<T : Int, L : Long>(val a: T, val l: L, val n: T?)
data class Chained<T : Int, U : T>(val t: T, val u: U)

interface Generic<T> { fun f(t: T): T; val q: T; fun d(t: T, u: T = t): T = u }
abstract class Bounded<T : Int> : Generic<T> { override fun f(t: T): T = t }
class Fixed : Bounded<Int>() { override fun f(t: Int): Int = t; override val q: Int = 1 }
class Kept<T : Int>(override val q: T) : Generic<T> { override fun f(t: T): T = t }
open class Open<T : Int>(open val z: T) { open fun m(t: T): T = t; protected open fun p(t: T): T = t }
class Over : Open<Int>(1) { override val z: Int get() = 2; override fun m(t: Int): Int = t; override fun p(t: Int): Int = t }
interface Num { fun n(): Number; val a: Any; fun c(): Comparable<Int> }
class NumOf<T : Int>(val t: T) : Num { override fun n(): T = t; override val a: T get() = t; override fun c(): T = t }
class ComparableOf<T : Int>(val t: T) : Comparable<T> { override fun compareTo(other: T): Int = t - other }
abstract class Coll<T : Int> : Collection<T>
abstract class MutableColl<T : Long> : MutableCollection<T>
abstract class Entry<K : Int, V : Int> : MutableMap.MutableEntry<K, V>
