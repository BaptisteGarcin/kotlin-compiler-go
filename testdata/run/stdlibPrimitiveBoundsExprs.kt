// kotlinc: -Xlambdas=class -Xsam-conversions=class
// Expressions, loops, local functions, operators and nested classes on
// values of <T : Int> and the like, and type parameters bounded by one,
// U : T. For the flags, see stdlibPrimitiveBounds.kt.
import kotlin.coroutines.*
fun <T : Int, R> ctx(t: T, f: T.(T) -> R): R = t.f(t)
fun <T : Boolean> logic(a: T, b: T): String = "${a && b} ${a || b} ${a xor b} ${a == b} ${if (a && !b) 1 else 2} ${when { a -> 1; b -> 2; else -> 3 }}"
fun <T : Boolean> assertIt(a: T) { require(a); check(a) { "no" } }
fun <T : Char> chr(a: T, b: T): String = "${a < b} ${a + 1} ${b - a} ${a in 'a'..'c'} ${a.isLetter()} ${a..b} ${a.code} ${"x$a".length} ${"abc".indexOf(a)}"
fun <T : Float> fl(a: T, b: Double): String = "${a + b} ${a * 2} ${a.toInt()} ${a > b} ${maxOf(a, 1f)}"
fun <T : Int> idx(a: IntArray, l: List<String>, t: T, s: String): String { a[t] = t; a[t] += t; a[t]++; return "${a[t]} ${l[t]} ${s[t]} ${s.substring(t)} ${IntArray(t).size} ${Array(t) { it }.size} ${List(t) { t }}" }
fun <T : Int> forr(t: T): Int { var s = 0; for (i in t..5) s += i; for (i in listOf(t, t)) s += i; repeat(t) { s += t }; return s }
fun <T : Int> ret(t: T): Any? { if (t > 3) return t; return null }
fun <T : Int> num(t: T): Number { val n: Number = t; val a: Any = t; val c: Comparable<*> = t; return if (a == n && c == a) t else 0 }
fun <T : Int> outer(t: T): Int { fun <U : T> inner(u: U, d: U = u): U { return if (u > t) u else d }; fun more(n: Int): Int = if (n == 0) t else more(n - 1) + inner(t)
 return more(3) }
fun <T : Int> obj(t: T): () -> T = object : () -> T { override fun invoke(): T = t }
class P<T : Int>(t: T) { val a: T; var b: T = t; init { a = t; b = a }; val gt get() = a > 0; operator fun get(i: T): T = i; operator fun set(i: T, v: T) { b = v }; operator fun plus(o: P<T>): Int = a + o.a; operator fun contains(t: T) = t == a; operator fun compareTo(o: P<T>): Int = a - o.a
  inner class In { val x: T = a; fun s(): T { b = x; return b } }; companion object { fun <T : Int> of(t: T): P<T> = P(t) } }
abstract class Q<T : Int> { abstract val v: T; abstract var w: T; val l: T by lazy { v }; abstract fun f(t: T, vararg l: Long): T }
class QI : Q<Int>() { override val v = 3; override var w = 4; override fun f(t: Int, vararg l: Long): Int = t }
class QT<T : Int>(override val v: T, override var w: T) : Q<T>() { override fun f(t: T, vararg l: Long): T = t }
sealed class S<T : Long>(val x: T) { class A<T : Long>(x: T, val y: T) : S<T>(x); class B(x: Long) : S<Long>(x) }
fun <T : Long> sl(s: S<T>): Long = when (s) { is S.A<*> -> s.x + s.y; is S.B -> s.x }
enum class En(val i: Int) { A(1), B(2); fun <T : Int> m(t: T, u: T = t): Int = i * t + u }
fun <T : Int> arrs(vararg t: T): String { val b = arrayOf<Any>(t[0]); val l = listOf(*t); val s = setOf(t[0]); return "${b[0]} $l ${t[0] in s} ${t.toList()} ${t.sum()} ${t.map { it * 2 }}" }
fun <T : Int> nul(t: T?): String { t?.let { println(it + 1) }; val x = t?.plus(2) ?: -1; if (t == null || t > 5) return "n$x"; return "${t.inc()} ${t + x}" }
fun <T : Int> smart(a: Any, t: T): Int { if (a is Int && a == t) return a + t; return if (a !is String) 0 else a.length + t }
fun <T : Long> shifts(t: T): String = "${t shl 2} ${t ushr 1} ${t.inv()} ${t xor 3L} ${t.toString(2)} ${t.countOneBits()} ${t.coerceIn(1L, 5L)}"
fun <T : Int> str(t: T): String = "a" + t + 'c' + t + null + 1.5 + t.toString().padStart(3) + String.format("%d", t)
fun <T : Int> mut(t: T): String { var x: T = t; var y: Int = t; y += x; y++; val g = { x = t; y += x }; g(); return "$x $y" }
inline fun <T : Int> nested(t: T, f: (T) -> Int): Int = t.let { a -> a.run { f(a) + this } }
suspend fun <T : Boolean> sb(t: T): T { yieldIt(); return t }
suspend fun <T : Char> sc(t: T, u: T?): T { yieldIt(); val r: T = u ?: t; yieldIt(); return r }
suspend fun yieldIt() = suspendCoroutine<Unit> { it.resume(Unit) }
suspend fun <T : Int> loopS(t: T): Int { var s: T = t; var n = 0; while (n < 3) { yieldIt(); n += s; s = t }; return n + if (sb(true)) 1 else 2 }
class Lz<T : Int>(t: T) { @JvmField var pub: T = t; @Volatile var vol: T = t; @Synchronized fun sy(t: T): T = t; protected val pr: T = t; internal var int: T = t; private fun pv(t: T): T = t; fun callPv() = { pv(int) } }
typealias TA<T> = P<T>
fun <T : Int> al(t: T): TA<T> = P(t)
fun <T : Int> thr(t: T): Nothing = throw IllegalStateException("$t")
fun <T : Int> catching(t: T): Int = try { thr(t) } catch (e: IllegalStateException) { e.message!!.toInt() + t }
fun <T : Int> labeled(t: T): Int { listOf(1, 2).forEach { if (it == t) return@forEach; if (it > t) return it }; return t }
fun <T : Int, U : T> chain2(u: U, d: U = u): Int = d
fun <T> both(t: T, d: T = t): Int where T : Comparable<Int>, T : Int = d
fun <T> both2(t: T, d: T = t): Int where T : Int, T : Comparable<Int> = d
fun <T : Int, U : T, V : U> chain3(u: V, d: V = u, n: V?): V? = d
class Mc<T : Int> { fun <U : T> m(u: U, d: U = u, t: T? = null): Int = d }
data class Dc<T : Int, U : T>(val t: T, val u: U)
fun <T> n(t: T?): T? where T : Comparable<Int>, T : Int = t

@Suppress("UNCHECKED_CAST")
fun <T : Int> plusSize(t: T = 5 as T, vararg l: Long): Int = t + l.size
@Suppress("UNCHECKED_CAST")
inline fun <T : Long> inlineSize(t: T = 5L as T, vararg l: Long): Long = t + l.size
inline fun <T : Long> inlineChain(u: T, t: T = u, s: String = "$t", f: (T) -> Long = { it }): String = s + f(t) + u
class Vk<T : Int>(val t: T, vararg val l: Long) { constructor(a: T, b: T = a, vararg s: String) : this(b) }
fun <T : Int> isT(x: T): String { val y: T = x; return "${x is Int} ${when (x) { is Int -> 1; else -> 2 }} ${when (val z = y) { !is Int -> 0; 3 -> 3; else -> z }}" }
fun <T : Boolean> guard(x: T): Int { var n = 0; when (x) { is Boolean if x -> n += 100; else -> {} }; return n }
suspend inline fun <T : Int> si(a: T, b: T = a): Int = a + b
suspend fun useSi() = si(2) + si(2, 3)

fun main() {
    println(chain2(1)); println(both(2)); println(both2(3)); println(chain3(4, n = 5)); println(Mc<Int>().m(6)); println(Dc(1, 2).copy(t = 3)); println(Dc(1, 2).copy(u = 3))
    println("${ctx(3) { this + it }} ${logic(true, false)} ${logic(false, false)} ${chr('a', 'd')} ${fl(1.5f, 2.0)}"); assertIt(true)
    println("${idx(intArrayOf(1, 2, 3), listOf("a", "b", "c"), 1, "xyz")} ${forr(2)} ${ret(4)} ${ret(1)} ${num(3)} ${outer(2)} ${obj(5)()}")
    val p = P(3); p[1] = 7; println("${p[4]} ${p.b} ${p + P(1)} ${3 in p} ${p > P(2)} ${p.In().s()} ${P.of(1).a} ${p.gt}")
    val q: Q<Int> = QI(); q.w = 9; println("${q.v} ${q.w} ${q.l} ${q.f(6, 7L)} ${QT(1, 2).f(6, 7L)} ${QT(1, 2).l}")
    println("${sl(S.A(1L, 2L))} ${sl(S.B(4L))} ${En.B.m(3)} ${En.A.m(3, 4)} ${arrs(1, 2)} ${nul(3)} ${nul<Int>(null)} ${nul(9)} ${smart(3, 3)} ${smart("ab", 3)}")
    println("${shifts(9L)} ${str(4)} ${mut(5)} ${nested(2) { it * 5 }} ${al(3).a} ${catching(8)} ${labeled(1)}")
    suspend { println("${sb(true)} ${sc('a', null)} ${sc('a', 'b')} ${loopS(2)}") }.startCoroutine(Continuation(EmptyCoroutineContext) { it.getOrThrow() })
    val z = Lz(6); z.pub = 1; z.vol = 2; println("${z.pub} ${z.vol} ${z.sy(3)} ${z.callPv()()}")
    println(plusSize<Int>()); println(plusSize(1)); println(plusSize(1, 2L)); println(inlineSize<Long>()); println(inlineSize(1L)); println(inlineSize(1L, 2L)); println(inlineChain(3L)); println(inlineChain(3L, 4L)); println(inlineChain(3L, s = "q")); println(inlineChain(3L, 4L, "z") { it * 2 })
    println(Vk(1).t); println(Vk(1, 2L).l.size); println(Vk(1, 2, "a").t); println(isT(3)); println(isT(4)); println(guard(true)); println(guard(false))
    suspend { println(useSi() + si(2) + si(2, 3)) }.startCoroutine(Continuation(EmptyCoroutineContext) { it.getOrThrow() })
}
