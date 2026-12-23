import kotlin.coroutines.*
import lib.*

fun <T : Int> appSame(t: T): T = t
fun <T : Int> appDefaults(a: T, b: T = a, n: T? = null, l: Long = 1): String = "$a $b $n $l"
inline fun <reified T : Int> appCast(a: Any): T = a as T
suspend fun <T : Int> appSuspending(t: T, u: T = t): T = suspending(u)

open class AppHolder<T : Int>(override val a: T) : Holder<T>(a, d = a) {
    override fun member(t: T, u: T): T = super.member(u, t)
    open fun more(t: T, u: T = a): Int = t + u
}
class IntHolder(a: Int) : Holder<Int>(a) { override fun member(t: Int, u: Int): Int = super.member(t, u) + 1; override val a: Int get() = super.a + 1 }
open class AppFn<T : Int>(override val q: T) : Fn<T> { override fun f(t: T): T = if (t < q) q else t }
class IntFn : Fn<Int> { override fun f(t: Int): Int = t * 2; override val q: Int = 5 }
open class AppGeneric<T : Int>(override val q: T) : Generic<T> { override fun f(t: T): T = q }
class ByFn<T : Int>(f: Fn<T>) : Fn<T> by f
data class AppData<T : Int>(val a: T, val b: T?, val l: Long)
interface Face<T : Int> { fun go(t: T): T; fun twice(t: T, u: T = t): Int = go(t) + go(u) }
fun <T : Int> callFace(f: Face<T>, t: T): Int = f.twice(t) + f.twice(t, t) + f.go(t)

// What use/ calls and extends, without the library's types.
open class Base<T : Int>(open val a: T, var n: T? = null) {
    open fun member(t: T, u: T = t): T = if (t > a) t else u
    open fun more(t: T, u: T = a): Int = t + u
    fun call(t: T): String = "${member(t)} ${member(t, a)} ${more(t)} $a $n"
}
class Fixed(a: Int) : Base<Int>(a) { override fun member(t: Int, u: Int): Int = super.member(t, u) + 1; override val a: Int get() = super.a + 1 }
interface Erased<T> { fun f(t: T): T; val q: T; fun d(t: T, u: T = t): T = u }
open class Bounded<T : Int>(override val q: T) : Erased<T> { override fun f(t: T): T = q }
fun <T> callErased(f: Erased<T>, t: T): String = "${f.f(t)} ${f.q} ${f.d(t)} ${f.d(t, f.q)}"
class By<T : Int>(f: Face<T>) : Face<T> by f
@JvmInline value class Value<T : Int>(val s: T) { fun next(): Int = s + 1 }
fun <T : Int> value(t: T): Value<T> = Value(t)
fun <T : Int> unvalue(w: Value<T>, n: Value<T>? = null): String = "${w.s} ${n?.s} ${w.next()}"
inline fun <T : Int> appInlined(t: T, u: T = t, f: (T) -> T): Int = f(t) + u
suspend fun <T : Int> plainSuspending(t: T, u: T = t): T = u

fun run(b: suspend () -> Unit) = b.startCoroutine(Continuation(EmptyCoroutineContext) { it.getOrThrow() })

fun main() {
    println("${same(1)} ${orNull(1, true)} ${orNull(1, false)} ${chain(5, 3)} ${long(1L shl 33, 1)} ${3.twice}")
    println("${defaults<Int, Long>(1)} ${defaults(1, 2, l = 3L)} ${defaults(1, c = null, l = null as Long?, d = 4)}")
    println("${inlined(1) { it }} ${cast<Int>(4)} ${cast<Int>(4, 2)} ${inlinedDefaults(3)} ${inlinedDefaults(3, 4)} ${inlinedDefaults(3) { it * 2 }}")
    println("${Holder(1).call(2)} | ${Holder(1, 2, 3).call(4)} | ${AppHolder(3).call(1)} | ${IntHolder(3).call(4)} | ${AppHolder(3).more(4)}")
    println("${Data(1, 2L)} ${Data(1, 2L).copy(l = 4L)} ${Data(1, 2L, 3).copy(a = 5)} ${Data(1, 2L) == Data(1, 2L)}")
    println("${useFn(AppFn(3), 2)} | ${useFn(IntFn(), 2)} | ${useFn(ByFn(IntFn()), 2)} | ${useGeneric(AppGeneric(3), 2)}")
    println("${wrap(1)} ${unwrap(wrap(1))} ${unwrap(Wrapped(1), Wrapped(2))} ${wrap(3).next()}")
    println("${count(3)} ${count(3, 4)} ${count(3, 4, 5L)} ${count(3, l = longArrayOf(1L))}")
    val j = JavaBound(3)
    j.set(j.get() + 1)
    println("${j.get()} ${j.value} ${JavaBound.id(5) + 1}")
    run { println("${suspending(1)} ${suspending(1, 2)} ${appSuspending(3)}") }
}
